package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ssrfFront wraps the route in the real security middleware (auth off, or the
// given store), the way the server runs it.
func ssrfFront(s *Server, store *auth.Store) http.Handler {
	s.sec = newSecurityConfig("127.0.0.1:8081", store, []string{"http://listed.example"})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/proxy/models", s.handleProxyModels)
	return securityMiddleware(s.sec, mux)
}

func ssrfGet(h http.Handler, target string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Host = "127.0.0.1:8081"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func ssrfUpstream(t *testing.T, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return ts, &hits
}

func TestProxyModels_ForeignBrowserRefusedSameOriginAllowed(t *testing.T) {
	t.Setenv("GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE", "1")
	up, hits := ssrfUpstream(t, `{"models":[{"name":"m1"}]}`)
	s := &Server{config: gleann.Config{OllamaHost: "http://127.0.0.1:1"}}
	h := ssrfFront(s, nil)
	target := "/api/proxy/models?provider=ollama&host=" + url.QueryEscape(up.URL)

	foreign := []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
		{"Origin": "http://evil.example"},
		{"Origin": "null"},
		{"Referer": "http://evil.example/page"},
		{"Origin": "http://127.0.0.1:3000"},
	}
	for _, hdr := range foreign {
		if rec := ssrfGet(h, target, hdr); rec.Code != http.StatusForbidden {
			t.Errorf("%v: want 403, got %d %s", hdr, rec.Code, rec.Body)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("a refused request reached the upstream %d times", hits.Load())
	}
	allowed := []map[string]string{
		nil, // CLI, curl, MCP
		{"Sec-Fetch-Site": "same-origin"},
		{"Sec-Fetch-Site": "none"},
		{"Origin": "http://127.0.0.1:8081"},
		{"Referer": "http://127.0.0.1:8081/ui"},
		{"Origin": "http://listed.example", "Sec-Fetch-Site": "cross-site"},
	}
	for _, hdr := range allowed {
		if rec := ssrfGet(h, target, hdr); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "m1") {
			t.Errorf("%v: want 200 with models, got %d %s", hdr, rec.Code, rec.Body)
		}
	}
}

func TestProxyModels_QueryScopeCannotUseRoute(t *testing.T) {
	st, err := auth.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q, _ := st.Create("q", auth.ScopeQuery)
	a, _ := st.Create("a", auth.ScopeAdmin)
	t.Setenv("GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE", "1")
	up, hits := ssrfUpstream(t, `{"models":[{"name":"m1"}]}`)
	s := &Server{config: gleann.Config{OllamaHost: up.URL}}
	h := ssrfFront(s, st)
	target := "/api/proxy/models?provider=ollama&host=" + url.QueryEscape(up.URL)

	if rec := ssrfGet(h, target, map[string]string{"Authorization": "Bearer " + q}); rec.Code != http.StatusForbidden || hits.Load() != 0 {
		t.Fatalf("query token: %d hits=%d", rec.Code, hits.Load())
	}
	if rec := ssrfGet(h, target, map[string]string{"Authorization": "Bearer " + a}); rec.Code != http.StatusOK {
		t.Fatalf("admin token: %d %s", rec.Code, rec.Body)
	}
	// Second line: a handler that does see a query scope refuses another host
	// but serves the configured one.
	for host, want := range map[string]int{"http://203.0.113.9": http.StatusForbidden, up.URL: http.StatusOK} {
		req := httptest.NewRequest(http.MethodGet, "/api/proxy/models?provider=ollama&host="+url.QueryEscape(host), nil)
		req = req.WithContext(a2a.WithScope(req.Context(), string(auth.ScopeQuery)))
		rec := httptest.NewRecorder()
		s.handleProxyModels(rec, req)
		if rec.Code != want {
			t.Errorf("query scope, host %s: want %d got %d", host, want, rec.Code)
		}
	}
}

func TestProxyModels_NoRedirectNoBodyEcho(t *testing.T) {
	t.Setenv("GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE", "1")
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(`{"models":[{"name":"leaked"}]}`))
	}))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/api/tags", http.StatusFound)
	}))
	defer redir.Close()
	s := &Server{config: gleann.Config{OllamaHost: "http://127.0.0.1:1"}}
	h := ssrfFront(s, nil)
	rec := ssrfGet(h, "/api/proxy/models?provider=ollama&host="+url.QueryEscape(redir.URL), nil)
	if rec.Code == http.StatusOK || targetHits.Load() != 0 || strings.Contains(rec.Body.String(), "leaked") {
		t.Fatalf("redirect followed: %d hits=%d %s", rec.Code, targetHits.Load(), rec.Body)
	}

	// An upstream error body and a refused connection are not echoed.
	secret, _ := ssrfUpstream(t, "SECRET-INTERNAL-PAGE not json")
	rec = ssrfGet(h, "/api/proxy/models?provider=ollama&host="+url.QueryEscape(secret.URL), nil)
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "SECRET") {
		t.Fatalf("upstream body echoed: %d %s", rec.Code, rec.Body)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	dead := closed.URL
	closed.Close()
	rec = ssrfGet(h, "/api/proxy/models?provider=ollama&host="+url.QueryEscape(dead), nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "127.0.0.1") || strings.Contains(rec.Body.String(), "refused") {
		t.Fatalf("network error echoed: %d %s", rec.Code, rec.Body)
	}
}

func TestProxyModels_StoredKeyNotLeakedToRefusedOrOtherHost(t *testing.T) {
	t.Setenv("GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE", "1")
	var auth atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"data":[{"id":"x"}]}`))
	}))
	defer up.Close()
	s := &Server{config: gleann.Config{OpenAIBaseURL: "http://configured.invalid/v1", OpenAIAPIKey: "sk-stored"}}
	h := ssrfFront(s, nil)
	rec := ssrfGet(h, "/api/proxy/models?provider=openai&apikey=********&host="+url.QueryEscape(up.URL), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if v, _ := auth.Load().(string); v != "" {
		t.Fatalf("stored key sent to another host: %q", v)
	}
	if strings.Contains(rec.Body.String(), "sk-stored") {
		t.Fatal("stored key in the response")
	}
}

func TestForeignBrowserRequest_NilConfigAndUnparsableReferer(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.Host = "127.0.0.1:8081"
	if foreignBrowserRequest(nil, r) {
		t.Fatal("a plain request is not foreign")
	}
	r.Header.Set("Referer", "http://[bad")
	if !foreignBrowserRequest(nil, r) {
		t.Fatal("an unparsable Referer must be refused")
	}
}

func TestPluginGET_ForeignBrowserRefusedBeforeStart(t *testing.T) {
	url, _ := settingsPlugin(t, true)
	api := pluginAPI(t, map[string]string{"gleann-plugin-sound": url})
	for _, path := range []string{"/settings", "/models"} {
		req, _ := http.NewRequest(http.MethodGet, api.URL+"/api/plugins/gleann-plugin-sound"+path, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s cross-site: want 403 got %d", path, resp.StatusCode)
		}
	}
	// The web UI's own fetch (same-origin) still works.
	req, _ := http.NewRequest(http.MethodGet, api.URL+"/api/plugins/gleann-plugin-sound/settings", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin GET: %v %v", resp, err)
	}
	resp.Body.Close()
}
