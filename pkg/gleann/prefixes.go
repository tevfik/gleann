package gleann

import (
	"path/filepath"
	"strings"
)

// EmbeddingPrefixes returns the text put before passages and before queries when they are embedded: the configured
// build and query prompt templates, else "passage: " and "query: " for the E5 family (e5-*, multilingual-e5-*),
// which is trained with them and ranks noticeably worse without, and "title: none | text: " and
// "task: search result | query: " for EmbeddingGemma (model id or file name containing "embeddinggemma"), else nothing. A build records them in the index's
// meta (PassagePrefix, QueryPrefix), and searches and updates of that index use the recorded ones, so indexes built
// before prefixes existed keep working unchanged.
func EmbeddingPrefixes(cfg Config, model string) (passage, query string) {
	if cfg.BuildPromptTemplate != "" || cfg.QueryPromptTemplate != "" {
		return cfg.BuildPromptTemplate, cfg.QueryPromptTemplate
	}
	base := strings.ToLower(filepath.Base(model))
	if strings.HasPrefix(base, "e5-") || strings.Contains(base, "multilingual-e5") {
		return "passage: ", "query: "
	}
	if strings.Contains(base, "embeddinggemma") {
		return "title: none | text: ", "task: search result | query: "
	}
	return "", ""
}

// EngineNamer is implemented by embedding computers that know which engine (provider) computes their vectors.
type EngineNamer interface {
	EngineName() string
}

// EmbedderEngine is the engine name of e ("" when e does not say, as with test doubles).
func EmbedderEngine(e EmbeddingComputer) string {
	if n, ok := e.(EngineNamer); ok {
		return n.EngineName()
	}
	return ""
}

// EngineFamily groups engines whose vectors of one model agree: the in-process eif runtime is its own family, and
// llama.cpp, Ollama and OpenAI-compatible servers (usually llama-server) are another. "" stays "" (unknown).
func EngineFamily(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "":
		return ""
	case "llamacpp", "ollama", "openai":
		return "ggml-server"
	default:
		return strings.ToLower(strings.TrimSpace(engine))
	}
}

// engineMismatch reports whether an index built by builtWith is queried by another family of engine. Either side
// unknown (indexes from before the field, embedders that do not name an engine) is no mismatch.
func engineMismatch(builtWith, queryEngine string) bool {
	a, b := EngineFamily(builtWith), EngineFamily(queryEngine)
	return a != "" && b != "" && a != b
}

// withPrefix returns texts with prefix in front of each (texts itself when prefix is empty).
func withPrefix(prefix string, texts []string) []string {
	if prefix == "" {
		return texts
	}
	out := make([]string, len(texts))
	for i, t := range texts {
		out[i] = prefix + t
	}
	return out
}

// recordedPassagePrefix is the passage prefix an existing index was built with ("" when unknown).
func recordedPassagePrefix(indexDir, name string) string {
	if meta, err := GetIndexMeta(indexDir, name); err == nil {
		return meta.PassagePrefix
	}
	return ""
}

// EmbeddingPrefixes returns the passage and query prefixes the loaded index
// was built with ("" for indexes without prefixes).
func (s *LeannSearcher) EmbeddingPrefixes() (passage, query string) {
	return s.meta.PassagePrefix, s.meta.QueryPrefix
}
