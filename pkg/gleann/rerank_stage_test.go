package gleann

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// reverseReranker scores results in reverse input order and records the
// pool it was given.
type reverseReranker struct {
	got []SearchResult
	err error
}

func (r *reverseReranker) Rerank(_ context.Context, _ string, rs []SearchResult, _ int) ([]SearchResult, error) {
	r.got = append([]SearchResult(nil), rs...)
	if r.err != nil {
		return nil, r.err
	}
	out := make([]SearchResult, len(rs))
	for i, x := range rs {
		x.Score = float32(i + 1) // last input gets the highest score
		out[len(rs)-1-i] = x
	}
	return out, nil
}

func stageInput(n int) []SearchResult {
	rs := make([]SearchResult, n)
	for i := range rs {
		rs[i] = SearchResult{ID: int64(i), Score: float32(n - i)}
	}
	return rs
}

func ids(rs []SearchResult) []int64 {
	out := make([]int64, len(rs))
	for i, r := range rs {
		out[i] = r.ID
	}
	return out
}

func TestRerankStage_ReplacePoolAndTopK(t *testing.T) {
	rr := &reverseReranker{}
	got, err := rerankStage(context.Background(), rr, "how does search work", stageInput(10), 3, SearchConfig{RerankPool: 5})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(rr.got) != 5 {
		t.Fatalf("pool = %d, want 5", len(rr.got))
	}
	if want := []int64{4, 3, 2}; !equalIDs(ids(got), want) {
		t.Fatalf("got %v, want %v", ids(got), want)
	}
}

func TestRerankStage_PoolNeverBelowTopK(t *testing.T) {
	rr := &reverseReranker{}
	_, _ = rerankStage(context.Background(), rr, "a natural question here", stageInput(10), 6, SearchConfig{RerankPool: 2})
	if len(rr.got) != 6 {
		t.Fatalf("pool = %d, want topK 6", len(rr.got))
	}
}

func TestRerankStage_SkipIdentifiers(t *testing.T) {
	rr := &reverseReranker{}
	got, err := rerankStage(context.Background(), rr, "LeannSearcher", stageInput(5), 3, SearchConfig{RerankSkipIdentifiers: true})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if rr.got != nil {
		t.Fatal("reranker called for an identifier query")
	}
	if want := []int64{0, 1, 2}; !equalIDs(ids(got), want) {
		t.Fatalf("got %v, want first-stage %v", ids(got), want)
	}
	// Without the gate the reranker runs.
	_, _ = rerankStage(context.Background(), rr, "LeannSearcher", stageInput(5), 3, SearchConfig{})
	if rr.got == nil {
		t.Fatal("reranker not called without the gate")
	}
}

func TestRerankStage_ErrorKeepsOrder(t *testing.T) {
	rr := &reverseReranker{err: errors.New("down")}
	got, err := rerankStage(context.Background(), rr, "why is it slow", stageInput(5), 2, SearchConfig{})
	if err != nil {
		t.Fatalf("non-strict rerank should not return error: %v", err)
	}
	if want := []int64{0, 1}; !equalIDs(ids(got), want) {
		t.Fatalf("got %v, want %v", ids(got), want)
	}
}

func TestRerankStage_StrictErrorReturnsErr(t *testing.T) {
	rr := &reverseReranker{err: errors.New("model missing")}
	got, err := rerankStage(context.Background(), rr, "why is it slow", stageInput(5), 2, SearchConfig{StrictRerank: true})
	if err == nil {
		t.Fatalf("strict rerank must return error, got results %+v", got)
	}
	if !strings.Contains(err.Error(), "strict mode") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestIsIdentifierQuery(t *testing.T) {
	cases := map[string]bool{
		"":                                false,
		"LeannSearcher":                   true,
		"parse_args":                      true,
		"search":                          true,
		"func NewServer":                  true,
		"pkg.Func usage":                  true,
		"rerank results":                  false,
		"how does the reranker work":      false,
		"where is getConfig defined here": false,
	}
	for q, want := range cases {
		if got := IsIdentifierQuery(q); got != want {
			t.Errorf("IsIdentifierQuery(%q) = %v, want %v", q, got, want)
		}
	}
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRerankStage_MarksReranked(t *testing.T) {
	got, err := rerankStage(context.Background(), &reverseReranker{}, "how does it work", stageInput(5), 3, SearchConfig{})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	for _, r := range got {
		if !r.Reranked {
			t.Fatalf("result %d not marked reranked", r.ID)
		}
	}
	// Identifier queries skip the reranker and stay unmarked.
	got, err = rerankStage(context.Background(), &reverseReranker{}, "LeannSearcher", stageInput(5), 3, SearchConfig{RerankSkipIdentifiers: true})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got[0].Reranked {
		t.Fatal("first-stage results marked reranked")
	}
}

// A reranker that cannot work (Ollama has no rerank API) warns once per
// process, names the fix, and the search still returns the first-stage order.
func TestRerankStageWarnsOncePerProcess(t *testing.T) {
	var buf strings.Builder
	old := rerankWarnings
	rerankWarnings = &rerankWarner{out: &buf}
	defer func() { rerankWarnings = old }()

	rr := NewReranker(RerankerConfig{Provider: RerankerOllama, Model: "m"})
	in := []SearchResult{{ID: 1, Text: "a", Score: 2}, {ID: 2, Text: "b", Score: 1}}
	for i := 0; i < 3; i++ {
		out, err := rerankStage(context.Background(), rr, "what is a", in, 2, SearchConfig{})
		if err != nil || len(out) != 2 || out[0].ID != 1 || out[0].Reranked {
			t.Fatalf("call %d: first-stage order not kept: %+v err=%v", i, out, err)
		}
	}
	got := buf.String()
	if n := strings.Count(got, "reranker warning"); n != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", n, got)
	}
	if !strings.Contains(got, `rerank_provider to "eif"`) || !strings.Contains(got, "llamacpp") {
		t.Errorf("warning does not name the fix: %s", got)
	}
}
