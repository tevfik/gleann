package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"
)

// newMCPHTTPFixture builds an index-server with an embedded MCP endpoint
// behind the normal security middleware and returns the server, the handler
// and the httptest URL.
func newMCPHTTPFixture(t *testing.T, profile string) (*Server, http.Handler, *httptest.Server, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ollama := newFakeOllama(t)

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	cfg.Backend = "hnsw"
	cfg.EmbeddingProvider = "ollama"
	cfg.EmbeddingModel = fmt.Sprintf("mcp-http-model-%d", time.Now().UnixNano())
	cfg.OllamaHost = ollama.URL
	emb := embedding.NewComputer(embedding.Options{
		Provider: embedding.ProviderOllama,
		Model:    cfg.EmbeddingModel,
		BaseURL:  cfg.OllamaHost,
	})

	s := &Server{
		config:    cfg,
		embedder:  emb,
		searchers: make(map[string]*gleann.LeannSearcher),
		graphPool: newGraphDBPool(cfg.IndexDir),
	}
	s.SetMCPTools(profile)
	t.Cleanup(s.invalidateAllSearchers)
	t.Cleanup(func() {
		s.mcpMu.Lock()
		backend := s.mcpBackend
		s.mcpBackend = nil
		s.mcpMu.Unlock()
		if backend != nil {
			backend.Close()
		}
		s.graphPool.closeAll()
	})

	b, err := gleann.NewBuilder(cfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	items := []gleann.Item{
		{Text: "apple pie recipe", Metadata: map[string]any{"source": "a.md", "chunk_index": 0}},
		{Text: "banana bread", Metadata: map[string]any{"source": "b.md", "chunk_index": 0}},
		{Text: "cherry tart dessert", Metadata: map[string]any{"source": "c.md", "chunk_index": 0}},
	}
	if err := b.Build(context.Background(), "idx", items); err != nil {
		t.Fatalf("Build: %v", err)
	}

	mux := s.buildMux()
	st, err := auth.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	admin, _, err := st.EnsureAdmin()
	if err != nil {
		t.Fatal(err)
	}
	queryTok, err := st.Create("query-token", auth.ScopeQuery)
	if err != nil {
		t.Fatal(err)
	}
	h := securityMiddleware(newSecurityConfig("127.0.0.1:0", st, nil), withMiddleware(mux))
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return s, h, ts, admin, queryTok
}

func newMCPHTTPClient(t *testing.T, endpoint, token string) *mcpclient.Client {
	t.Helper()
	ctx := context.Background()
	c, err := mcpclient.NewStreamableHttpClient(endpoint, transport.WithHTTPHeaders(map[string]string{
		"Authorization": "Bearer " + token,
	}))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if err := c.Start(ctx); err != nil {
		t.Fatalf("start client: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "gleann-test", Version: "1.0"},
		},
	}); err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return c
}

func callMCPTool(t *testing.T, c *mcpclient.Client, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	var req mcp.CallToolRequest
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := c.CallTool(context.Background(), req)
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return res
}

func structuredErrorCode(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal structured error: %v (%s)", err, raw)
	}
	return env.Error.Code
}

func toolNames(res *mcp.ListToolsResult) map[string]bool {
	names := make(map[string]bool, len(res.Tools))
	for _, tool := range res.Tools {
		names[tool.Name] = true
	}
	return names
}

func TestMCPStreamableHTTP_RequiresAuth(t *testing.T) {
	_, _, ts, _, _ := newMCPHTTPFixture(t, "full")

	resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST /mcp without token = %d, want 401", resp.StatusCode)
	}

	// GET /mcp (SSE stream) must also require auth rather than falling into
	// the public static web UI branch.
	getResp, err := http.Get(ts.URL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /mcp without token = %d, want 401", getResp.StatusCode)
	}
}

func TestMCPStreamableHTTP_CoreProfile(t *testing.T) {
	_, _, ts, admin, _ := newMCPHTTPFixture(t, "core")
	c := newMCPHTTPClient(t, ts.URL+"/mcp", admin)
	res, err := c.ListTools(context.Background(), mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := toolNames(res)
	if len(names) != 12 {
		t.Errorf("core profile has %d tools, want 12", len(names))
	}
	if names["gleann_health"] || names["gleann_index_file"] || names["gleann_retrieve"] {
		t.Errorf("core profile exposes parity tools: %v", names)
	}
	if !names["gleann_search"] || !names["gleann_read"] {
		t.Errorf("core profile misses essential tools: %v", names)
	}
}

func TestMCPStreamableHTTP_AuthScopesAndLifecycle(t *testing.T) {
	_, h, ts, admin, queryTok := newMCPHTTPFixture(t, "full")
	endpoint := ts.URL + "/mcp"

	// Query-scope client: read tools work, mutating/all-index tools are
	// refused with a structured unauthorized error.
	query := newMCPHTTPClient(t, endpoint, queryTok)
	list, err := query.ListTools(context.Background(), mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := toolNames(list)
	for _, want := range []string{"gleann_health", "gleann_storage", "gleann_passages", "gleann_retrieve", "gleann_index_file", "gleann_index_delete"} {
		if !names[want] {
			t.Errorf("full profile missing %s", want)
		}
	}

	if res := callMCPTool(t, query, "gleann_health", nil); res.IsError {
		t.Errorf("query token health failed: %#v", res.Content)
	}
	if res := callMCPTool(t, query, "gleann_list", map[string]any{}); res.IsError {
		t.Errorf("query token list failed: %#v", res.Content)
	}
	if res := callMCPTool(t, query, "gleann_list", map[string]any{"all": true}); !res.IsError || structuredErrorCode(t, res) != "unauthorized" {
		t.Errorf("query token list all = %#v", res.StructuredContent)
	}
	if res := callMCPTool(t, query, "gleann_index_file", map[string]any{
		"index": "q", "source_name": "q.md", "content_base64": base64.StdEncoding.EncodeToString([]byte("nope")),
	}); !res.IsError || structuredErrorCode(t, res) != "unauthorized" {
		t.Errorf("query token upload = %#v", res.StructuredContent)
	}
	if res := callMCPTool(t, query, "gleann_index_delete", map[string]any{"index": "idx"}); !res.IsError || structuredErrorCode(t, res) != "unauthorized" {
		t.Errorf("query token delete = %#v", res.StructuredContent)
	}

	// Admin-scope client: all-index listing, upload, search and delete share
	// the running server's cache and locks.
	adminClient := newMCPHTTPClient(t, endpoint, admin)
	if res := callMCPTool(t, adminClient, "gleann_list", map[string]any{"all": true}); res.IsError {
		t.Errorf("admin list all failed: %#v", res.Content)
	}

	body := []byte("# Uploaded\n\nMCP streamable upload body text.\n")
	upRes := callMCPTool(t, adminClient, "gleann_index_file", map[string]any{
		"index": "up", "source_name": "notes.md",
		"content_base64": base64.StdEncoding.EncodeToString(body),
	})
	if upRes.IsError {
		t.Fatalf("admin upload failed: %#v", upRes.StructuredContent)
	}

	// A search through the REST handler sees the new index in the same
	// process and populates the shared searcher cache.
	restSearch := func(index string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/indexes/"+index+"/search",
			strings.NewReader(`{"query":"uploaded","top_k":1}`))
		req.Host = ts.Listener.Addr().String()
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, body := restSearch("up"); code != http.StatusOK {
		t.Fatalf("search after upload = %d: %s", code, body)
	}

	// MCP search of an existing index through the shared runtime.
	if res := callMCPTool(t, adminClient, "gleann_search", map[string]any{
		"index": "idx", "query": "cherry tart dessert", "top_k": 1,
	}); res.IsError {
		t.Fatalf("mcp search failed: %#v", res.Content)
	}

	// Non-empty upload conflict remains structured.
	if res := callMCPTool(t, adminClient, "gleann_index_file", map[string]any{
		"index": "up", "source_name": "again.md",
		"content_base64": base64.StdEncoding.EncodeToString([]byte("more")),
	}); !res.IsError || structuredErrorCode(t, res) != "already_exists" {
		t.Errorf("duplicate upload = %#v", res.StructuredContent)
	}

	delRes := callMCPTool(t, adminClient, "gleann_index_delete", map[string]any{"index": "up"})
	if delRes.IsError {
		t.Fatalf("delete failed: %#v", delRes.StructuredContent)
	}
	raw, _ := json.Marshal(delRes.StructuredContent)
	if !bytes.Contains(raw, []byte(`"deleted":true`)) {
		t.Errorf("delete payload = %s", raw)
	}
	// The delete invalidated the REST server's cached searcher: the next
	// search must not answer from a removed index.
	if code, body := restSearch("up"); code != http.StatusNotFound {
		t.Errorf("search after delete = %d, want 404: %s", code, body)
	}
}

// newMCPHTTPClient speaks the newest protocol version, which has no sessions.
// Clients of the versions with an initialize handshake get the same scopes.
func TestMCPStreamableHTTP_SessionClientScopes(t *testing.T) {
	_, _, ts, admin, queryTok := newMCPHTTPFixture(t, "full")
	for _, tc := range []struct {
		token   string
		refused bool
	}{{queryTok, true}, {admin, false}} {
		tr, err := transport.NewStreamableHTTP(ts.URL+"/mcp", transport.WithHTTPHeaders(map[string]string{
			"Authorization": "Bearer " + tc.token,
		}))
		if err != nil {
			t.Fatal(err)
		}
		c := mcpclient.NewClient(tr, mcpclient.WithProtocolVersion(mcp.LATEST_LEGACY_PROTOCOL_VERSION))
		if err := c.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		init, err := c.Initialize(context.Background(), mcp.InitializeRequest{Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_LEGACY_PROTOCOL_VERSION,
			ClientInfo:      mcp.Implementation{Name: "gleann-test", Version: "1.0"},
		}})
		if err != nil {
			t.Fatalf("initialize: %v", err)
		}
		if init.ProtocolVersion != mcp.LATEST_LEGACY_PROTOCOL_VERSION || tr.GetSessionId() == "" {
			t.Fatalf("negotiated %s, session %q", init.ProtocolVersion, tr.GetSessionId())
		}
		if res := callMCPTool(t, c, "gleann_search", map[string]any{"index": "idx", "query": "cherry", "top_k": 1}); res.IsError {
			t.Errorf("search failed: %#v", res.Content)
		}
		res := callMCPTool(t, c, "gleann_storage", nil)
		if res.IsError != tc.refused || (tc.refused && structuredErrorCode(t, res) != "unauthorized") {
			t.Errorf("storage (refused = %v) = %#v", tc.refused, res.StructuredContent)
		}
	}
}

func TestMCPStreamableHTTP_ConcurrentSearchAndUpload(t *testing.T) {
	_, _, ts, admin, _ := newMCPHTTPFixture(t, "full")
	endpoint := ts.URL + "/mcp"

	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			c, err := mcpclient.NewStreamableHttpClient(endpoint, transport.WithHTTPHeaders(map[string]string{
				"Authorization": "Bearer " + admin,
			}))
			if err != nil {
				errCh <- err
				return
			}
			defer c.Close()
			if err := c.Start(ctx); err != nil {
				errCh <- err
				return
			}
			if _, err := c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{
				ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
				ClientInfo:      mcp.Implementation{Name: "gleann-test", Version: "1.0"},
			}}); err != nil {
				errCh <- err
				return
			}
			for j := 0; j < 5; j++ {
				var req mcp.CallToolRequest
				req.Params.Name = "gleann_search"
				req.Params.Arguments = map[string]any{"index": "idx", "query": "apple pie recipe", "top_k": 1}
				res, err := c.CallTool(ctx, req)
				if err != nil {
					errCh <- err
					return
				}
				if res.IsError {
					errCh <- fmt.Errorf("concurrent search failed: %#v", res.Content)
					return
				}
			}
		}()
	}

	adminClient := newMCPHTTPClient(t, endpoint, admin)
	up := callMCPTool(t, adminClient, "gleann_index_file", map[string]any{
		"index": "raceup", "source_name": "race.md",
		"content_base64": base64.StdEncoding.EncodeToString([]byte("# Race\n\nconcurrent upload body text.\n")),
	})
	if up.IsError {
		t.Fatalf("upload during searches failed: %#v", up.StructuredContent)
	}
	del := callMCPTool(t, adminClient, "gleann_index_delete", map[string]any{"index": "raceup"})
	if del.IsError {
		t.Fatalf("delete during searches failed: %#v", del.StructuredContent)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}

func TestMCPStreamableHTTP_DisabledByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	s := &Server{config: cfg, searchers: make(map[string]*gleann.LeannSearcher)}
	mux := s.buildMux()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
	if w.Code != http.StatusNotFound {
		t.Errorf("disabled /mcp = %d, want 404", w.Code)
	}
	if s.mcpBackend != nil {
		t.Error("MCP backend created without opting in")
	}
}
