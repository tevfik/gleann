package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A reranker that cannot run is named in the reply of every search, whether
// the reranker is asked for by the tool argument or by the saved setting.
func TestMCP_Search_RerankFailureWarning(t *testing.T) {
	gleann.RegisterEIFRanker(func(context.Context, string, string, []string) ([]float32, error) {
		return nil, errors.New(`reranker model "nothere.gguf" not found`)
	})
	t.Cleanup(func() { gleann.RegisterEIFRanker(nil) })

	s := newDupSourceMCPServerWith(t, &testBudgetEmbedder{dim: 4})
	s.config.SearchConfig.UseReranker = true // saved rerank_enabled
	s.config.SearchConfig.RerankerConfig.Provider = gleann.RerankerEIF
	s.config.SearchConfig.RerankerConfig.Model = "nothere.gguf"

	s.evictIndex(opfIndex)   // the helper warmed a searcher built before the setting
	for i := 0; i < 2; i++ { // every search, not once per process
		txt := extractText(opfCall(t, s, "gleann_search", opfArgs(nil)))
		if !strings.Contains(txt, "rerank: the reranker failed") || !strings.Contains(txt, "nothere.gguf") || !strings.Contains(txt, "Source:") {
			t.Fatalf("search %d: want results and the reranker warning:\n%s", i+1, txt)
		}
	}
}
