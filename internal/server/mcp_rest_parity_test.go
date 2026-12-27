package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"
)

func newSlowFakeOllama(t *testing.T, delay time.Duration) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/embed" || r.URL.Path == "/api/embeddings" {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
			var req struct {
				Input any `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			n := 1
			if arr, ok := req.Input.([]any); ok && len(arr) > 0 {
				n = len(arr)
			}
			vecs := make([][]float32, n)
			for i := range vecs {
				vecs[i] = []float32{0.5, 0.5, 0.5, 0.5}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestMCPStreamableHTTP_TimeoutsAndParity(t *testing.T) {
	orig := globalTimeouts
	t.Cleanup(func() { globalTimeouts = orig })

	t.Run("timeout_config_mcp_tool_mapping", func(t *testing.T) {
		tc := timeoutConfig{
			ask:    5 * time.Minute,
			search: 30 * time.Second,
			build:  10 * time.Minute,
			dflt:   60 * time.Second,
		}
		if got := tc.mcpTool("gleann_index_file", 2*time.Minute); got != 12*time.Minute {
			t.Errorf("gleann_index_file = %s, want 12m", got)
		}
		if got := tc.mcpTool("gleann_sync", time.Minute); got != 11*time.Minute {
			t.Errorf("gleann_sync = %s, want 11m", got)
		}
		if got := tc.mcpTool("gleann_ask", 0); got != 5*time.Minute {
			t.Errorf("gleann_ask = %s, want 5m", got)
		}
		if got := tc.mcpTool("gleann_search", 0); got != 30*time.Second {
			t.Errorf("gleann_search = %s, want 30s", got)
		}
		if got := tc.mcpTool("gleann_retrieve", 0); got != 30*time.Second {
			t.Errorf("gleann_retrieve = %s, want 30s", got)
		}
		if got := tc.mcpTool("gleann_storage", 0); got != 60*time.Second {
			t.Errorf("gleann_storage = %s, want 60s", got)
		}
		if got := pickTimeout("/mcp"); got != orig.build {
			t.Errorf("pickTimeout(/mcp) = %s, want build timeout %s", got, orig.build)
		}
		postReq := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		postReq.Header.Set("Accept", "application/json, text/event-stream")
		if isStreamingRequest(postReq) {
			t.Error("POST /mcp must not bypass timeout middleware")
		}
		getReq := httptest.NewRequest(http.MethodGet, "/mcp", nil)
		if !isStreamingRequest(getReq) {
			t.Error("GET /mcp SSE stream must be treated as streaming")
		}
	})

	t.Run("slow_index_file_uses_build_timeout_not_default", func(t *testing.T) {
		globalTimeouts = timeoutConfig{
			ask:    2 * time.Second,
			search: 2 * time.Second,
			build:  time.Minute, // the disk of a CI runner can stall for many seconds
			dflt:   50 * time.Millisecond,
		}
		s, _, ts, admin, _ := newMCPHTTPFixture(t, "full")
		slow := newSlowFakeOllama(t, 120*time.Millisecond)
		s.cfgMu.Lock()
		s.config.OllamaHost = slow.URL
		s.embedder = embedding.NewComputer(embedding.Options{
			Provider: embedding.ProviderOllama,
			Model:    s.config.EmbeddingModel,
			BaseURL:  slow.URL,
		})
		s.cfgMu.Unlock()

		c := newMCPHTTPClient(t, ts.URL+"/mcp", admin)
		content := base64.StdEncoding.EncodeToString([]byte("Hello world document for MCP build timeout parity."))
		res := callMCPTool(t, c, "gleann_index_file", map[string]any{
			"index":          "slow-upload",
			"source_name":    "note.txt",
			"content_base64": content,
		})
		if res.IsError {
			t.Fatalf("expected slow gleann_index_file to succeed under build timeout, got error: %+v", res.StructuredContent)
		}
	})

	t.Run("tool_exceeding_timeout_returns_structured_timeout", func(t *testing.T) {
		globalTimeouts = timeoutConfig{
			ask:    2 * time.Second,
			search: 80 * time.Millisecond,
			build:  5 * time.Second,
			dflt:   2 * time.Second,
		}
		s, _, ts, admin, _ := newMCPHTTPFixture(t, "full")
		slow := newSlowFakeOllama(t, 400*time.Millisecond)
		s.cfgMu.Lock()
		s.config.OllamaHost = slow.URL
		s.embedder = embedding.NewComputer(embedding.Options{
			Provider: embedding.ProviderOllama,
			Model:    s.config.EmbeddingModel,
			BaseURL:  slow.URL,
		})
		s.cfgMu.Unlock()
		s.invalidateAllSearchers()
		sr, release, err := s.acquireSearcher(context.Background(), "idx")
		if err != nil {
			t.Fatalf("pre-warm acquireSearcher: %v", err)
		}
		release()
		_ = sr

		c := newMCPHTTPClient(t, ts.URL+"/mcp", admin)
		res := callMCPTool(t, c, "gleann_retrieve", map[string]any{
			"indexes": []string{"idx"},
			"query":   "apple pie",
		})
		if !res.IsError {
			t.Fatalf("expected timeout error from slow gleann_retrieve, got success: %+v", res.StructuredContent)
		}
		if code := structuredErrorCode(t, res); code != "timeout" {
			t.Fatalf("error code = %q, want timeout", code)
		}
	})

	t.Run("caller_timeout_does_not_retire_healthy_searcher", func(t *testing.T) {
		globalTimeouts = orig
		s, _, _, _, _ := newMCPHTTPFixture(t, "full")
		want, release, err := s.acquireSearcher(context.Background(), "idx")
		if err != nil {
			t.Fatalf("initial acquireSearcher: %v", err)
		}
		release()

		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		if _, _, err := s.acquireSearcher(expiredCtx, "idx"); err != context.DeadlineExceeded {
			t.Fatalf("expired acquireSearcher err = %v, want %v", err, context.DeadlineExceeded)
		}

		s.mu.RLock()
		got := s.searchers["idx"]
		s.mu.RUnlock()
		if got != want {
			t.Fatalf("cached searcher was retired on caller timeout: got %p, want %p", got, want)
		}
	})

	t.Run("retrieve_reads_live_server_config", func(t *testing.T) {
		globalTimeouts = orig
		s, _, ts, admin, _ := newMCPHTTPFixture(t, "full")
		// Initialize backend BEFORE mutating config so a stale snapshot would miss updates.
		_ = s.ensureMCPBackend()

		b, err := gleann.NewBuilder(s.config, s.embedder)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Build(context.Background(), "idx2", []gleann.Item{
			{Text: "apple pie with cinnamon", Metadata: map[string]any{"source": "d.md", "chunk_index": 0}},
		}); err != nil {
			t.Fatal(err)
		}

		// Enable live proxy cover and top_k=1 after backend creation.
		s.cfgMu.Lock()
		s.config.ProxyCover = true
		s.config.ProxyCoverMargin = 0.5
		s.config.ProxyCoverShare = 0.1
		s.config.ProxyCoverFloor = 0.01
		s.config.SearchConfig.TopK = 1
		s.cfgMu.Unlock()

		c := newMCPHTTPClient(t, ts.URL+"/mcp", admin)
		res := callMCPTool(t, c, "gleann_retrieve", map[string]any{
			"indexes": []string{"idx", "idx2"},
			"query":   "apple pie",
		})
		if res.IsError {
			t.Fatalf("gleann_retrieve failed: %+v", res.StructuredContent)
		}
		raw, _ := json.Marshal(res.StructuredContent)
		var out struct {
			Passages []struct {
				Index string `json:"index"`
			} `json:"passages"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Passages) == 0 {
			t.Fatalf("expected at least one passage from live-config retrieve, got %s", raw)
		}
	})

	t.Run("index_delete_runs_rest_hooks_and_webhooks", func(t *testing.T) {
		globalTimeouts = orig
		resetWebhooks()
		t.Cleanup(resetWebhooks)
		t.Setenv("GLEANN_WEBHOOK_ALLOW_PRIVATE", "1")

		var webhookFired atomic.Int32
		hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			webhookFired.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(hookSrv.Close)

		globalWebhooks.mu.Lock()
		globalWebhooks.webhooks = append(globalWebhooks.webhooks, Webhook{
			URL:    hookSrv.URL,
			Events: []string{"index_deleted"},
		})
		globalWebhooks.mu.Unlock()

		s, _, ts, admin, _ := newMCPHTTPFixture(t, "full")
		var hookCalled atomic.Bool
		s.deleteHook = func(name string) {
			if name == "idx" {
				hookCalled.Store(true)
			}
		}

		c := newMCPHTTPClient(t, ts.URL+"/mcp", admin)
		res := callMCPTool(t, c, "gleann_index_delete", map[string]any{"index": "idx"})
		if res.IsError {
			t.Fatalf("gleann_index_delete failed: %+v", res.StructuredContent)
		}
		if !hookCalled.Load() {
			t.Error("expected REST deleteHook to run during gleann_index_delete")
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && webhookFired.Load() == 0 {
			time.Sleep(15 * time.Millisecond)
		}
		if webhookFired.Load() == 0 {
			t.Error("expected index_deleted webhook to fire during gleann_index_delete")
		}
	})

	t.Run("storage_reuses_cached_data_usage", func(t *testing.T) {
		globalTimeouts = orig
		s, _, ts, admin, _ := newMCPHTTPFixture(t, "full")
		home := t.TempDir()
		t.Setenv("GLEANN_CONFIG_DIR", home)
		s.dataUsage.mu.Lock()
		s.dataUsage.dir = home
		s.dataUsage.ttl = time.Hour
		s.dataUsage.at = time.Now()
		s.dataUsage.usage = gleann.DirUsage{Bytes: 424242}
		s.dataUsage.mu.Unlock()

		c := newMCPHTTPClient(t, ts.URL+"/mcp", admin)
		res := callMCPTool(t, c, "gleann_storage", map[string]any{})
		if res.IsError {
			t.Fatalf("gleann_storage failed: %+v", res.StructuredContent)
		}
		raw, _ := json.Marshal(res.StructuredContent)
		var rep gleann.StorageReport
		if err := json.Unmarshal(raw, &rep); err != nil {
			t.Fatal(err)
		}
		if rep.DataBytes != 424242 {
			t.Fatalf("expected cached DataBytes=424242 from Server.dataUsage, got %d (%s)", rep.DataBytes, raw)
		}
		_ = fmt.Sprintf("%d", rep.DataBytes)
	})
}
