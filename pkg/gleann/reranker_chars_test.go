package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeEIF replaces the in-process engine with one that records the length of
// every document it scores.
func fakeEIF(t *testing.T) *[]int {
	t.Helper()
	old := eifRank
	t.Cleanup(func() { eifRank = old })
	var lens []int
	eifRank = func(_ context.Context, _, _ string, docs []string) ([]float32, error) {
		lens = nil
		for _, d := range docs {
			lens = append(lens, len([]rune(d)))
		}
		return make([]float32, len(docs)), nil
	}
	return &lens
}

func longCandidates(n int) []SearchResult {
	out := make([]SearchResult, n)
	for i := range out {
		out[i] = SearchResult{ID: int64(i + 1), Text: strings.Repeat("ü", 3000)}
	}
	return out
}

// The configured max_doc_chars reaches the in-process engine: 0 gives the
// default, a number that many characters, -1 the whole text. The results
// keep their full text.
func TestEIFRerankHonoursMaxDocChars(t *testing.T) {
	lens := fakeEIF(t)
	for _, c := range []struct{ cfg, want int }{
		{0, DefaultEIFRerankChars},
		{1234, 1234},
		{-1, 3000},
	} {
		cfg := DefaultConfig()
		cfg.SearchConfig.RerankerConfig.Provider = RerankerEIF
		cfg.SearchConfig.RerankerConfig.MaxDocChars = c.cfg
		r := NewReranker(ResolveRerankerConfig(cfg, ""))
		res := longCandidates(3)
		out, err := r.Rerank(context.Background(), "q", res, 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range *lens {
			if n != c.want {
				t.Errorf("max_doc_chars %d: engine scored %d characters, want %d", c.cfg, n, c.want)
			}
		}
		if len([]rune(out[0].Text)) != 3000 {
			t.Errorf("max_doc_chars %d: the result lost its full text", c.cfg)
		}
	}
}

// Results with equal IDs (several indexes) are cut like any other.
func TestEIFRerankCutsDuplicateIDs(t *testing.T) {
	lens := fakeEIF(t)
	r := NewReranker(RerankerConfig{Provider: RerankerEIF, Model: "m", MaxDocChars: 10})
	res := []SearchResult{{ID: 1, Text: strings.Repeat("a", 50)}, {ID: 1, Text: strings.Repeat("b", 50)}}
	if _, err := r.Rerank(context.Background(), "q", res, 2); err != nil {
		t.Fatal(err)
	}
	if len(*lens) != 2 || (*lens)[0] != 10 || (*lens)[1] != 10 {
		t.Errorf("lengths = %v, want both cut to 10", *lens)
	}
}

func TestResolveRerankerConfig_URLAndNoCut(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SearchConfig.RerankerConfig.BaseURL = "http://127.0.0.1:8791"
	rc := ResolveRerankerConfig(cfg, "")
	if rc.Provider != RerankerLlamacpp || rc.BaseURL != "http://127.0.0.1:8791" || rc.Model != DefaultServerRerankModel {
		t.Errorf("a URL with the auto engine selects llamacpp: %+v", rc)
	}
	cfg = DefaultConfig()
	cfg.SearchConfig.RerankerConfig.Provider = RerankerEIF
	cfg.SearchConfig.RerankerConfig.MaxDocChars = -1
	if rc := ResolveRerankerConfig(cfg, ""); rc.MaxDocChars != -1 {
		t.Errorf("-1 (no cut) must survive resolving: %+v", rc)
	}
}

// llamaServer is a llama-server --reranking stand-in: a context of nCtx
// tokens (one token per word), /props and /tokenize like the real one, and a
// refusal (HTTP 400) of any pair that does not fit or contains refuse.
type llamaServer struct {
	*httptest.Server
	mu      sync.Mutex
	longest int // most tokens in one document it scored
	batches int
	single  int
}

func newLlamaServer(t *testing.T, nCtx int, refuse string) *llamaServer {
	t.Helper()
	ls := &llamaServer{}
	words := func(s string) int { return len(strings.Fields(s)) }
	ls.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			_ = json.NewEncoder(w).Encode(map[string]any{"default_generation_settings": map[string]any{"n_ctx": nCtx}})
		case "/tokenize":
			var req struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			toks := make([]int, words(req.Content))
			_ = json.NewEncoder(w).Encode(map[string]any{"tokens": toks})
		case "/v1/rerank":
			var req struct {
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			ls.mu.Lock()
			defer ls.mu.Unlock()
			if len(req.Documents) == 1 {
				ls.single++
			} else {
				ls.batches++
			}
			type res struct {
				Index int     `json:"index"`
				Score float64 `json:"relevance_score"`
			}
			var out []res
			for i, d := range req.Documents {
				n := words(d)
				if n+words(req.Query)+2 > nCtx || (refuse != "" && strings.Contains(d, refuse)) {
					http.Error(w, `{"error":{"code":400,"message":"input is larger than the max context size"}}`, http.StatusBadRequest)
					return
				}
				if n > ls.longest {
					ls.longest = n
				}
				out = append(out, res{i, float64(n)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ls.Close)
	return ls
}

func wordDocs(counts ...int) []SearchResult {
	out := make([]SearchResult, len(counts))
	for i, n := range counts {
		out[i] = SearchResult{ID: int64(i + 1), Text: strings.TrimSpace(strings.Repeat("kelime ", n)), Score: float32(10 - i)}
	}
	return out
}

// Candidates longer than the server's context are cut to fit instead of
// failing the request (the first-stage order was silently kept before).
func TestLlamacppCutsToServerContext(t *testing.T) {
	ls := newLlamaServer(t, 64, "")
	r := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: ls.URL, Model: "m"})
	in := wordDocs(10, 500, 3000)
	out, rep, err := r.RerankWithReport(context.Background(), "two words", in, 3)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Skipped != 0 || len(out) != 3 {
		t.Fatalf("report %+v, %d results", rep, len(out))
	}
	if ls.longest == 0 || ls.longest > 64-llamaCtxMargin-2 {
		t.Errorf("longest document scored = %d tokens, want 1..%d", ls.longest, 64-llamaCtxMargin-2)
	}
	if len(strings.Fields(out[0].Text)) != len(strings.Fields(in[int(out[0].ID)-1].Text)) {
		t.Errorf("results must keep their full text")
	}
}

// max_doc_chars applies to the llamacpp provider as well.
func TestLlamacppHonoursMaxDocChars(t *testing.T) {
	ls := newLlamaServer(t, 10000, "")
	r := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: ls.URL, Model: "m", MaxDocChars: 14})
	if _, err := r.Rerank(context.Background(), "q", wordDocs(100), 1); err != nil {
		t.Fatal(err)
	}
	if ls.longest != 2 { // "kelime kelime" is 13 characters, the 14th is a space
		t.Errorf("document had %d tokens, want the 14-character cut (2 words)", ls.longest)
	}
}

// A server that still refuses a document: the others are scored, the
// refused one follows them, and the report counts it.
func TestLlamacppPartialRerank(t *testing.T) {
	ls := newLlamaServer(t, 4096, "kelime kelime kelime kelime kelime")
	r := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: ls.URL, Model: "m"})
	in := wordDocs(1, 9, 2, 8) // docs 2 and 4 are refused
	out, rep, err := r.RerankWithReport(context.Background(), "q", in, 4)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 4 || rep.Skipped != 2 || !strings.Contains(rep.Cause, "400") {
		t.Fatalf("report = %+v", rep)
	}
	if len(out) != 4 {
		t.Fatalf("got %d results, want all 4", len(out))
	}
	// Scored ones first (best score first), then the refused ones in input order.
	if out[0].ID != 3 || out[1].ID != 1 || out[2].ID != 2 || out[3].ID != 4 {
		t.Errorf("order = %d %d %d %d, want 3 1 2 4", out[0].ID, out[1].ID, out[2].ID, out[3].ID)
	}
	if !out[0].Reranked || !out[1].Reranked || out[2].Reranked || out[3].Reranked {
		t.Errorf("Reranked flags = %v %v %v %v", out[0].Reranked, out[1].Reranked, out[2].Reranked, out[3].Reranked)
	}
}

// When the server refuses everything the reranker still returns an error,
// so the search keeps the first-stage order and says so.
func TestLlamacppAllRefusedIsAnError(t *testing.T) {
	ls := newLlamaServer(t, 4096, "kelime")
	r := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: ls.URL, Model: "m"})
	if _, _, err := r.RerankWithReport(context.Background(), "q", wordDocs(2, 3), 2); err == nil {
		t.Fatal("expected an error when every candidate is refused")
	}
}

// rerankStage tells the caller, once per search, how many candidates were
// not scored.
func TestRerankStageWarnsPerSearchWithCount(t *testing.T) {
	ls := newLlamaServer(t, 4096, "kelime kelime kelime kelime kelime")
	r := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: ls.URL, Model: "m"})
	var buf bytes.Buffer
	old := rerankWarnings
	rerankWarnings = &rerankWarner{out: &buf}
	defer func() { rerankWarnings = old }()

	var got []string
	opts := SearchConfig{OnRerankWarning: func(s string) { got = append(got, s) }}
	for i := 0; i < 2; i++ { // two searches: two lines, not one per process
		rerankStage(context.Background(), r, "a question here", wordDocs(1, 9, 2, 8), 4, opts)
	}
	if len(got) != 2 || !strings.Contains(got[0], "could not score 2 of 4 candidates") {
		t.Errorf("callback got %q", got)
	}
	if n := strings.Count(buf.String(), "could not score 2 of 4 candidates"); n != 2 {
		t.Errorf("log lines = %d, want one per search:\n%s", n, buf.String())
	}

	// A total failure is passed on too (the log line stays once per process).
	got = nil
	opts2 := SearchConfig{OnRerankWarning: func(s string) { got = append(got, s) }}
	bad := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: "http://127.0.0.1:1", Model: "m"})
	res := rerankStage(context.Background(), bad, "a question here", wordDocs(1, 2), 2, opts2)
	if len(got) != 1 || !strings.Contains(got[0], "first-stage order") || len(res) != 2 {
		t.Errorf("failure callback = %q, results %d", got, len(res))
	}
}

// The code reranker keeps the cut it was measured with unless the user set
// one.
func TestEIFCodeModelUsesCodeCut(t *testing.T) {
	lens := fakeEIF(t)
	oldCheck := eifRerankModelInstalled
	t.Cleanup(func() { eifRerankModelInstalled = oldCheck })
	eifRerankModelInstalled = func(m string) bool { return m == DefaultEIFCodeRerankModel }
	code := make([]SearchResult, 2)
	for i := range code {
		code[i] = SearchResult{ID: int64(i), Text: strings.Repeat("x", 3000), Metadata: map[string]any{"source": "a.go"}}
	}
	for _, c := range []struct{ cfg, want int }{{0, DefaultEIFCodeRerankChars}, {1500, 1500}, {-1, 3000}} {
		cfg := DefaultConfig()
		cfg.SearchConfig.RerankerConfig.Provider = RerankerEIF
		cfg.SearchConfig.RerankerConfig.MaxDocChars = c.cfg
		if _, err := NewReranker(ResolveRerankerConfig(cfg, "")).Rerank(context.Background(), "q", code, 2); err != nil {
			t.Fatal(err)
		}
		if (*lens)[0] != c.want {
			t.Errorf("max_doc_chars %d: code candidates cut to %d, want %d", c.cfg, (*lens)[0], c.want)
		}
	}
}
