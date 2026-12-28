package gleann

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/analysis"
	"github.com/tevfik/gleann/internal/store"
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
	return autoPrefixes(model)
}

// promptOverrideNotice is a one-line message for a build whose configured templates replace the automatic prompts
// of the model ("" when they do not).
func promptOverrideNotice(cfg Config, model string) string {
	if cfg.BuildPromptTemplate == "" && cfg.QueryPromptTemplate == "" {
		return ""
	}
	ap, aq := autoPrefixes(model)
	if ap == "" && aq == "" {
		return ""
	}
	if ap == cfg.BuildPromptTemplate && aq == cfg.QueryPromptTemplate {
		return ""
	}
	return fmt.Sprintf("build_prompt_template / query_prompt_template replace the automatic prompts of %s: passages get %q, queries %q", model, cfg.BuildPromptTemplate, cfg.QueryPromptTemplate)
}

// autoPrefixes are the prompts a model family is trained with, from its id or file name.
func autoPrefixes(model string) (passage, query string) {
	base := strings.ToLower(filepath.Base(model))
	if strings.HasPrefix(base, "e5-") || strings.Contains(base, "multilingual-e5") {
		return "passage: ", "query: "
	}
	if strings.Contains(base, "embeddinggemma") {
		return "title: none | text: ", "task: search result | query: "
	}
	if strings.Contains(base, "qwen3-embedding") {
		return "", "Instruct: Given a web search query, retrieve relevant passages that answer the query\nQuery: "
	}
	if strings.Contains(base, "bilge-embedding") {
		return "", "Yönerge: Bir soru verildiğinde, soruyu yanıtlayan pasajları getirin\nSorgu: "
	}
	return "", ""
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

// embedText is the text of a passage that is embedded, without the model's prefix: with the name of the document before
// it when the index has names (IndexMeta.NamesEmbedded).
func embedText(names bool, source, text string) string {
	if !names {
		return text
	}
	return store.WithName(source, analysis.Kind(passageKind(source)), text)
}

// EmbeddingPrefixes returns the passage and query prefixes the loaded index
// was built with ("" for indexes without prefixes).
func (s *LeannSearcher) EmbeddingPrefixes() (passage, query string) {
	return s.meta.PassagePrefix, s.meta.QueryPrefix
}
