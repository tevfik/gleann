package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

// resetLlamaInfo forgets what the process knows about reranker servers: the
// test servers get ports that are reused.
func resetLlamaInfo(t *testing.T) {
	t.Helper()
	llamaInfoMu.Lock()
	llamaInfo = map[string]*llamaServerInfo{}
	llamaInfoMu.Unlock()
}

// llamaOpts shapes the llama-server stand-in.
type llamaOpts struct {
	nCtx       int    // context per slot reported by /props
	ubatch     int    // longest pair it scores (physical batch size)
	refuse     string // refuse (as too large) any document containing this
	noProps    bool   // /props answers 404
	noTokenize bool   // /tokenize answers 404
	propsCode  int    // /props answers this status instead
	rerankCode int    // /v1/rerank answers this status with an error body
}

// llamaServer is a llama-server --reranking stand-in: one token per word,
// /props and /tokenize like the real one, and the refusal the real one gives
// for a pair longer than its physical batch size.
type llamaServer struct {
	*httptest.Server
	mu      sync.Mutex
	longest int // most tokens in one document it scored
	batches int // /v1/rerank requests with several documents
	single  int // with one document
	props   int // /props requests
	auth    string
}

func newLlamaServer(t *testing.T, o llamaOpts) *llamaServer {
	t.Helper()
	ls := &llamaServer{}
	words := func(s string) int { return len(strings.Fields(s)) }
	ls.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			ls.mu.Lock()
			ls.props++
			ls.mu.Unlock()
			if o.noProps {
				http.NotFound(w, r)
				return
			}
			if o.propsCode != 0 {
				http.Error(w, "loading", o.propsCode)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"default_generation_settings": map[string]any{"n_ctx": o.nCtx}})
		case "/tokenize":
			if o.noTokenize {
				http.NotFound(w, r)
				return
			}
			var req struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"tokens": make([]int, words(req.Content))})
		case "/v1/rerank":
			var req struct {
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			ls.mu.Lock()
			defer ls.mu.Unlock()
			ls.auth = r.Header.Get("Authorization")
			if len(req.Documents) == 1 {
				ls.single++
			} else {
				ls.batches++
			}
			if o.rerankCode != 0 {
				http.Error(w, "secret-internal-detail", o.rerankCode)
				return
			}
			type res struct {
				Index int     `json:"index"`
				Score float64 `json:"relevance_score"`
			}
			var out []res
			for i, d := range req.Documents {
				n := words(d)
				if n+words(req.Query)+2 > o.ubatch {
					http.Error(w, fmt.Sprintf(`{"error":{"code":500,"message":"input (%d tokens) is too large to process. increase the physical batch size (current batch size: %d)"}}`, n, o.ubatch), http.StatusInternalServerError)
					return
				}
				if o.refuse != "" && strings.Contains(d, o.refuse) {
					http.Error(w, `{"error":{"code":400,"message":"input is too large for this model"}}`, http.StatusBadRequest)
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

func newLlamaReranker(ls *llamaServer) *CrossEncoderReranker {
	return NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: ls.URL, Model: "m"})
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
	resetLlamaInfo(t)
	ls := newLlamaServer(t, llamaOpts{nCtx: 128, ubatch: 128})
	r := newLlamaReranker(ls)
	in := wordDocs(10, 500, 3000)
	out, rep, err := r.RerankWithReport(context.Background(), "two words", in, 3)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Skipped != 0 || len(out) != 3 || ls.single != 0 || ls.batches != 1 {
		t.Fatalf("report %+v, %d results, %d batches, %d single", rep, len(out), ls.batches, ls.single)
	}
	if ls.longest == 0 || ls.longest > 128-llamaCtxMargin-2 {
		t.Errorf("longest document scored = %d tokens, want 1..%d", ls.longest, 128-llamaCtxMargin-2)
	}
	if len(strings.Fields(out[0].Text)) != len(strings.Fields(in[int(out[0].ID)-1].Text)) {
		t.Errorf("results must keep their full text")
	}
}

// The limit that matters is the physical batch size, which /props does not
// show (a model with a big context and the default batch of 512): the
// server's refusal names it, gleann cuts to it and sends the batch once more,
// without going one by one.
func TestLlamacppLearnsBatchLimitFromRefusal(t *testing.T) {
	resetLlamaInfo(t)
	ls := newLlamaServer(t, llamaOpts{nCtx: 8192, ubatch: 512})
	r := newLlamaReranker(ls)
	out, rep, err := r.RerankWithReport(context.Background(), "q", wordDocs(10, 900, 2000), 3)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Skipped != 0 || len(out) != 3 || ls.batches != 2 || ls.single != 0 {
		t.Fatalf("report %+v, %d results, %d batches, %d single, want a retry and no one-by-one", rep, len(out), ls.batches, ls.single)
	}
	if ls.longest > 512-llamaCtxMargin {
		t.Errorf("longest = %d tokens", ls.longest)
	}
	// Learned: the next search is cut at once.
	ls.mu.Lock()
	ls.batches, ls.single = 0, 0
	ls.mu.Unlock()
	if _, _, err := newLlamaReranker(ls).RerankWithReport(context.Background(), "q", wordDocs(900, 900), 2); err != nil || ls.batches != 1 {
		t.Errorf("second search: err %v, %d requests", err, ls.batches)
	}
}

// With no /props (an older server) the pair limit is 512 tokens; with /props
// but no /tokenize the cut is by characters. Either way the request goes
// through.
func TestLlamacppWithoutPropsOrTokenizer(t *testing.T) {
	for name, o := range map[string]llamaOpts{
		"no props":    {noProps: true, ubatch: 512},
		"no tokenize": {nCtx: 512, noTokenize: true, ubatch: 512},
	} {
		t.Run(name, func(t *testing.T) {
			resetLlamaInfo(t)
			ls := newLlamaServer(t, o)
			_, rep, err := newLlamaReranker(ls).RerankWithReport(context.Background(), "q", wordDocs(5, 3000), 2)
			if err != nil || rep.Skipped != 0 {
				t.Fatalf("err %v, report %+v", err, rep)
			}
		})
	}
}

// max_doc_chars applies to the llamacpp provider as well.
func TestLlamacppHonoursMaxDocChars(t *testing.T) {
	resetLlamaInfo(t)
	ls := newLlamaServer(t, llamaOpts{nCtx: 10000, ubatch: 10000})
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
	resetLlamaInfo(t)
	ls := newLlamaServer(t, llamaOpts{nCtx: 4096, ubatch: 4096, refuse: "kelime kelime kelime kelime kelime"})
	out, rep, err := newLlamaReranker(ls).RerankWithReport(context.Background(), "q", wordDocs(1, 9, 2, 8), 4) // 2 and 4 are refused
	if err != nil {
		t.Fatal(err)
	}
	if rep.Total != 4 || rep.Skipped != 2 || strings.Contains(rep.Cause, "400") {
		t.Fatalf("report = %+v", rep)
	}
	if len(out) != 4 {
		t.Fatalf("got %d results, want all 4", len(out))
	}
	// Scored ones first (best score first), then the refused ones in input
	// order, scored below every reranker score.
	if out[0].ID != 3 || out[1].ID != 1 || out[2].ID != 2 || out[3].ID != 4 {
		t.Errorf("order = %d %d %d %d, want 3 1 2 4", out[0].ID, out[1].ID, out[2].ID, out[3].ID)
	}
	if !out[0].Reranked || !out[1].Reranked || out[2].Reranked || out[3].Reranked {
		t.Errorf("Reranked flags = %v %v %v %v", out[0].Reranked, out[1].Reranked, out[2].Reranked, out[3].Reranked)
	}
	if !(out[2].Score < out[1].Score && out[3].Score < out[2].Score) {
		t.Errorf("skipped candidates must score below the scored ones: %v %v %v", out[1].Score, out[2].Score, out[3].Score)
	}
}

// When the server refuses everything the reranker still returns an error,
// so the search keeps the first-stage order and says so.
func TestLlamacppAllRefusedIsAnError(t *testing.T) {
	resetLlamaInfo(t)
	ls := newLlamaServer(t, llamaOpts{nCtx: 4096, ubatch: 4096, refuse: "kelime"})
	if _, _, err := newLlamaReranker(ls).RerankWithReport(context.Background(), "q", wordDocs(2, 3), 2); err == nil {
		t.Fatal("expected an error when every candidate is refused")
	}
}

// Only a "too large" refusal starts the one-by-one fallback: a bad key, a
// wrong URL or a server that is loading fail at once, with one request.
func TestLlamacppOtherErrorsFailAtOnce(t *testing.T) {
	for _, code := range []int{401, 403, 404, 429, 503, 500} {
		resetLlamaInfo(t)
		ls := newLlamaServer(t, llamaOpts{nCtx: 4096, ubatch: 4096, rerankCode: code})
		_, _, err := newLlamaReranker(ls).RerankWithReport(context.Background(), "q", wordDocs(2, 3, 4), 3)
		if err == nil {
			t.Fatalf("HTTP %d: expected an error", code)
		}
		if ls.batches != 1 || ls.single != 0 {
			t.Errorf("HTTP %d: %d batch and %d single requests, want 1 and 0", code, ls.batches, ls.single)
		}
		if got := PublicRerankError(err); strings.Contains(got, "secret-internal-detail") || !strings.Contains(got, "HTTP") {
			t.Errorf("HTTP %d: public text %q", code, got)
		}
	}
}

// The one-by-one fallback is bounded: with a doc count far above the
// parallelism it still finishes, and a server that is slow stops it at the
// budget instead of running past the search deadline.
func TestLlamacppFallbackIsBounded(t *testing.T) {
	resetLlamaInfo(t)
	var inflight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path != "/v1/rerank" {
			http.NotFound(w, r)
			return
		}
		if len(req.Documents) > 1 {
			http.Error(w, "input is too large", http.StatusBadRequest)
			return
		}
		n := inflight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inflight.Add(-1)
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"index": 0, "relevance_score": 1.0}}})
	}))
	defer srv.Close()
	r := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: srv.URL, Model: "m"})
	out, rep, err := r.RerankWithReport(context.Background(), "q", wordDocs(1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1), 12)
	if err != nil || rep.Skipped != 0 || len(out) != 12 {
		t.Fatalf("err %v, report %+v, %d results", err, rep, len(out))
	}
	if peak.Load() > llamaFallbackParallel {
		t.Errorf("%d requests at once, want at most %d", peak.Load(), llamaFallbackParallel)
	}
}

// /props is read once per server, not once per search; a failure is
// remembered only briefly.
func TestLlamacppPropsCache(t *testing.T) {
	resetLlamaInfo(t)
	ls := newLlamaServer(t, llamaOpts{nCtx: 4096, ubatch: 4096})
	for i := 0; i < 3; i++ { // a new reranker per search, as REST makes them
		if _, err := newLlamaReranker(ls).Rerank(context.Background(), "q", wordDocs(2), 1); err != nil {
			t.Fatal(err)
		}
	}
	if ls.props != 1 {
		t.Errorf("/props read %d times for 3 searches, want 1", ls.props)
	}

	resetLlamaInfo(t)
	failing := newLlamaServer(t, llamaOpts{propsCode: 503, ubatch: 4096})
	for i := 0; i < 2; i++ {
		if _, err := newLlamaReranker(failing).Rerank(context.Background(), "q", wordDocs(2), 1); err != nil {
			t.Fatal(err)
		}
	}
	if failing.props != 1 {
		t.Errorf("a failed /props was read %d times within the failure window, want 1", failing.props)
	}
	// After the window it is asked again (not remembered for the process).
	llamaInfoMu.Lock()
	llamaInfo[llamaKey(failing.URL)].fetched = time.Now().Add(-2 * llamaPropsFailTTL)
	llamaInfoMu.Unlock()
	if _, err := newLlamaReranker(failing).Rerank(context.Background(), "q", wordDocs(2), 1); err != nil {
		t.Fatal(err)
	}
	if failing.props != 2 {
		t.Errorf("/props not read again after the failure window (%d reads)", failing.props)
	}
}

// A redirect from the reranker URL is not followed.
func TestRerankerDoesNotFollowRedirects(t *testing.T) {
	resetLlamaInfo(t)
	var hit atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Store(true) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/rerank", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	r := NewReranker(RerankerConfig{Provider: RerankerLlamacpp, BaseURL: srv.URL, Model: "m"})
	if _, err := r.Rerank(context.Background(), "q", wordDocs(2), 1); err == nil {
		t.Fatal("expected an error for a redirect")
	}
	if hit.Load() {
		t.Error("the redirect was followed")
	}
}

// rerankStage tells the caller, once per search, how many candidates were
// not scored, without the server's own text; the log line is rate limited.
func TestRerankStageWarnsPerSearchWithCount(t *testing.T) {
	resetLlamaInfo(t)
	ls := newLlamaServer(t, llamaOpts{nCtx: 4096, ubatch: 4096, refuse: "kelime kelime kelime kelime kelime"})
	r := newLlamaReranker(ls)
	var buf bytes.Buffer
	old := rerankWarnings
	rerankWarnings = &rerankWarner{out: &buf}
	defer func() { rerankWarnings = old }()

	var got []string
	opts := SearchConfig{OnRerankWarning: func(s string) { got = append(got, s) }}
	for i := 0; i < 2; i++ { // two searches: a message for each
		rerankStage(context.Background(), r, "a question here", wordDocs(1, 9, 2, 8), 4, opts)
	}
	if len(got) != 2 || !strings.Contains(got[0], "could not score 2 of 4 candidates") || strings.Contains(got[0], "refused") && strings.Contains(got[0], "{") {
		t.Errorf("callback got %q", got)
	}
	if n := strings.Count(buf.String(), "could not score 2 of 4 candidates"); n != 2 {
		t.Errorf("log lines = %d, want one per search with no interval:\n%s", n, buf.String())
	}

	// With an interval a busy server does not write a line per search.
	buf.Reset()
	rerankWarnings = &rerankWarner{out: &buf, interval: time.Hour}
	for i := 0; i < 3; i++ {
		rerankStage(context.Background(), r, "a question here", wordDocs(1, 9, 2, 8), 4, opts)
	}
	if n := strings.Count(buf.String(), "could not score"); n != 1 {
		t.Errorf("log lines = %d with an interval, want 1", n)
	}

	// A total failure is passed on too, without the server's text.
	got = nil
	resetLlamaInfo(t)
	bad := newLlamaServer(t, llamaOpts{nCtx: 4096, ubatch: 4096, rerankCode: 401})
	res, err := rerankStage(context.Background(), newLlamaReranker(bad), "a question here", wordDocs(1, 2), 2, SearchConfig{OnRerankWarning: func(s string) { got = append(got, s) }})
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "first-stage order") || strings.Contains(got[0], "secret-internal-detail") || len(res) != 2 {
		t.Errorf("failure callback = %q, results %d, err %v", got, len(res), err)
	}
}

func TestResolveRerankerConfig_ExplicitCodeModelKeepsCodeCut(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SearchConfig.RerankerConfig.Provider = RerankerEIF
	if rc := ResolveRerankerConfig(cfg, DefaultEIFCodeRerankModel); rc.MaxDocChars != DefaultEIFCodeRerankChars {
		t.Errorf("explicit %s: MaxDocChars %d, want %d", DefaultEIFCodeRerankModel, rc.MaxDocChars, DefaultEIFCodeRerankChars)
	}
	cfg.SearchConfig.RerankerConfig.MaxDocChars = 1200
	if rc := ResolveRerankerConfig(cfg, DefaultEIFCodeRerankModel); rc.MaxDocChars != 1200 {
		t.Errorf("an explicit cut must win: %d", rc.MaxDocChars)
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
