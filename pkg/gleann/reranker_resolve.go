package gleann

import (
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/pkg/configpath"
)

// Reranker defaults. The in-process (eif) default is the model the RAG
// benchmark (gleann-rag-test) recommends for CPUs: multilingual, 0.4 to 1.3 s
// per query for 20 candidates (see DefaultEIFRerankChars). Server providers keep their usual model name.
const (
	DefaultEIFRerankModel    = "mmarco-mMiniLMv2-L12-H384-v1-Q8_0.gguf"
	DefaultServerRerankModel = "bge-reranker-v2-m3"

	// EIFCodeRerankModel is the small English reranker of the catalog. It was
	// the default for code up to v1.29.6: it helps on questions about commented
	// code, but on code without comments it ranked worse than no reranker
	// (docs/retrieval-experiments.md).
	EIFCodeRerankModel = "ms-marco-minilm-l6"

	// In-process defaults: 20 candidates of 2000 characters. On a CPU the
	// cost is about linear in both; 50 full candidates cost ~2.5x as much
	// and ranked no better on the gleann benchmark. The cut is about what the
	// default model reads anyway (mMiniLMv2 takes 512 tokens): on XQuAD and
	// TurHistQuad (e5 hybrid, mmarco, 300 questions each) 2000 characters
	// ranked within 0.001 of no cut, 1000 lost up to 0.02 nDCG@10 and the
	// 500 used up to v1.24.0 lost 0.04-0.09 (docs/retrieval-experiments.md).
	// rerank_max_chars 500 gives the faster old behaviour.
	DefaultEIFRerankPool  = 20
	DefaultEIFRerankChars = 2000

	// DefaultEIFCodeRerankChars is the cut for source code when none is
	// configured: code passages are short, and 2000 characters ranked no
	// better (docs/retrieval-experiments.md).
	DefaultEIFCodeRerankChars = 500
)

// RerankerAuto lets gleann pick the reranker provider (see AutoRerankerProvider).
const RerankerAuto RerankerProvider = "auto"

// EIFRerankAvailable reports whether this build reranks in process with
// bitllm.c (built with the eif tag).
func EIFRerankAvailable() bool { return eifRank != nil }

// AutoRerankerProvider picks the reranker provider when none is configured:
// the in-process bitllm.c reranker when this build has it and the model is a
// local GGUF (or no model is set), otherwise the embedding provider when that
// can rerank, otherwise Ollama.
func AutoRerankerProvider(embeddingProvider, model string) RerankerProvider {
	if EIFRerankAvailable() && (model == "" || isLocalGGUF(model)) {
		return RerankerEIF
	}
	switch p := RerankerProvider(embeddingProvider); p {
	case RerankerOllama, RerankerLlamacpp, RerankerJina, RerankerCohere, RerankerVoyage:
		return p
	case RerankerEIF, RerankerBitLLM:
		if EIFRerankAvailable() {
			return RerankerEIF
		}
	}
	return RerankerOllama
}

// isLocalGGUF reports whether model names a GGUF file: a .gguf path or name,
// a downloaded catalog id, or a name with a matching file in ~/.gleann/models.
func isLocalGGUF(model string) bool {
	if strings.HasSuffix(strings.ToLower(model), ".gguf") {
		return true
	}
	// Catalog ids ("ms-marco-minilm-l6") resolve to their downloaded file.
	if model != "" && eifRerankModelInstalled != nil && eifRerankModelInstalled(model) {
		return true
	}
	if model == "" || strings.ContainsAny(model, `/\`) {
		return false
	}
	matches, _ := filepath.Glob(filepath.Join(configpath.ModelsDir(), model+"*.gguf"))
	return len(matches) > 0
}

// ResolveRerankerConfig returns the reranker to use for cfg. model overrides
// the configured model (a request or a flag); an empty or "auto" provider is
// chosen with AutoRerankerProvider; the model defaults per provider. Every
// caller (CLI, REST, MCP, TUI chat) uses this, so one setting means the same
// reranker everywhere.
func ResolveRerankerConfig(cfg Config, model string) RerankerConfig {
	rc := cfg.SearchConfig.RerankerConfig
	if rc.Provider == RerankerBitLLM {
		rc.Provider = RerankerEIF
	}
	if model != "" {
		rc.Model = model
	}
	if rc.Provider == "" || rc.Provider == RerankerAuto {
		rc.Provider = AutoRerankerProvider(cfg.EmbeddingProvider, rc.Model)
		if rc.BaseURL != "" {
			// A reranker URL names a server: auto would otherwise ignore it.
			rc.Provider = RerankerLlamacpp
		}
	}
	if rc.Model == "" {
		rc.Model = DefaultServerRerankModel
		if rc.Provider == RerankerEIF {
			rc.Model = DefaultEIFRerankModel
		}
	}
	if rc.Provider == RerankerEIF {
		if rc.Pool == 0 {
			rc.Pool = DefaultEIFRerankPool
		}
		if rc.MaxDocChars == 0 {
			rc.MaxDocChars = DefaultEIFRerankChars // -1 stays: no cut
			rc.autoCodeChars = rc.Model == DefaultEIFRerankModel
			if rc.Model == EIFCodeRerankModel {
				rc.MaxDocChars = DefaultEIFCodeRerankChars // the cut it was measured with
			}
		}
	}
	switch rc.Provider {
	case RerankerOllama:
		if rc.BaseURL == "" {
			rc.BaseURL = cfg.OllamaHost
		}
		if rc.APIKey == "" {
			rc.APIKey = cfg.APIKeyForProvider(string(LLMOllama))
		}
	case RerankerLlamacpp:
		if rc.BaseURL == "" && cfg.EmbeddingProvider == string(RerankerLlamacpp) {
			rc.BaseURL = cfg.OpenAIBaseURL
		}
	}
	return rc
}
