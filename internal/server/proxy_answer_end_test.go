package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/pkg/gleann"
)

// proxyTo returns a gleann server with the full middleware whose LLM is
// upstream.
func proxyTo(t *testing.T, mode string, upstream http.HandlerFunc) *httptest.Server {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_PROXY_MODE", mode)
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	cfg.LLMProvider, cfg.LLMModel, cfg.OpenAIBaseURL, cfg.OpenAIAPIKey = "openai", "m", up.URL, "k"
	s := &Server{config: cfg, searchers: map[string]*gleann.LeannSearcher{}}
	srv := httptest.NewServer(withMiddleware(s.buildMux()))
	t.Cleanup(srv.Close)
	return srv
}

func chatPost(t *testing.T, url, body, accept string) (*http.Response, string, error) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp, string(b), err
}

// An LLM server that dies in the middle of its answer must not look like one
// that finished it, whatever Accept header the client sends.
func TestPassthroughBrokenAnswerIsNotClean(t *testing.T) {
	for _, tc := range []struct{ name, contentType, body string }{
		{"stream", "text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n"},
		{"plain", "application/json", `{"choices":[{"message":{"content":"half`},
	} {
		srv := proxyTo(t, "passthrough", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", tc.contentType)
			io.WriteString(w, tc.body)
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		})
		for _, accept := range []string{"", "text/event-stream"} {
			_, got, err := chatPost(t, srv.URL, `{"model":"m","messages":[{"role":"user","content":"q"}]}`, accept)
			if err == nil {
				t.Errorf("%s, Accept %q: a broken answer ended cleanly: %q", tc.name, accept, got)
			}
		}
	}
	srv := proxyTo(t, "passthrough", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "whole") })
	if _, got, err := chatPost(t, srv.URL, `{"messages":[{"role":"user","content":"q"}]}`, ""); err != nil || got != "whole" {
		t.Errorf("whole answer: %q, %v", got, err)
	}
	if resp, _, err := chatPost(t, srv.URL, `{"messages":[null]}`, ""); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Errorf("null message: %v, %v", resp, err)
	}
}

func TestProxyRelaysFinishReason(t *testing.T) {
	srv := proxyTo(t, "", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"cut\"}}]}\n\n"+
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"cut"},"finish_reason":"length"}]}`)
	})
	for _, stream := range []bool{false, true} {
		resp, body, err := chatPost(t, srv.URL, fmt.Sprintf(`{"model":"gleann/","stream":%v,"messages":[{"role":"user","content":"q"}]}`, stream), "")
		if err != nil || resp.StatusCode != 200 || !strings.Contains(body, `"finish_reason":"length"`) || !strings.Contains(body, "cut") {
			t.Errorf("stream %v: %v %s", stream, err, body)
		}
	}
}

func TestProxyStreamErrors(t *testing.T) {
	const ask = `{"model":"gleann/","stream":true,"messages":[{"role":"user","content":"q"}]}`
	srv := proxyTo(t, "", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusBadRequest) })
	if resp, body, err := chatPost(t, srv.URL, ask, ""); err != nil || resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("refused at once: %v %s", err, body)
	}
	srv = proxyTo(t, "", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\ndata: {\"error\":{\"message\":\"crashed\"}}\n\n")
	})
	_, body, _ := chatPost(t, srv.URL, ask, "")
	if !strings.Contains(body, `data: {"error":`) || strings.Contains(body, "[DONE]") || strings.Contains(body, `"finish_reason":"`) {
		t.Errorf("failed halfway: %s", body)
	}
}

func TestProxyMessageContent(t *testing.T) {
	var sent string
	srv := proxyTo(t, "", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	})
	for _, tc := range []struct {
		messages, sent string
		code           int
	}{
		{`[{"role":"user","content":"one"}]`, "one", 200},
		{`[{"role":"user","content":[{"type":"text","text":"one"},{"type":"text","text":"two"}]}]`, `one\ntwo`, 200},
		{`[{"role":"assistant","content":null},{"role":"user","content":"q"}]`, "q", 200},
		{`[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:"}}]}]`, "", 400},
		{`[null]`, "", 400},
		{`[{"role":"user","content":5}]`, "", 400},
	} {
		sent = ""
		resp, body, err := chatPost(t, srv.URL, `{"model":"gleann/","messages":`+tc.messages+`}`, "")
		if err != nil || resp.StatusCode != tc.code || !strings.Contains(sent, tc.sent) || (tc.code != 200 && sent != "") {
			t.Errorf("%s: %v %s, sent %s", tc.messages, err, body, sent)
		}
	}
}

func TestForwardedAddressesDoNotEscapeTheRateLimit(t *testing.T) {
	flood := func(trusted, remote string) (refused int) {
		rl := &rateLimiter{buckets: map[string]*bucket{}, rate: 0.0001, burst: 2, ttl: time.Minute, cleaned: time.Now(),
			trusted: parseTrustedProxies(trusted)}
		h := rl.middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		for i := range 100 {
			r := httptest.NewRequest("GET", "/api/indexes", nil)
			r.RemoteAddr = remote
			r.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code == http.StatusTooManyRequests {
				refused++
			}
		}
		return refused
	}
	for _, tc := range []struct {
		trusted, remote string
		refused         int
	}{
		{"", "[fd00::5]:1", 100 - 2*unlistedPeerFactor}, // may be a proxy: ten clients' worth
		{"", "127.0.0.1:1", 0},                          // a proxy on this machine
		{"fd00::5", "[fd00::5]:1", 0},                   // a named proxy
		{"fd00::/64", "[fd00::5]:1", 0},
		{"fd00::9", "[fd00::5]:1", 98}, // another one is named
		{"not-an-address", "[fd00::5]:1", 98},
	} {
		if got := flood(tc.trusted, tc.remote); got != tc.refused {
			t.Errorf("trusted %q, from %s: %d of 100 refused, want %d", tc.trusted, tc.remote, got, tc.refused)
		}
	}

	// A proxy may add its own header line below the one the client sent.
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Add("X-Forwarded-For", "203.0.113.1")
	r.Header.Add("X-Forwarded-For", "203.0.113.2")
	if ip := clientIP(r, nil); ip != "203.0.113.2" {
		t.Errorf("clientIP = %s, want the address the proxy added", ip)
	}
}

func TestIndexNamedUpload(t *testing.T) {
	s, _, _ := patchTestServer(t)
	h := securityMiddleware(newSecurityConfig("127.0.0.1:0", nil, nil), withMiddleware(s.buildMux()))
	send := func(method, path, ct string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		r.Host = "127.0.0.1"
		r.Header.Set("Content-Type", ct)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	const js, form = "application/json", "multipart/form-data; boundary=x"
	for _, c := range []struct {
		method, path, ct string
		refused          bool
	}{
		{"PATCH", "/api/indexes/upload", js, false}, {"DELETE", "/api/indexes/upload", js, false},
		{"PATCH", "/api/indexes/upload", form, true}, {"POST", "/api/indexes/upload/search", js, false},
		{"POST", "/api/indexes/docs/upload", js, true}, {"POST", "/api/indexes/docs/upload", form, false},
		{"POST", "/api/indexes/upload/upload", form, false},
	} {
		if got := send(c.method, c.path, c.ct); (got == http.StatusUnsupportedMediaType) != c.refused {
			t.Errorf("%s %s %s: %d", c.method, c.path, c.ct, got)
		}
	}
}

func TestA2AAskModelChoiceNeedsAdmin(t *testing.T) {
	s, _, rec := newAskServer(t)
	for _, tc := range []struct {
		scope, key, value string
		ok                bool
	}{
		{"query", "llm_model", "m2", false}, {"", "llm_model", "m2", false}, {"query", "llm_provider", "anthropic", false},
		{"admin", "llm_model", "m2", true}, {"query", "llm_model", s.proxyLLMConfig().Model, true}, {"query", "x", "y", true},
	} {
		calls := rec.calls()
		_, err := s.a2aAskHandler(a2a.SkillContext{Query: "q", Scope: tc.scope, Metadata: map[string]any{"index": "idx", tc.key: tc.value}})
		if (err == nil) != tc.ok || (rec.calls() > calls) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestProxyPinCannotBeReplaced(t *testing.T) {
	_, mux, _ := restrictedFixture(t)
	t.Setenv("GLEANN_TAGS", "")
	for _, mode := range []string{"", "passthrough"} {
		t.Setenv("GLEANN_PROXY_MODE", mode)
		w := tenantReq(mux, "POST", "/v1/chat/completions?target=mine", `{"model":"gleann/secret","messages":[{"role":"user","content":"q"}]}`,
			map[string]string{"X-Gleann-Target": "secret"})
		if w.Code != http.StatusForbidden {
			t.Errorf("mode %q: %d %s", mode, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/api/indexes/secret?target=mine", "/api/indexes?target=mine", "/api/indexes/secret?index=mine"} {
		if w := tenantReq(mux, "GET", path, "", map[string]string{"X-Gleann-Target": "secret"}); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}
