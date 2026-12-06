//go:build eif

package embedding

/*
#cgo CFLAGS: -I${SRCDIR}/../../ext/bitllm.c/include -O3
#cgo linux LDFLAGS: ${SRCDIR}/../../ext/bitllm.c/build/libbitllm.a -Wl,-Bstatic -lgomp -Wl,-Bdynamic -lpthread -lm
#cgo darwin LDFLAGS: ${SRCDIR}/../../ext/bitllm.c/build/libbitllm.a -lm
#cgo windows LDFLAGS: ${SRCDIR}/../../ext/bitllm.c/build/libbitllm.a -lm
#include "eif_bert.h"
#include <stdlib.h>
#if defined(__linux__) && defined(__has_include)
#if __has_include(<omp.h>)
#include <omp.h>
#define GLEANN_HAVE_OMP 1
#endif
#endif
#ifndef GLEANN_HAVE_OMP
// macOS/Windows builds link bitllm.c without libomp (see release.yml).
static inline void omp_set_num_threads(int n) { (void)n; }
#endif

// omp_set_num_threads only affects the calling thread, so it has to happen in
// the same cgo call that runs the embedding.
static inline int eif_embed_with_threads(eif_bert_t *bert, const char *text, float *out, int threads) {
    omp_set_num_threads(threads);
    return eif_bert_embed(bert, text, out);
}

static inline int eif_host_has_avx2(void) {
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
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/tevfik/gleann/pkg/configpath"
)

// EIFComputer executes in-process high-performance CPU embeddings using bitllm.c.
//
// bert is the primary instance. Compute spreads a batch over several
// independent instances (extra, grown on demand) that each run single-threaded
// and pull passages from a shared queue. Splitting one short passage across
// OpenMP threads scales badly (a fork/join per small GEMM, and a static split
// waits for the slowest E-core on hybrid CPUs); one passage per thread keeps
// every core busy. The model file is mapped read-only, so extra instances only
// add their activation scratch.
//
// Short calls (queryLaneMax texts or fewer, typically one search query) do not
// queue behind a build's batch: they run on a separate instance, the query lane,
// loaded on first use and guarded by its own lock (qmu). Close frees both.
type EIFComputer struct {
	modelPath string
	bert      *C.eif_bert_t // C memory, see growWorkers
	extra     []*C.eif_bert_t
	dim       int
	mu        sync.Mutex // the batch path: bert, extra, closed
	closed    bool

	qmu         sync.Mutex    // the query lane: query, queryFailed
	query       *C.eif_bert_t // C memory; nil until the first short call
	queryFailed bool          // loading the lane failed once: short calls use the batch path
	qclosed     atomic.Bool   // set by Close; read by the query lane under qmu
}

// queryLaneMax is the largest call (in texts) served by the query lane.
const queryLaneMax = 4

var (
	eifCacheMu   sync.Mutex
	eifInstances = make(map[string]*EIFComputer)
)

func resolveEIFModelPath(model string) (string, error) {
	if model == "" {
		model = "minilm.gguf"
	}

	// 1. Direct path check
	if _, err := os.Stat(model); err == nil {
		return model, nil
	}

	// 2. Check ~/.gleann/models/ (or $GLEANN_CONFIG_DIR/models)
	modelsDir := configpath.ModelsDir()
	base := filepath.Base(model)
	candidates := []string{
		filepath.Join(modelsDir, model),
		filepath.Join(modelsDir, base),
		filepath.Join(modelsDir, model+".gguf"),
		filepath.Join(modelsDir, base+".gguf"),
		filepath.Join(modelsDir, model+"-q8_0.gguf"),
		filepath.Join(modelsDir, base+"-q8_0.gguf"),
		filepath.Join(modelsDir, model+"_q8_0.gguf"),
		filepath.Join(modelsDir, base+"_q8_0.gguf"),
		filepath.Join(modelsDir, model+".eifm"),
		filepath.Join(modelsDir, base+".eifm"),
		filepath.Join(modelsDir, model+"_bert.eifm"),
		filepath.Join(modelsDir, base+"_bert.eifm"),
		filepath.Join(modelsDir, "minilm_bert.eifm"),
		filepath.Join(modelsDir, "multilingual-e5-small-q8_0.gguf"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}

	// 2b. A catalogue id or file name whose file is not named after the id.
	if p, ok := catalogEmbeddingPath(model); ok {
		return p, nil
	}

	return "", fmt.Errorf("EIF model not found for %q (checked direct path and %s)", model, modelsDir)
}

// GetOrLoadEIF retrieves or initializes a cached in-process EIF engine instance.
func GetOrLoadEIF(model string) (*EIFComputer, error) {
	eifCacheMu.Lock()
	defer eifCacheMu.Unlock()

	if C.eif_host_has_avx2() == 0 {
		return nil, fmt.Errorf("in-process EIF engine requires AVX2+FMA instruction support on x86_64 hosts; current CPU does not support these instructions")
	}

	resolved, err := resolveEIFModelPath(model)
	if err != nil {
		return nil, err
	}

	if inst, ok := eifInstances[resolved]; ok && !inst.closed {
		return inst, nil
	}

	cPath := C.CString(resolved)
	defer C.free(unsafe.Pointer(cPath))

	inst := &EIFComputer{
		modelPath: resolved,
		bert:      (*C.eif_bert_t)(C.calloc(1, C.sizeof_eif_bert_t)),
	}

	rc := bertLoad(inst.bert, cPath)
	if rc != 0 {
		C.free(unsafe.Pointer(inst.bert))
		return nil, fmt.Errorf("failed to load EIF model %q (code %d)", resolved, int(rc))
	}

	inst.dim = int(inst.bert.config.dim)
	runtime.SetFinalizer(inst, func(e *EIFComputer) {
		e.Close()
	})

	eifInstances[resolved] = inst
	return inst, nil
}

func (e *EIFComputer) Close() {
	// The query lane first: it waits for a short call in flight, and a later one sees qclosed.
	e.qmu.Lock()
	e.qclosed.Store(true)
	if e.query != nil {
		bertFree(e.query)
		C.free(unsafe.Pointer(e.query))
		e.query = nil
	}
	e.qmu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed {
		for _, b := range e.extra {
			bertFree(b)
			C.free(unsafe.Pointer(b))
		}
		e.extra = nil
		bertFree(e.bert)
		C.free(unsafe.Pointer(e.bert))
		e.closed = true
	}
}

// growWorkers makes sure n worker instances exist (the primary counts as one)
// and returns them. Called with e.mu held.
func (e *EIFComputer) growWorkers(n int) []*C.eif_bert_t {
	cPath := C.CString(e.modelPath)
	defer C.free(unsafe.Pointer(cPath))
	for len(e.extra)+1 < n {
		// C memory: the struct points into itself, which cgo rejects for
		// a whole Go-allocated struct.
		b := (*C.eif_bert_t)(C.calloc(1, C.sizeof_eif_bert_t))
		if bertLoad(b, cPath) != 0 {
			C.free(unsafe.Pointer(b))
			break // run with what we have
		}
		e.extra = append(e.extra, b)
	}
	workers := make([]*C.eif_bert_t, 0, 1+len(e.extra))
	workers = append(workers, e.bert)
	workers = append(workers, e.extra...)
	if len(workers) > n {
		workers = workers[:n]
	}
	return workers
}

// gpuGuard takes gpuSerial while the Vulkan encoder is requested (see
// threads.go) and returns the function that releases it; use it as
// defer gpuGuard()(). Every call into bitllm.c that can touch the GPU context
// goes through it: embedding, ranking, and loading or freeing a model (which
// attach to and detach from the shared GPU buffers).
func gpuGuard() func() {
	if bertGPUEnabled() {
		gpuSerial.Lock()
		return gpuSerial.Unlock
	}
	return func() {}
}

func bertLoad(b *C.eif_bert_t, path *C.char) C.int {
	defer gpuGuard()()
	return C.eif_bert_load(b, path)
}

func bertFree(b *C.eif_bert_t) {
	defer gpuGuard()()
	C.eif_bert_free(b)
}

// embedOne embeds one text on a single OpenMP thread.
func embedOne(b *C.eif_bert_t, txt string, dim int) ([]float32, C.int) {
	cText := C.CString(txt)
	defer C.free(unsafe.Pointer(cText))
	vec := make([]float32, dim)
	defer gpuGuard()()
	rc := C.eif_embed_with_threads(b, cText, (*C.float)(unsafe.Pointer(&vec[0])), 1)
	return vec, rc
}

// Dim returns the embedding dimensionality.
func (e *EIFComputer) Dim() int {
	return e.dim
}

// Compute computes embeddings for an array of input texts. A short call (queryLaneMax texts or fewer) runs on
// the query lane, so it does not wait for a batch in progress; if that lane cannot be loaded the call takes the
// batch path.
func (e *EIFComputer) Compute(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if len(texts) <= queryLaneMax {
		if res, ok, err := e.computeQuery(ctx, texts); ok {
			return res, err
		}
	}
	return e.computeBatch(ctx, texts)
}

// computeQuery embeds texts on the query lane. ok is false when the lane is not available (it failed to load,
// or the engine is closed) and the caller should use the batch path.
func (e *EIFComputer) computeQuery(ctx context.Context, texts []string) (res [][]float32, ok bool, err error) {
	e.qmu.Lock()
	defer e.qmu.Unlock()
	if e.qclosed.Load() || e.queryFailed {
		return nil, false, nil
	}
	if e.query == nil {
		b, lerr := e.loadInstance()
		if lerr != nil {
			e.queryFailed = true
			return nil, false, nil
		}
		e.query = b
	}
	res = make([][]float32, len(texts))
	for i, txt := range texts {
		if cerr := ctx.Err(); cerr != nil {
			return nil, true, cerr
		}
		vec, rc := embedOne(e.query, txt, e.dim)
		if rc != 0 {
			return nil, true, fmt.Errorf("eif_bert_embed failed on text %d with code %d", i, int(rc))
		}
		res[i] = vec
	}
	return res, true, nil
}

// loadInstance loads one more model instance (C memory, the caller owns it).
func (e *EIFComputer) loadInstance() (*C.eif_bert_t, error) {
	cPath := C.CString(e.modelPath)
	defer C.free(unsafe.Pointer(cPath))
	b := (*C.eif_bert_t)(C.calloc(1, C.sizeof_eif_bert_t))
	if rc := bertLoad(b, cPath); rc != 0 {
		C.free(unsafe.Pointer(b))
		return nil, fmt.Errorf("failed to load EIF model %q (code %d)", e.modelPath, int(rc))
	}
	return b, nil
}

// computeBatch spreads texts over the worker instances (the batch path).
func (e *EIFComputer) computeBatch(ctx context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return nil, fmt.Errorf("EIF engine is closed")
	}

	dim := e.dim
	results := make([][]float32, len(texts))

	n := embedThreads()
	if n > len(texts) {
		n = len(texts)
	}
	workers := e.growWorkers(n)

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
				if i >= len(texts) {
					return
				}
				if err := ctx.Err(); err != nil {
					errOnce.Do(func() { firstErr = err; failed.Store(true) })
					return
				}
				vec, rc := embedOne(b, texts[i], dim)
				if rc != 0 {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("eif_bert_embed failed on text %d with code %d", i, int(rc))
						failed.Store(true)
					})
					return
				}
				results[i] = vec
			}
		}(w)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}

func (c *Computer) computeEIF(ctx context.Context, texts []string) ([][]float32, error) {
	engine, err := GetOrLoadEIF(c.model)
	if err != nil {
		return nil, err
	}
	return engine.Compute(ctx, texts)
}

func (c *Computer) getEIFDim() int {
	if engine, err := GetOrLoadEIF(c.model); err == nil && engine != nil {
		return engine.Dim()
	}
	return 0
}
