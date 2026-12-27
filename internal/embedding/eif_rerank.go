//go:build eif

package embedding

/*
#include "eif_bert.h"
#include <stdlib.h>
#if defined(__linux__) && defined(__has_include)
#if __has_include(<omp.h>)
#include <omp.h>
#define GLEANN_RANK_HAVE_OMP 1
#endif
#endif

// One pair per call on one OpenMP thread: the batch is spread over several
// engine instances instead (see EIFRanker.Rank).
static inline int eif_rank_one_thread(eif_bert_t *bert, const char *q, const char *d, float *score) {
#ifdef GLEANN_RANK_HAVE_OMP
    omp_set_num_threads(1);
#endif
    return eif_bert_rank(bert, q, d, score);
}

static inline int eif_ranker_host_has_avx2(void) {
#if (defined(__x86_64__) || defined(_M_X64)) && defined(__GNUC__)
    return __builtin_cpu_supports("avx2") && __builtin_cpu_supports("fma");
#else
    return 1;
#endif
}
*/
import "C"

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/tevfik/gleann/pkg/gleann"
)

func init() {
	gleann.RegisterEIFRerankModelCheck(func(model string) bool {
		_, err := ResolveRerankModelPath(model)
		return err == nil
	})
	gleann.RegisterEIFRanker(func(ctx context.Context, model, query string, docs []string) ([]float32, error) {
		r, err := GetOrLoadEIFRanker(model)
		if err != nil {
			return nil, err
		}
		return r.Rank(ctx, query, docs)
	})
}

// EIFRanker scores (query, document) pairs with a GGUF cross-encoder in
// process. Like EIFComputer it keeps several engine instances (the weights are
// mapped read-only and shared) and gives each one pair at a time.
//
// Calls are served in the order they come: turn is held until the last pair of
// a call is handed out, not until it is scored. So the next call gets the
// instances that become free while the last pairs of the one before still run.
type EIFRanker struct {
	modelPath string
	turn      sync.Mutex

	mu   sync.Mutex // guards the fields below
	free sync.Cond  // an instance came back
	idle []*C.eif_bert_t
	busy int
}

var (
	eifRankerMu    sync.Mutex
	eifRankerCache = make(map[string]*EIFRanker)
)

func loadRankEngine(path string) (*C.eif_bert_t, error) {
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))
	b := (*C.eif_bert_t)(C.calloc(1, C.sizeof_eif_bert_t))
	if rc := bertLoad(b, cPath); rc != 0 {
		C.free(unsafe.Pointer(b))
		return nil, fmt.Errorf("failed to load reranker %q (code %d; F16 and K-quant files are not supported, use Q8_0)", path, int(rc))
	}
	if C.eif_bert_is_ranker(b) == 0 {
		bertFree(b)
		C.free(unsafe.Pointer(b))
		return nil, fmt.Errorf("%q has no cross-encoder head: it is an embedding model, not a reranker", path)
	}
	return b, nil
}

// GetOrLoadEIFRanker returns the cached ranker for model, loading it once.
func GetOrLoadEIFRanker(model string) (*EIFRanker, error) {
	if C.eif_ranker_host_has_avx2() == 0 {
		return nil, fmt.Errorf("in-process EIF reranker requires AVX2+FMA instruction support on x86_64 hosts; current CPU does not support these instructions")
	}
	path, err := ResolveRerankModelPath(model)
	if err != nil {
		return nil, err
	}
	eifRankerMu.Lock()
	defer eifRankerMu.Unlock()
	if r, ok := eifRankerCache[path]; ok {
		return r, nil
	}
	b, err := loadRankEngine(path)
	if err != nil {
		return nil, err
	}
	r := &EIFRanker{modelPath: path, idle: []*C.eif_bert_t{b}}
	r.free.L = &r.mu
	eifRankerCache[path] = r
	return r, nil
}

// acquire returns an instance when fewer than limit are in use, and waits for
// one otherwise. Only the call that holds turn may call it.
func (r *EIFRanker) acquire(limit int) (*C.eif_bert_t, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		if r.busy < limit {
			if n := len(r.idle); n > 0 {
				b := r.idle[n-1]
				r.idle = r.idle[:n-1]
				r.busy++
				return b, nil
			}
			b, err := loadRankEngine(r.modelPath)
			if err == nil {
				r.busy++
				return b, nil
			}
			if r.busy == 0 {
				return nil, err
			}
			// Run with the instances there are.
		}
		r.free.Wait()
	}
}

func (r *EIFRanker) release(b *C.eif_bert_t) {
	r.mu.Lock()
	r.idle = append(r.idle, b)
	r.busy--
	r.mu.Unlock()
	r.free.Signal()
}

// Rank returns one relevance logit per doc.
func (r *EIFRanker) Rank(ctx context.Context, query string, docs []string) ([]float32, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	// The longest first: a long one that starts last would run on alone.
	order := make([]int, len(docs))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(docs[b]) - len(docs[a]) })

	cQuery := C.CString(query)
	defer C.free(unsafe.Pointer(cQuery))

	scores := make([]float32, len(docs))
	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
		failed   atomic.Bool
	)
	fail := func(err error) { errOnce.Do(func() { firstErr = err; failed.Store(true) }) }

	r.turn.Lock()
	limit := embedThreads()
	for _, i := range order {
		if err := ctx.Err(); err != nil {
			fail(err)
		}
		if failed.Load() {
			break
		}
		b, err := r.acquire(limit)
		if err != nil {
			fail(err)
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer r.release(b)
			cDoc := C.CString(docs[i])
			defer C.free(unsafe.Pointer(cDoc))
			var s C.float
			if rc := rankOne(b, cQuery, cDoc, &s); rc != 0 {
				fail(fmt.Errorf("eif_bert_rank failed on document %d with code %d", i, int(rc)))
				return
			}
			scores[i] = float32(s)
		}()
	}
	r.turn.Unlock()
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return scores, nil
}

// rankOne scores one pair on one instance, under the Vulkan guard (see gpuGuard).
func rankOne(b *C.eif_bert_t, q, d *C.char, score *C.float) C.int {
	defer gpuGuard()()
	return C.eif_rank_one_thread(b, q, d, score)
}
