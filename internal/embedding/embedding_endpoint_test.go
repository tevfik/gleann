package embedding

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	gleann "github.com/tevfik/gleann/pkg/gleann"
)

// fakeEmbedServer is an OpenAI-compatible /v1/embeddings server that records
// what it receives. Every vector has one component: the text length.
type fakeEmbedServer struct {
	*httptest.Server
	mu        sync.Mutex
	paths     []string
	auths     []string
	batches   [][]string // texts of each embeddings request
	inFlight  atomic.Int32
	maxFlight atomic.Int32
	gate      chan struct{} // when non-nil, a request waits here until released
	arrived   chan struct{} // signalled when a request has been counted in flight
}

func newFakeEmbedServer(t *testing.T) *fakeEmbedServer {
	t.Helper()
	f := &fakeEmbedServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := f.inFlight.Add(1)
		defer f.inFlight.Add(-1)
		for {
			old := f.maxFlight.Load()
			if cur <= old || f.maxFlight.CompareAndSwap(old, cur) {
				break
			}
		}
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		var texts []string
		for k, v := range body {
			if k != "model" {
				_ = json.Unmarshal(v, &texts)
			}
		}
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.batches = append(f.batches, texts)
		f.mu.Unlock()
		if f.arrived != nil {
			f.arrived <- struct{}{}
		}
		if f.gate != nil {
			<-f.gate
		}
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		resp := struct {
			Data []item `json:"data"`
		}{}
		for i, s := range texts {
			resp.Data = append(resp.Data, item{Index: i, Embedding: []float32{float32(len(s))}})
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeEmbedServer) requests() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.batches...)
}

func epEnv(t *testing.T) {
	t.Helper()
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv(gleann.EmbeddingBaseURLEnv, "")
	t.Setenv(gleann.EmbeddingAPIKeyEnv, "")
}

func intp(n int) *int { return &n }

func TestSeparateChatAndEmbeddingServers(t *testing.T) {
	epEnv(t)
	chat := newFakeEmbedServer(t)
	emb := newFakeEmbedServer(t)
	cfg := gleann.Config{
		EmbeddingProvider: "openai", EmbeddingModel: "m",
		OpenAIBaseURL: chat.URL + "/v1", OpenAIAPIKey: "chat-key",
		EmbeddingBaseURL: emb.URL, EmbeddingAPIKey: "emb-key",
	}
	c := NewComputer(OptionsFromConfig(cfg, cfg.EmbeddingModel))
	if _, err := c.Compute(context.Background(), []string{"a", "bb"}); err != nil {
		t.Fatal(err)
	}
	if n := len(chat.requests()); n != 0 {
		t.Fatalf("the chat server received %d embedding requests", n)
	}
	if got := emb.requests(); len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("embedding server requests = %v", got)
	}
	if emb.paths[0] != "/v1/embeddings" || emb.auths[0] != "Bearer emb-key" {
		t.Fatalf("path %q auth %q", emb.paths[0], emb.auths[0])
	}
}

func TestEmbeddingServerUnsetUsesOpenAIServer(t *testing.T) {
	epEnv(t)
	chat := newFakeEmbedServer(t)
	cfg := gleann.Config{EmbeddingProvider: "openai", EmbeddingModel: "m", OpenAIBaseURL: chat.URL, OpenAIAPIKey: "chat-key"}
	c := NewComputer(OptionsFromConfig(cfg, "m"))
	if _, err := c.Compute(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if len(chat.requests()) != 1 || chat.auths[0] != "Bearer chat-key" {
		t.Fatalf("requests=%v auths=%v", chat.requests(), chat.auths)
	}
}

func TestEmbeddingEnvOverridesConfigKey(t *testing.T) {
	epEnv(t)
	cfgSrv := newFakeEmbedServer(t)
	envSrv := newFakeEmbedServer(t)
	t.Setenv(gleann.EmbeddingBaseURLEnv, envSrv.URL)
	t.Setenv(gleann.EmbeddingAPIKeyEnv, "env-key")
	cfg := gleann.Config{EmbeddingProvider: "openai", EmbeddingBaseURL: cfgSrv.URL, EmbeddingAPIKey: "cfg-key"}
	c := NewComputer(OptionsFromConfig(cfg, "m"))
	if _, err := c.Compute(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if len(cfgSrv.requests()) != 0 || len(envSrv.requests()) != 1 || envSrv.auths[0] != "Bearer env-key" {
		t.Fatalf("cfg=%d env=%d auth=%v", len(cfgSrv.requests()), len(envSrv.requests()), envSrv.auths)
	}
}

func texts(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "t"
	}
	return out
}

func TestEmbeddingBatchSizeIsHonoured(t *testing.T) {
	epEnv(t)
	srv := newFakeEmbedServer(t)
	cfg := gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: srv.URL, EmbeddingBatchSize: 7, EmbeddingConcurrency: 1}
	c := NewComputer(OptionsFromConfig(cfg, "m"))
	if _, err := c.Compute(context.Background(), texts(20)); err != nil {
		t.Fatal(err)
	}
	reqs := srv.requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d, want 3 (20 texts, batch 7)", len(reqs))
	}
	total := 0
	for _, r := range reqs {
		if len(r) > 7 {
			t.Fatalf("a request carried %d texts, batch size is 7", len(r))
		}
		total += len(r)
	}
	if total != 20 {
		t.Fatalf("texts sent = %d", total)
	}
}

func TestEmbeddingBatchOverrideBeatsBatchSize(t *testing.T) {
	cfg := gleann.Config{EmbeddingProvider: "openai", BatchSize: 50, Concurrency: 5, EmbeddingBatchSize: 3, EmbeddingConcurrency: 4}
	o := OptionsFromConfig(cfg, "m")
	if o.BatchSize != 3 || o.Concurrency != 4 {
		t.Fatalf("batch=%d concurrency=%d, want the embedding_* overrides", o.BatchSize, o.Concurrency)
	}
	cfg.EmbeddingBatchSize, cfg.EmbeddingConcurrency = 0, 0
	o = OptionsFromConfig(cfg, "m")
	if o.BatchSize != 50 || o.Concurrency != 5 {
		t.Fatalf("batch=%d concurrency=%d, want batch_size/concurrency when no override", o.BatchSize, o.Concurrency)
	}
}

// With concurrency 3 and three batches, all three requests must be in flight
// together: the handler holds each one until the third has arrived. With
// concurrency 1 the requests never overlap.
func TestEmbeddingConcurrencyIsHonoured(t *testing.T) {
	epEnv(t)
	srv := newFakeEmbedServer(t)
	srv.gate = make(chan struct{})
	srv.arrived = make(chan struct{}, 16)
	cfg := gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: srv.URL, EmbeddingBatchSize: 2, EmbeddingConcurrency: 3}
	c := NewComputer(OptionsFromConfig(cfg, "m"))
	done := make(chan error, 1)
	go func() { _, err := c.Compute(context.Background(), texts(6)); done <- err }()
	for i := 0; i < 3; i++ {
		<-srv.arrived
	}
	close(srv.gate) // all three arrived while none had been answered
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := srv.maxFlight.Load(); got != 3 {
		t.Fatalf("max in flight = %d, want 3", got)
	}

	serial := newFakeEmbedServer(t)
	cfg = gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: serial.URL, EmbeddingBatchSize: 2, EmbeddingConcurrency: 1}
	c = NewComputer(OptionsFromConfig(cfg, "m"))
	if _, err := c.Compute(context.Background(), texts(6)); err != nil {
		t.Fatal(err)
	}
	if got := serial.maxFlight.Load(); got != 1 {
		t.Fatalf("max in flight = %d, want 1", got)
	}
}

func longText() string { return strings.Repeat("word ", 1000) } // 5000 bytes

func sentLen(t *testing.T, srv *fakeEmbedServer) int {
	t.Helper()
	reqs := srv.requests()
	if len(reqs) != 1 || len(reqs[0]) != 1 {
		t.Fatalf("requests = %v", reqs)
	}
	return len(reqs[0][0])
}

func TestEmbeddingMaxCharsUnsetKeepsTokenEstimateCut(t *testing.T) {
	epEnv(t)
	srv := newFakeEmbedServer(t)
	cfg := gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: srv.URL}
	if _, err := NewComputer(OptionsFromConfig(cfg, "unknown-model")).Compute(context.Background(), []string{longText()}); err != nil {
		t.Fatal(err)
	}
	if n := sentLen(t, srv); n >= len(longText()) || n > 800 {
		t.Fatalf("sent %d bytes; unset must keep the token-estimate cut (about 800)", n)
	}
	// -1 is the same as unset.
	srv2 := newFakeEmbedServer(t)
	cfg = gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: srv2.URL, EmbeddingMaxChars: intp(-1)}
	if _, err := NewComputer(OptionsFromConfig(cfg, "unknown-model")).Compute(context.Background(), []string{longText()}); err != nil {
		t.Fatal(err)
	}
	if n := sentLen(t, srv2); n > 800 {
		t.Fatalf("sent %d bytes with -1", n)
	}
}

func TestEmbeddingMaxCharsZeroSendsWholeText(t *testing.T) {
	epEnv(t)
	srv := newFakeEmbedServer(t)
	cfg := gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: srv.URL, EmbeddingMaxChars: intp(0)}
	if _, err := NewComputer(OptionsFromConfig(cfg, "unknown-model")).Compute(context.Background(), []string{longText()}); err != nil {
		t.Fatal(err)
	}
	if n := sentLen(t, srv); n != len(longText()) {
		t.Fatalf("sent %d bytes, want the whole %d", n, len(longText()))
	}
}

func TestEmbeddingMaxCharsPositiveIsACap(t *testing.T) {
	epEnv(t)
	srv := newFakeEmbedServer(t)
	cfg := gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: srv.URL, EmbeddingMaxChars: intp(1234)}
	if _, err := NewComputer(OptionsFromConfig(cfg, "unknown-model")).Compute(context.Background(), []string{longText()}); err != nil {
		t.Fatal(err)
	}
	if n := sentLen(t, srv); n != 1234 {
		t.Fatalf("sent %d bytes, want 1234", n)
	}
}

func TestCapTextKeepsRunesWhole(t *testing.T) {
	s := strings.Repeat("é", 10) // 2 bytes each
	got := capText(s, 5)
	if got != strings.Repeat("é", 2) || len(got) != 4 {
		t.Fatalf("capText = %q (%d bytes), want two whole runes", got, len(got))
	}
	if capText("abc", 10) != "abc" {
		t.Fatal("short text changed")
	}
}

// The in-process engine tokenizes itself: unset means no character cut, an
// explicit cap still applies.
func TestCutPolicyEIFDefaultIsNoCut(t *testing.T) {
	eif := &Computer{provider: ProviderEIF, model: "m.gguf"}
	if got := eif.cutText(longText(), 1); got != longText() {
		t.Fatalf("eif default cut %d bytes", len(longText())-len(got))
	}
	eif.maxChars = intp(100)
	if got := eif.cutText(longText(), 1); len(got) != 100 {
		t.Fatalf("eif explicit cap gave %d bytes", len(got))
	}
	eif.maxChars = intp(-1)
	if got := eif.cutText(longText(), 1); got != longText() {
		t.Fatal("eif -1 must also mean no cut")
	}
	other := &Computer{provider: ProviderOpenAI, model: "m"}
	if got := other.cutText(longText(), 1); len(got) >= len(longText()) {
		t.Fatal("non-eif default must keep the token-estimate cut")
	}
}

// countingInner is an embedder that returns the byte length of what it got and
// records how many texts it computed.
type countingInner struct {
	cut   *Computer // supplies the cut policy and its cache salt
	calls atomic.Int32
}

func (c *countingInner) Compute(_ context.Context, texts []string) ([][]float32, error) {
	c.calls.Add(1)
	out := make([][]float32, len(texts))
	for i, s := range texts {
		out[i] = []float32{float32(len(c.cut.cutText(s, 1)))}
	}
	return out, nil
}
func (c *countingInner) ComputeSingle(ctx context.Context, s string) ([]float32, error) {
	v, err := c.Compute(ctx, []string{s})
	if err != nil {
		return nil, err
	}
	return v[0], nil
}
func (c *countingInner) Dimensions() int   { return 1 }
func (c *countingInner) ModelName() string { return c.cut.model }
func (c *countingInner) cacheSalt() string { return c.cut.cacheSalt() }

// A vector cached for a cut text must not be served once the cut policy
// changes, and a default-policy key stays the historical one.
func TestCacheKeyDistinguishesCutPolicy(t *testing.T) {
	dir := t.TempDir()
	text := longText()
	cutter := &countingInner{cut: &Computer{provider: ProviderOpenAI, model: "m"}}
	whole := &countingInner{cut: &Computer{provider: ProviderOpenAI, model: "m", maxChars: intp(0)}}

	v1, err := NewCachedComputer(cutter, CacheOptions{Dir: dir}).Compute(context.Background(), []string{text})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := NewCachedComputer(whole, CacheOptions{Dir: dir}).Compute(context.Background(), []string{text})
	if err != nil {
		t.Fatal(err)
	}
	if whole.calls.Load() != 1 {
		t.Fatal("the cache served a vector computed under a different cut policy")
	}
	if v1[0][0] == v2[0][0] {
		t.Fatalf("test setup: both policies gave length %v", v1[0][0])
	}
	// The same policy hits the cache.
	if _, err := NewCachedComputer(whole, CacheOptions{Dir: dir}).Compute(context.Background(), []string{text}); err != nil {
		t.Fatal(err)
	}
	if whole.calls.Load() != 1 {
		t.Fatal("the same policy missed its own cache entry")
	}
	if (&Computer{provider: ProviderOpenAI}).cacheSalt() != "" {
		t.Fatal("the default policy must keep the historical cache key")
	}
	if cacheKey("m", "x") != cacheKeySalted("m", "", "x") {
		t.Fatal("empty salt changed the historical key")
	}
}

// A separate embedding server only ever gets its own key: the OpenAI key from
// the environment must not fall in.
func TestSeparateEmbeddingServerIgnoresOpenAIEnvKey(t *testing.T) {
	epEnv(t)
	t.Setenv("OPENAI_API_KEY", "chat-env-key")
	srv := newFakeEmbedServer(t)
	cfg := gleann.Config{EmbeddingProvider: "openai", EmbeddingBaseURL: srv.URL}
	if _, err := NewComputer(OptionsFromConfig(cfg, "m")).Compute(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if srv.auths[0] != "" {
		t.Fatalf("the embedding server received %q", srv.auths[0])
	}
	// Same through the environment URL.
	srv2 := newFakeEmbedServer(t)
	t.Setenv(gleann.EmbeddingBaseURLEnv, srv2.URL)
	cfg = gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: "http://unused.invalid"}
	if _, err := NewComputer(OptionsFromConfig(cfg, "m")).Compute(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if srv2.auths[0] != "" {
		t.Fatalf("the env-URL server received %q", srv2.auths[0])
	}
	// Without a separate server the old environment fallback still applies.
	t.Setenv(gleann.EmbeddingBaseURLEnv, "")
	srv3 := newFakeEmbedServer(t)
	cfg = gleann.Config{EmbeddingProvider: "openai", OpenAIBaseURL: srv3.URL}
	if _, err := NewComputer(OptionsFromConfig(cfg, "m")).Compute(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if srv3.auths[0] != "Bearer chat-env-key" {
		t.Fatalf("shared server auth = %q", srv3.auths[0])
	}
}

func TestRetryCutOfOneByteCapIsNotWholeText(t *testing.T) {
	c := &Computer{provider: ProviderOpenAI, model: "m", maxChars: intp(1)}
	if got := c.cutText("abcdef", 2); len(got) != 1 {
		t.Fatalf("retry cut gave %d bytes, want 1", len(got))
	}
}

// The computer names its provider as the engine, the cache wrapper passes it on, and eif keys for the
// EmbeddingGemma-300m Dense-head fix differ from the old ones (other models and providers keep theirs).
func TestEngineNameAndGemmaSalt(t *testing.T) {
	var nilC *Computer
	if got := gleann.EmbedderEngine(nilC); got != "" {
		t.Fatalf("nil computer EngineName = %q", got)
	}
	c := &Computer{provider: ProviderEIF, model: "embeddinggemma-300M-Q8_0.gguf"}
	if c.EngineName() != "eif" {
		t.Fatalf("EngineName = %q", c.EngineName())
	}
	if got := gleann.EmbedderEngine(NewCachedComputer(c, CacheOptions{MemoryOnly: true})); got != "eif" {
		t.Fatalf("cached EngineName = %q", got)
	}
	if c.EngineRev() != gleann.GemmaDenseRev || gleann.EmbedderEngineRev(NewCachedComputer(c, CacheOptions{MemoryOnly: true})) != gleann.GemmaDenseRev {
		t.Errorf("EngineRev = %q", c.EngineRev())
	}
	if !strings.Contains(c.cacheSalt(), "gemma-dense") {
		t.Errorf("eif gemma-300m salt = %q", c.cacheSalt())
	}
	for _, o := range []*Computer{
		{provider: ProviderEIF, model: "embeddinggemma-2-Q8_0.gguf"},
		{provider: ProviderEIF, model: "embeddinggemma2-Q8_0.gguf"},
		{provider: ProviderEIF, model: "multilingual-e5-small"},
		{provider: ProviderOpenAI, model: "embeddinggemma-300m"},
	} {
		if strings.Contains(o.cacheSalt(), "gemma-dense") {
			t.Errorf("%s/%s must keep its cache keys, salt %q", o.provider, o.model, o.cacheSalt())
		}
	}
}
