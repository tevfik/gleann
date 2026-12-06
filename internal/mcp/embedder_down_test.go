package mcp

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// downEmbedder answers like testBudgetEmbedder until down is set, then fails
// every query like a stopped embedding server.
type downEmbedder struct {
	*testBudgetEmbedder
	down atomic.Bool
}

func (e *downEmbedder) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	if e.down.Load() {
		return nil, errors.New("dial tcp 127.0.0.1:1: connect: connection refused")
	}
	return e.testBudgetEmbedder.ComputeSingle(ctx, text)
}

// The MCP search tool tells, in the reply of the search that fell back, that
// the results are lexical, keeps telling while the embedder is in its
// cool-down, and drops the note in the reply after the embedder is back.
func TestMCP_Search_EmbedderDownWarning(t *testing.T) {
	emb := &downEmbedder{testBudgetEmbedder: &testBudgetEmbedder{dim: 4}}
	s := newDupSourceMCPServerWith(t, emb)
	const note = "lexical (BM25) only"

	if txt := extractText(opfCall(t, s, "gleann_search", opfArgs(nil))); strings.Contains(txt, note) {
		t.Fatalf("a healthy search carries the note:\n%s", txt)
	}

	emb.down.Store(true)
	for i, label := range []string{"the search that trips the breaker", "a search while it is open"} {
		txt := extractText(opfCall(t, s, "gleann_search", opfArgs(nil)))
		if !strings.Contains(txt, note) || !strings.Contains(txt, "Source:") {
			t.Fatalf("%s (call %d): want results plus the lexical note:\n%s", label, i, txt)
		}
	}

	emb.down.Store(false)
	time.Sleep(120 * time.Millisecond) // past the 60 ms cool-down set by the helper
	if txt := extractText(opfCall(t, s, "gleann_search", opfArgs(nil))); strings.Contains(txt, note) {
		t.Fatalf("the reply after recovery still carries the note:\n%s", txt)
	}
}
