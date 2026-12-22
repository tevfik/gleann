//go:build eif

package gleann

/*
#cgo CFLAGS: -I${SRCDIR}/../../ext/bitllm.c/include -O3
#cgo linux LDFLAGS: ${SRCDIR}/../../ext/bitllm.c/build/libbitllm.a -Wl,-Bstatic -lgomp -Wl,-Bdynamic -lpthread -lm
#cgo darwin LDFLAGS: ${SRCDIR}/../../ext/bitllm.c/build/libbitllm.a -lm
#cgo windows LDFLAGS: ${SRCDIR}/../../ext/bitllm.c/build/libbitllm.a -lm
#include "eif_llm.h"
#include <stdlib.h>
#include <string.h>
#include <stdint.h>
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

static int c_eif_count_tokens(eif_llm_t *llm, const char *text) {
    int cap = (int)strlen(text) + 16;
    int32_t *buf = (int32_t *)malloc((size_t)cap * sizeof(int32_t));
    if (!buf) return -1;
    int n = eif_bpe_tokenizer_encode(&llm->tokenizer, text, 0, 0, buf, cap);
    free(buf);
    return n;
}

static inline int eif_llm_host_has_avx2(void) {
#if (defined(__x86_64__) || defined(_M_X64)) && defined(__GNUC__)
    return __builtin_cpu_supports("avx2") && __builtin_cpu_supports("fma");
#else
    return 1;
#endif
}

extern void goEIFChatTokenCallback(char *piece, int token_id, uintptr_t handle_val);

static inline void c_eif_chat_token_cb(const char *piece, int token_id, void *user_data) {
    goEIFChatTokenCallback((char *)piece, token_id, (uintptr_t)user_data);
}

static inline int c_eif_chat_generate_wrap(eif_llm_t *llm, const char *prompt, const eif_llm_gen_config_t *cfg, uintptr_t handle_val, int threads) {
    if (threads > 0) {
        omp_set_num_threads(threads);
    }
    return eif_llm_generate(llm, prompt, cfg, c_eif_chat_token_cb, (void *)handle_val);
}
*/
import "C"

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/cgo"
	"strings"
	"sync"
	"unsafe"

	"github.com/tevfik/gleann/pkg/configpath"
)

//export goEIFChatTokenCallback
func goEIFChatTokenCallback(piece *C.char, tokenID C.int, handleVal C.uintptr_t) {
	if handleVal == 0 {
		return
	}
	h := cgo.Handle(handleVal)
	fn, ok := h.Value().(func(string))
	if ok && fn != nil {
		fn(C.GoString(piece))
	}
}

type eifLLMInstance struct {
	path string
	llm  *C.eif_llm_t
	mu   sync.Mutex
}

// CloseEIFLLMInstances frees all cached in-process EIF LLM models.
func CloseEIFLLMInstances() {
	eifLLMMu.Lock()
	defer eifLLMMu.Unlock()
	for path, inst := range eifLLMInstances {
		inst.mu.Lock()
		if inst.llm != nil {
			C.eif_llm_free(inst.llm)
			C.free(unsafe.Pointer(inst.llm))
			inst.llm = nil
		}
		inst.mu.Unlock()
		delete(eifLLMInstances, path)
	}
}

var (
	eifLLMMu        sync.Mutex
	eifLLMInstances = make(map[string]*eifLLMInstance)
)

func resolveEIFLLMPath(model string) (string, error) {
	explicit := model != ""
	if !explicit {
		model = "qwen2.5-coder-1.5b-instruct-q4_k_m.gguf"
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
	}
	if !explicit {
		candidates = append(candidates, filepath.Join(modelsDir, "qwen2.5-coder-1.5b-instruct-q4_k_m.gguf"))
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}

	// Only fall back to arbitrary installed instruct/coder/qwen models when
	// the caller did not name an explicit model.
	if !explicit {
		entries, _ := os.ReadDir(modelsDir)
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
				name := strings.ToLower(e.Name())
				if strings.Contains(name, "coder") || strings.Contains(name, "instruct") || strings.Contains(name, "qwen") {
					return filepath.Join(modelsDir, e.Name()), nil
				}
			}
		}
	}

	return "", fmt.Errorf("eif LLM model not found for %q; provide a valid .gguf path", model)
}

func getOrLoadEIFLLM(modelPath string) (*eifLLMInstance, error) {
	if C.eif_llm_host_has_avx2() == 0 {
		return nil, fmt.Errorf("in-process EIF LLM requires AVX2+FMA instruction support on x86_64 hosts; current CPU does not support these instructions")
	}
	eifLLMMu.Lock()
	defer eifLLMMu.Unlock()

	if inst, exists := eifLLMInstances[modelPath]; exists {
		return inst, nil
	}

	if err := CheckEIFLLMModel(modelPath); err != nil {
		return nil, err
	}

	llmPtr := (*C.eif_llm_t)(C.calloc(1, C.size_t(unsafe.Sizeof(C.eif_llm_t{}))))
	if llmPtr == nil {
		return nil, fmt.Errorf("failed to allocate EIF LLM handle for %s", modelPath)
	}
	cPath := C.CString(modelPath)
	defer C.free(unsafe.Pointer(cPath))

	rc := C.eif_llm_load(llmPtr, cPath, nil, nil, 0)
	if rc != 0 {
		C.free(unsafe.Pointer(llmPtr))
		return nil, fmt.Errorf("failed to load EIF LLM model at %s (error code: %d)", modelPath, int(rc))
	}

	inst := &eifLLMInstance{path: modelPath, llm: llmPtr}
	eifLLMInstances[modelPath] = inst
	return inst, nil
}

// eifThreadsOnce limits OpenMP to a sane worker count once. bitllm-run does the same
// (8 threads, or the fast cores); left unset, libgomp spawns one thread per logical CPU,
// which on hybrid P+E CPUs oversubscribes the decode GEMVs and makes generation crawl.
var eifThreadsOnce sync.Once

func limitEIFThreads() {
	eifThreadsOnce.Do(func() {
		if os.Getenv("OMP_NUM_THREADS") != "" {
			return
		}
		n := runtime.NumCPU()
		if n > 8 {
			n = 8
		}
		C.omp_set_num_threads(C.int(n))
	})
}

// eifRepeatPenalty returns the repetition penalty for the EIF runtime. The generic
// chat default (1.1) penalises tokens copied from the retrieved context, which garbles
// RAG answers (numbers, identifiers); bitllm-run defaults to 1.0, so do the same unless
// the user asked for a penalty explicitly.
func eifRepeatPenalty(configured float64) float32 {
	if os.Getenv("GLEANN_REPEAT_PENALTY") == "" && os.Getenv("GLEANN_REPETITION_PENALTY") == "" {
		return 1.0
	}
	if configured <= 0 {
		return 1.0
	}
	return float32(configured)
}

// eifPromptTokenBudget is the largest prompt bitllm.c accepts: eif_llm_generate tokenizes
// into a fixed 2048-token buffer and silently drops the rest, which cuts off the question and
// the assistant turn marker, so the model just continues the retrieved context.
const eifPromptTokenBudget = 2048 - 16

func shrinkRunes(s string, keepRatio float64) string {
	r := []rune(s)
	return string(r[:int(float64(len(r))*keepRatio)])
}

// fitEIFMessages trims messages until the formatted prompt fits the token budget: oldest
// history turns go first, then the retrieved context ("Context: ... Question: ...") is cut
// from its end so the system prompt and the question always survive.
func fitEIFMessages(inst *eifLLMInstance, messages []ChatMessage) []ChatMessage {
	count := func(ms []ChatMessage) int {
		cp := C.CString(formatEIFPrompt(ms))
		defer C.free(unsafe.Pointer(cp))
		return int(C.c_eif_count_tokens(inst.llm, cp))
	}
	msgs := append([]ChatMessage(nil), messages...)
	for count(msgs) > eifPromptTokenBudget && len(msgs) > 2 {
		msgs = append(msgs[:1], msgs[2:]...)
	}
	const sep = "\n\nQuestion:"
	for count(msgs) > eifPromptTokenBudget {
		last := &msgs[len(msgs)-1]
		head, tail := last.Content, ""
		if i := strings.LastIndex(last.Content, sep); i > 0 {
			head, tail = last.Content[:i], last.Content[i:]
		}
		if len([]rune(head)) < 200 {
			break
		}
		last.Content = shrinkRunes(head, 0.85) + "\n[...truncated...]" + tail
	}
	return msgs
}

func formatEIFPrompt(messages []ChatMessage) string {
	var sb strings.Builder
	for _, m := range messages {
		if m.Content == "" {
			continue
		}
		role := m.Role
		if role == "" {
			role = "user"
		}
		sb.WriteString("<|im_start|>" + role + "\n" + m.Content + "<|im_end|>\n")
	}
	sb.WriteString("<|im_start|>assistant\n")
	return sb.String()
}

func (c *LeannChat) chatEIFStream(ctx context.Context, messages []ChatMessage, callback StreamCallback) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	resolvedPath, err := resolveEIFLLMPath(c.config.Model)
	if err != nil {
		return err
	}

	inst, err := getOrLoadEIFLLM(resolvedPath)
	if err != nil {
		return err
	}

	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.llm == nil {
		return fmt.Errorf("EIF LLM model %s has been closed", resolvedPath)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	nThreads := runtime.NumCPU()
	if nThreads > 8 {
		nThreads = 8
	}
	C.eif_llm_reset(inst.llm)

	prompt := formatEIFPrompt(fitEIFMessages(inst, messages))
	cPrompt := C.CString(prompt)
	defer C.free(unsafe.Pointer(cPrompt))

	var cfg C.eif_llm_gen_config_t
	maxTokens := c.config.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 2048
	}
	cfg.max_new_tokens = C.int(maxTokens)

	// Preserve explicit 0 temperature (greedy decoding); only default when unset (< 0).
	temp := float32(c.config.Temperature)
	if temp < 0 {
		temp = 0.7
	}
	cfg.temperature = C.float(temp)
	cfg.top_p = 0.9

	cfg.repetition_penalty = C.float(eifRepeatPenalty(c.config.RepeatPenalty))
	cfg.eos_token_id = -1
	cfg.kv_type = 0
	cfg.use_gpu = false

	streamFn := func(piece string) {
		if callback != nil {
			callback(piece)
		}
	}

	h := cgo.NewHandle(streamFn)
	defer h.Delete()

	rc := C.c_eif_chat_generate_wrap(inst.llm, cPrompt, &cfg, C.uintptr_t(h), C.int(nThreads))
	if rc < 0 {
		return fmt.Errorf("eif_llm_generate failed with code %d", int(rc))
	}

	return nil
}

func (c *LeannChat) chatEIF(ctx context.Context, messages []ChatMessage) (string, error) {
	var sb strings.Builder
	err := c.chatEIFStream(ctx, messages, func(piece string) {
		sb.WriteString(piece)
	})
	if err != nil {
		return "", err
	}
	return sb.String(), nil
}
