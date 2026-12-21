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
type EIFRanker struct {
	modelPath string
	mu        sync.Mutex
	workers   []*C.eif_bert_t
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
	r := &EIFRanker{modelPath: path, workers: []*C.eif_bert_t{b}}
	eifRankerCache[path] = r
	return r, nil
}

// Rank returns one relevance logit per doc.
func (r *EIFRanker) Rank(ctx context.Context, query string, docs []string) ([]float32, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	n := embedThreads()
	if n > len(docs) {
		n = len(docs)
	}
	for len(r.workers) < n {
		b, err := loadRankEngine(r.modelPath)
		if err != nil {
			break // run with the instances we have
		}
		r.workers = append(r.workers, b)
	}
	workers := r.workers
	if len(workers) > n {
		workers = workers[:n]
	}

	cQuery := C.CString(query)
	defer C.free(unsafe.Pointer(cQuery))

	scores := make([]float32, len(docs))
	var (
		next     atomic.Int64
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
		failed   atomic.Bool
	)
	for _, w := range workers {
		wg.Add(1)
		go func(b *C.eif_bert_t) {
			defer wg.Done()
			for !failed.Load() {
				i := int(next.Add(1) - 1)
				if i >= len(docs) {
					return
				}
				if err := ctx.Err(); err != nil {
					errOnce.Do(func() { firstErr = err; failed.Store(true) })
					return
				}
				cDoc := C.CString(docs[i])
				var s C.float
				rc := rankOne(b, cQuery, cDoc, &s)
				C.free(unsafe.Pointer(cDoc))
				if rc != 0 {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("eif_bert_rank failed on document %d with code %d", i, int(rc))
						failed.Store(true)
					})
					return
				}
				scores[i] = float32(s)
			}
		}(w)
	}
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
