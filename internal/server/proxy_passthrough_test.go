package server

import (
	"context"
	"encoding/json"
	"github.com/tevfik/gleann/internal/testenv"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeLLM records the requests it gets and answers with a fixed status and body.
type fakeLLM struct {
	mu     sync.Mutex
	paths  []string
	bodies [][]byte
	status int
	body   string
}

func (f *fakeLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	if testenv.AnswerPlan(w, r.URL.Path, b) {
		return // the plan of the question, one request before the answer
	}
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.Path)
	f.bodies = append(f.bodies, b)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(f.status)
	_, _ = io.WriteString(w, f.body)
}

func newPassthroughServer(t *testing.T, upstream *fakeLLM) *Server {
	t.Helper()
	ts := httptest.NewServer(upstream)
	t.Cleanup(ts.Close)
	s := newProxyTestServer(t)
	s.config.ProxyMode = "passthrough"
	s.config.LLMProvider = "openai"
	s.config.OpenAIBaseURL = ts.URL + "/v1" // a trailing /v1 is accepted
	s.config.LLMModel = "llm"
	return s
}

func TestPassthroughForwardsRequestAndStreamUnchanged(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think\"}}],\"ttft\":1.5}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"},\"finish_reason\":\"stop\"}],\"tps\":12.5}\n\n"
	up := &fakeLLM{status: http.StatusOK, body: stream}
	s := newPassthroughServer(t, up)
	reqBody := `{"model":"llm","stream":true,"chat_template_kwargs":{"enable_thinking":true},` +
		`"messages":[{"role":"system","content":"Be brief."},{"role":"user","content":"Hello"}]}`
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(reqBody)))

	if w.Code != http.StatusOK || w.Body.String() != stream {
		t.Fatalf("status %d, body %q", w.Code, w.Body.String())
	}
	if len(up.paths) != 1 || up.paths[0] != "/v1/chat/completions" {
		t.Fatalf("upstream paths %v", up.paths)
	}
	var got map[string]any
	if err := json.Unmarshal(up.bodies[0], &got); err != nil {
		t.Fatal(err)
	}
	kwargs, _ := got["chat_template_kwargs"].(map[string]any)
	if kwargs["enable_thinking"] != true || got["stream"] != true || got["model"] != "llm" {
		t.Fatalf("forwarded body %s", up.bodies[0])
	}
	if msgs := got["messages"].([]any); len(msgs) != 2 {
		t.Fatalf("messages changed without an index: %s", up.bodies[0])
	}
}

func TestPassthroughKeepsUpstreamStatusAndForwardsStop(t *testing.T) {
	busy := `{"error":{"message":"busy: another request is running","type":"busy"}}`
	up := &fakeLLM{status: http.StatusServiceUnavailable, body: busy}
	s := newPassthroughServer(t, up)
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"llm","messages":[{"role":"user","content":"Hi"}]}`)))
	if w.Code != http.StatusServiceUnavailable || w.Body.String() != busy {
		t.Fatalf("status %d, body %q", w.Code, w.Body.String())
	}

	up.status, up.body = http.StatusOK, ""
	w = httptest.NewRecorder()
	s.handleProxyStop(w, httptest.NewRequest(http.MethodPost, "/stop", nil))
	if w.Code != http.StatusOK || up.paths[len(up.paths)-1] != "/stop" {
		t.Fatalf("stop: status %d, upstream paths %v", w.Code, up.paths)
	}
}

func TestPassthroughStopNeedsPassthroughMode(t *testing.T) {
	s := newProxyTestServer(t)
	w := httptest.NewRecorder()
	s.handleProxyStop(w, httptest.NewRequest(http.MethodPost, "/stop", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
}

func TestPassthroughUnknownIndexFails(t *testing.T) {
	up := &fakeLLM{status: http.StatusOK}
	s := newPassthroughServer(t, up)
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gleann/missing","messages":[{"role":"user","content":"Hi"}]}`)))
	if w.Code != http.StatusNotFound || len(up.paths) != 0 {
		t.Fatalf("status %d, upstream calls %d", w.Code, len(up.paths))
	}
}

func TestInjectContextKeepsOneSystemMessage(t *testing.T) {
	msgs := []map[string]any{{"role": "system", "content": "Be brief."}, {"role": "user", "content": "Q"}}
	out := injectContext(msgs, "CTX")
	if len(out) != 2 || out[0]["content"] != "Be brief.\n\nCTX" || msgs[0]["content"] != "Be brief." {
		t.Fatalf("system string: %v (input %v)", out, msgs)
	}
	out = injectContext([]map[string]any{{"role": "user", "content": "Q"}}, "CTX")
	if len(out) != 2 || out[0]["role"] != "system" || out[0]["content"] != "CTX" {
		t.Fatalf("no system: %v", out)
	}
	parts := []any{map[string]any{"type": "text", "text": "Sys"}}
	out = injectContext([]map[string]any{{"role": "system", "content": parts}}, "CTX")
	if got := out[0]["content"].([]any); len(got) != 2 || len(parts) != 1 {
		t.Fatalf("system parts: %v", out)
	}
}

func TestLastUserText(t *testing.T) {
	msgs := []map[string]any{
		{"role": "user", "content": "first"},
		{"role": "assistant", "content": "answer"},
		{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:"}},
			map[string]any{"type": "text", "text": "what is"},
			map[string]any{"type": "text", "text": "this?"},
		}},
	}
	if got := lastUserText(msgs); got != "what is\nthis?" {
		t.Fatalf("got %q", got)
	}
	if got := lastUserText([]map[string]any{{"role": "system", "content": "x"}}); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestInjectContextUserKeepsHistory(t *testing.T) {
	msgs := []map[string]any{
		{"role": "system", "content": "Be brief."},
		{"role": "user", "content": "First?"},
		{"role": "assistant", "content": "A1"},
		{"role": "user", "content": "Second?"},
	}
	out := injectContextUser(msgs, "CTX")
	if len(out) != 4 || out[0]["content"] != "Be brief." || out[1]["content"] != "First?" || msgs[3]["content"] != "Second?" {
		t.Fatalf("history changed: %v", out)
	}
	if out[3]["content"] != "CTX\n\nQuestion:\nSecond?" {
		t.Fatalf("last user: %q", out[3]["content"])
	}
	parts := []any{map[string]any{"type": "image_url"}, map[string]any{"type": "text", "text": "What?"}}
	out = injectContextUser([]map[string]any{{"role": "user", "content": parts}}, "CTX")
	if got := out[0]["content"].([]any); len(got) != 3 || len(parts) != 2 {
		t.Fatalf("parts: %v", out)
	}
	if out = injectContextUser([]map[string]any{{"role": "system", "content": "S"}}, "CTX"); out[0]["content"] != "S\n\nCTX" {
		t.Fatalf("no user message: %v", out)
	}
}

// Extra upstream response headers reach the client only when proxy_response_headers lists them, whatever their
// case; the environment variable replaces the key; refused names are skipped with a warning.
func TestPassthroughRelaysListedResponseHeaders(t *testing.T) {
	up := &idUpstream{chatReply: func(w http.ResponseWriter) {
		w.Header().Set("X-Upstream-Budget", "123")
		w.Header().Set("X-Upstream-Other", "9")
		w.Header().Set("Set-Cookie", "session=1")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = io.WriteString(w, "{}")
	}}
	run := func(t *testing.T, env string, cfg []string) http.Header {
		t.Helper()
		t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", env)
		s := newIDServer(t, up)
		s.config.ProxyResponseHeaders = cfg
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, chatReq(context.Background(), ""))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d", w.Code)
		}
		return w.Header()
	}
	if h := run(t, "", nil); h.Get("X-Upstream-Budget") != "" || h.Get("X-Upstream-Other") != "" {
		t.Errorf("unlisted headers leaked: %v", h)
	}
	h := run(t, "", []string{"x-upstream-BUDGET"})
	if h.Get("X-Upstream-Budget") != "123" || h.Get("X-Upstream-Other") != "" {
		t.Errorf("listed header: %v", h)
	}
	// Refused names stay out even when listed.
	h = run(t, "", []string{"Set-Cookie", "Access-Control-Allow-Origin", "X-Upstream-Budget"})
	if h.Get("Set-Cookie") != "" || h.Get("Access-Control-Allow-Origin") != "" || h.Get("X-Upstream-Budget") != "123" {
		t.Errorf("refused headers: %v", h)
	}
	// The environment replaces the key.
	h = run(t, "X-Upstream-Other", []string{"X-Upstream-Budget"})
	if h.Get("X-Upstream-Other") != "9" || h.Get("X-Upstream-Budget") != "" {
		t.Errorf("env override: %v", h)
	}
}

func TestProxyHeaderWarningsNameRefusedEntries(t *testing.T) {
	t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", "")
	s := newProxyTestServer(t)
	s.config.ProxyResponseHeaders = []string{"X-Upstream-Budget", "Connection", "Set-Cookie"}
	got := strings.Join(s.proxyHeaderWarnings(), "\n")
	if !strings.Contains(got, `"Connection"`) || !strings.Contains(got, `"Set-Cookie"`) || strings.Contains(got, "Budget") {
		t.Fatalf("warnings:\n%s", got)
	}
	s.config.ProxyResponseHeaders = []string{"X-Upstream-Budget"}
	if w := s.proxyHeaderWarnings(); len(w) != 0 {
		t.Fatalf("warnings for a valid list: %v", w)
	}
}

// A header the upstream sends several times reaches the client with every value.
func TestPassthroughRelaysEveryValueOfAListedHeader(t *testing.T) {
	t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", "")
	up := &idUpstream{chatReply: func(w http.ResponseWriter) {
		w.Header().Add("X-Two", "a")
		w.Header().Add("X-Two", "b")
		_, _ = io.WriteString(w, "{}")
	}}
	s := newIDServer(t, up)
	s.config.ProxyResponseHeaders = []string{"X-Two"}
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, chatReq(context.Background(), ""))
	if got := w.Header().Values("X-Two"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("X-Two = %v", got)
	}
}
