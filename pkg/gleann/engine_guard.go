package gleann

import (
	"log"
	"path/filepath"
	"strings"
)

// GemmaDenseRev is the engine revision of eif vectors of EmbeddingGemma-300m computed with the model's Dense
// layers (bitllm.c since its Dense-head fix); eif releases up to v1.24.0 left them out.
const GemmaDenseRev = "gemma-dense=1"

// EngineNamer is implemented by embedding computers that know which engine (provider) computes their vectors.
type EngineNamer interface {
	EngineName() string
}

// EngineReviser is implemented by computers whose numerics for the model they run have a revision tag (see
// GemmaDenseRev); "" means none.
type EngineReviser interface {
	EngineRev() string
}

// EmbedderEngine is the engine name of e ("" when e does not say, as with test doubles).
func EmbedderEngine(e EmbeddingComputer) string {
	if n, ok := e.(EngineNamer); ok {
		return n.EngineName()
	}
	return ""
}

// EmbedderEngineRev is the numerics revision of e for its model ("" when none or unknown).
func EmbedderEngineRev(e EmbeddingComputer) string {
	if n, ok := e.(EngineReviser); ok {
		return n.EngineRev()
	}
	return ""
}

// IsEmbeddingGemma300 reports whether model names EmbeddingGemma-300m: an embeddinggemma id or file name that is
// not the 2 family.
func IsEmbeddingGemma300(model string) bool {
	m := strings.ToLower(filepath.Base(model))
	return strings.Contains(m, "embeddinggemma") && !strings.Contains(m, "embeddinggemma-2") && !strings.Contains(m, "embeddinggemma2")
}

// EngineFamily groups engines that are expected to agree on the vectors of one model: the in-process eif runtime
// is its own family, and llama.cpp, Ollama and OpenAI-compatible servers are another. That grouping is a heuristic
// (an OpenAI-compatible endpoint can be anything); "" stays "" (unknown).
func EngineFamily(engine string) string {
	switch e := strings.ToLower(strings.TrimSpace(engine)); e {
	case "":
		return ""
	case "llamacpp", "ollama", "openai":
		return "ggml-server"
	default:
		return e
	}
}

// engineMismatch reports whether an index built by builtWith is written or queried by another family of engine.
// Either side unknown (indexes from before the field, embedders that do not name an engine) is no mismatch.
func engineMismatch(builtWith, queryEngine string) bool {
	a, b := EngineFamily(builtWith), EngineFamily(queryEngine)
	return a != "" && b != "" && a != b
}

// maybeOldEIFGemma reports whether meta may describe an EmbeddingGemma-300m index built by eif before the Dense
// layers were applied while e is the fixed eif: the model matches, e is eif, and the meta names no engine (the
// field is written by every build since, so an eif build of the new numerics always has it). An index built by
// llama.cpp before the field existed looks the same, so callers word it as a possibility.
func maybeOldEIFGemma(meta *IndexMeta, e EmbeddingComputer) bool {
	if meta == nil || e == nil || meta.LexicalOnly || meta.EmbeddingEngine != "" || meta.EmbeddingEngineRev != "" {
		return false
	}
	return IsEmbeddingGemma300(meta.EmbeddingModel) && EngineFamily(EmbedderEngine(e)) == "eif"
}

// warnOldEIFGemma logs the Load-time warning for maybeOldEIFGemma.
func warnOldEIFGemma(name string) {
	log.Printf("⚠  WARNING: Index %q holds EmbeddingGemma-300m vectors and records no embedding engine. If it was built with eif by "+
		"gleann v1.24.0 or older, those vectors lack the model's Dense layers and rank near random against the current eif; "+
		"run: gleann index repair %s (it re-embeds the stored passages and records the engine; an index built by llama.cpp, Ollama "+
		"or an OpenAI-compatible server is fine and the warning goes away after the repair too)", name, name)
}

// warnEngineOnWrite logs when vectors computed by e are appended to an index that may hold vectors of another
// engine (a different engine family, or the possible old eif vectors above).
func warnEngineOnWrite(meta *IndexMeta, name string, e EmbeddingComputer, added int) {
	if meta == nil || e == nil || added == 0 {
		return
	}
	switch {
	case maybeOldEIFGemma(meta, e):
		log.Printf("⚠  WARNING: %d passage(s) were embedded with the current eif and added to index %q, which records no embedding engine. "+
			"If it was built with eif by gleann v1.24.0 or older its vectors lack the Dense layers of EmbeddingGemma-300m, and the "+
			"index now mixes two vector spaces; run: gleann index repair %s", added, name, name)
	case engineMismatch(meta.EmbeddingEngine, EmbedderEngine(e)):
		log.Printf("⚠  WARNING: %d passage(s) were embedded with the %q engine and added to index %q, which was built with %q. "+
			"Engines agree on most models but not on every one; if search quality drops, run: gleann index repair %s "+
			"to re-embed all passages with one engine", added, EmbedderEngine(e), name, meta.EmbeddingEngine, name)
	}
}
