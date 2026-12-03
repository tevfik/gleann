package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/auth"
)

// idUpstream is a fake upstream LLM server that records the headers and queries it gets. Chat requests wait for
// release when it is set; /stop answers from stopStatus (one status per call, the last one repeating).
type idUpstream struct {
	mu          sync.Mutex
	chatHeaders []http.Header
	stopQueries []string
	stopHeaders []http.Header
	stopBodies  [][]byte
	stopStatus  []int
	stopBody    string
	chatStarted chan struct{} // receives one value per chat request that arrived
	release     chan struct{} // chat requests wait for it to be closed when non-nil
	chatReply   func(w http.ResponseWriter)
}

func (u *idUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/stop" {
		u.mu.Lock()
		u.stopBodies = append(u.stopBodies, body)
		u.stopQueries = append(u.stopQueries, r.URL.RawQuery)
		u.stopHeaders = append(u.stopHeaders, r.Header.Clone())
		n := len(u.stopQueries) - 1
		status := http.StatusOK
		if len(u.stopStatus) > 0 {
			status = u.stopStatus[min(n, len(u.stopStatus)-1)]
		}
		body := u.stopBody
		u.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
		return
	}
	u.mu.Lock()
	u.chatHeaders = append(u.chatHeaders, r.Header.Clone())
	u.mu.Unlock()
	if u.chatStarted != nil {
		u.chatStarted <- struct{}{}
	}
	if u.release != nil {
		<-u.release
	}
	if u.chatReply != nil {
		u.chatReply(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"choices":[]}`)
}

func (u *idUpstream) stopCalls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.stopQueries)
}

func newIDServer(t *testing.T, u *idUpstream) *Server {
	t.Helper()
	ts := httptest.NewServer(u)
	t.Cleanup(ts.Close)
	s := newProxyTestServer(t)
	s.config.ProxyMode = "passthrough"
	s.config.LLMProvider = "openai"
	s.config.OpenAIBaseURL = ts.URL + "/v1"
	s.config.LLMModel = "llm"
	return s
}

const idChatBody = `{"model":"llm","messages":[{"role":"user","content":"Hi"}]}`

func chatReq(ctx context.Context, id string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(idChatBody)).WithContext(ctx)
	if id != "" {
		r.Header.Set("X-Request-Id", id)
	}
	return r
}

func stopReq(target, id string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, nil)
	if id != "" {
		r.Header.Set("X-Request-Id", id)
	}
	return r
}

// startChat runs a chat request in the background and returns a function that waits for its recorder.
func startChat(s *Server, r *http.Request) func() *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.handleChatCompletions(w, r)
	}()
	return func() *httptest.ResponseRecorder { <-done; return w }
}

func recv(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second): // a hang guard, not a timing assertion
		t.Fatal("timed out waiting for the request to arrive")
	}
}

func TestPassthroughForwardsIdsAndReturnsUpstreamRequestID(t *testing.T) {
	up := &idUpstream{chatReply: func(w http.ResponseWriter) {
		w.Header().Set("X-Request-Id", "up-7")
		_, _ = io.WriteString(w, "{}")
	}}
	s := newIDServer(t, up)
	r := chatReq(context.Background(), "client-1")
	r.Header.Set("X-Conversation-Id", "conv:42")
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	h := up.chatHeaders[0]
	if h.Get("X-Request-Id") != "client-1" || h.Get("X-Conversation-Id") != "conv:42" {
		t.Errorf("upstream headers %v", h)
	}
	if got := w.Header().Get("X-Request-Id"); got != "up-7" {
		t.Errorf("client got X-Request-Id %q, want the upstream's up-7", got)
	}
}

func TestPassthroughRejectsMalformedRequestID(t *testing.T) {
	up := &idUpstream{}
	s := newIDServer(t, up)
	for _, id := range []string{strings.Repeat("a", 129), "has space", "slash/inside", "semi;colon", "ünï"} {
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, chatReq(context.Background(), id))
		if w.Code != http.StatusBadRequest {
			t.Errorf("id %q: status %d, want 400", id, w.Code)
		}
	}
	// An empty value or a repeated header is malformed as well.
	r := chatReq(context.Background(), "")
	r.Header["X-Request-Id"] = []string{""}
	if w := httptest.NewRecorder(); func() int { s.handleChatCompletions(w, r); return w.Code }() != http.StatusBadRequest {
		t.Error("empty X-Request-Id must be 400")
	}
	r = chatReq(context.Background(), "")
	r.Header["X-Request-Id"] = []string{"a", "b"}
	if w := httptest.NewRecorder(); func() int { s.handleChatCompletions(w, r); return w.Code }() != http.StatusBadRequest {
		t.Error("two X-Request-Id values must be 400")
	}
	if len(up.chatHeaders) != 0 {
		t.Fatalf("a malformed id reached the upstream")
	}
	// The longest and the odd-looking valid ids pass.
	for _, id := range []string{strings.Repeat("a", 128), "A.b_c:d-9"} {
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, chatReq(context.Background(), id))
		if w.Code != http.StatusOK {
			t.Errorf("id %q: status %d, want 200", id, w.Code)
		}
	}
}

func TestPassthroughDuplicateRequestIDIs409AndFirstUnaffected(t *testing.T) {
	up := &idUpstream{chatStarted: make(chan struct{}, 4), release: make(chan struct{})}
	s := newIDServer(t, up)
	wait := startChat(s, chatReq(context.Background(), "dup-1"))
	recv(t, up.chatStarted)

	w2 := httptest.NewRecorder()
	s.handleChatCompletions(w2, chatReq(context.Background(), "dup-1"))
	if w2.Code != http.StatusConflict {
		t.Fatalf("second request: status %d, want 409", w2.Code)
	}
	// Another id is fine while dup-1 runs.
	other := startChat(s, chatReq(context.Background(), "other-1"))
	recv(t, up.chatStarted)

	close(up.release)
	if w := wait(); w.Code != http.StatusOK {
		t.Fatalf("first request: status %d, want 200", w.Code)
	}
	if w := other(); w.Code != http.StatusOK {
		t.Fatalf("other request: status %d", w.Code)
	}
	// The id is free again once the request ended.
	w3 := httptest.NewRecorder()
	up.release = nil
	s.handleChatCompletions(w3, chatReq(context.Background(), "dup-1"))
	if w3.Code != http.StatusOK {
		t.Fatalf("reuse after completion: status %d", w3.Code)
	}
}

func TestPassthroughStopCancelsSearchWithoutTouchingUpstream(t *testing.T) {
	up := &idUpstream{stopStatus: []int{http.StatusOK}, stopBody: "must not be asked"}
	s := newIDServer(t, up)
	s.stopRetryWait = func(context.Context) bool { t.Error("no retry for a request cancelled in the proxy"); return false }
	reached := make(chan struct{})
	s.beforePassthroughRetrieve = func(ctx context.Context) {
		close(reached)
		<-ctx.Done()
	}
	body := `{"model":"gleann/none","messages":[{"role":"user","content":"Hi"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("X-Request-Id", "s-1")
	wait := startChat(s, r)
	recv(t, reached)

	sw := httptest.NewRecorder()
	s.handleProxyStop(sw, stopReq("/stop?id=s-1", ""))
	if sw.Code != http.StatusOK || sw.Body.String() != "{\"stopped\":\"s-1\"}\n" {
		t.Fatalf("stop: status %d body %q", sw.Code, sw.Body)
	}
	w := wait()
	if w.Code != statusRequestStopped {
		t.Fatalf("stopped chat answered %d, want %d", w.Code, statusRequestStopped)
	}
	// The stopped chat gets one complete JSON error and no partial reply or context headers.
	var e map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e["error"] == nil {
		t.Fatalf("stopped chat body %q (%v)", w.Body, err)
	}
	if w.Header().Get("X-Gleann-Sources") != "" {
		t.Errorf("headers %v", w.Header())
	}
	if len(up.chatHeaders) != 0 || up.stopCalls() != 0 {
		t.Fatalf("upstream saw chat %d, stop %d", len(up.chatHeaders), up.stopCalls())
	}
	if s.inflight.get("s-1") != nil {
		t.Fatal("the id stayed registered")
	}
}

func TestPassthroughStopUpstreamAnswersAreCopiedOrMapped(t *testing.T) {
	up := &idUpstream{chatStarted: make(chan struct{}, 1), release: make(chan struct{}),
		stopStatus: []int{http.StatusConflict}, stopBody: `{"error":"busy"}`}
	s := newIDServer(t, up)
	wait := startChat(s, chatReq(context.Background(), "c-1"))
	recv(t, up.chatStarted)
	w := httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop?id=c-1", ""))
	if w.Code != http.StatusConflict || w.Body.String() != `{"error":"busy"}` || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d body %q type %q", w.Code, w.Body, w.Header().Get("Content-Type"))
	}
	close(up.release)
	wait()

	// Upstream unreachable: 502, tracked or not.
	s.config.OpenAIBaseURL = "http://127.0.0.1:1/v1"
	w = httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop?id=nobody", ""))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("unreachable upstream: %d", w.Code)
	}
}

func TestPassthroughStopAcceptsHeaderAndRejectsBadID(t *testing.T) {
	up := &idUpstream{stopStatus: []int{http.StatusOK}, stopBody: "ok"}
	s := newIDServer(t, up)
	w := httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop", "hdr-1"))
	if w.Code != http.StatusOK || up.stopQueries[0] != "id=hdr-1" {
		t.Fatalf("header form: status %d queries %v", w.Code, up.stopQueries)
	}
	if up.stopHeaders[0].Get("X-Request-Id") != "hdr-1" {
		t.Errorf("upstream stop headers %v", up.stopHeaders[0])
	}
	for _, target := range []string{"/stop?id=bad%20id", "/stop?id=" + strings.Repeat("x", 129)} {
		w := httptest.NewRecorder()
		s.handleProxyStop(w, stopReq(target, ""))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", target, w.Code)
		}
	}
	if up.stopCalls() != 1 {
		t.Fatalf("a bad id reached the upstream: %v", up.stopQueries)
	}
	// The id is escaped for the upstream query.
	w = httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop?id=a:b.c-d_e", ""))
	if up.stopQueries[1] != "id=a%3Ab.c-d_e" {
		t.Errorf("query %q", up.stopQueries[1])
	}
}

func TestPassthroughStopRetriesWhileUpstreamHasNotAdmittedIt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		statuses  []int
		wantCalls int
		wantWaits int32
		wantCode  int
	}{
		{"admitted after two tries", []int{404, 404, 200}, 3, 2, http.StatusOK},
		{"never admitted", []int{404}, 4, 3, http.StatusOK}, // 1 try + 3 retries, then the proxy's own answer
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := &idUpstream{chatStarted: make(chan struct{}, 1), release: make(chan struct{}),
				stopStatus: tc.statuses, stopBody: "answer"}
			s := newIDServer(t, up)
			s.stopRetryAttempts = 3
			var waits atomic.Int32
			s.stopRetryWait = func(context.Context) bool { waits.Add(1); return true }
			wait := startChat(s, chatReq(context.Background(), "r-1"))
			recv(t, up.chatStarted)

			sw := httptest.NewRecorder()
			s.handleProxyStop(sw, stopReq("/stop?id=r-1", ""))
			wantBody := "answer"
			if tc.wantCode == http.StatusOK && tc.statuses[0] == 404 && len(tc.statuses) == 1 {
				wantBody = "{\"stopped\":\"r-1\"}\n"
			}
			if sw.Code != tc.wantCode || sw.Body.String() != wantBody {
				t.Fatalf("stop: status %d body %q", sw.Code, sw.Body)
			}
			if got := up.stopCalls(); got != tc.wantCalls || waits.Load() != tc.wantWaits {
				t.Fatalf("stop calls %d (want %d), waits %d (want %d)", got, tc.wantCalls, waits.Load(), tc.wantWaits)
			}
			// Every reported stop also ends the proxy's request: the chat is cut with the stopped status before the
			// upstream ever answers it.
			if w := wait(); w.Code != statusRequestStopped {
				t.Fatalf("the stopped chat answered %d, want %d", w.Code, statusRequestStopped)
			}
			close(up.release)
		})
	}
}

func TestPassthroughStopUnknownIDIs404WithoutRetry(t *testing.T) {
	up := &idUpstream{stopStatus: []int{http.StatusNotFound}, stopBody: `{"error":"no such request"}`}
	s := newIDServer(t, up)
	s.stopRetryWait = func(context.Context) bool { t.Error("an id unknown to the proxy is not retried"); return false }
	w := httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop?id=nobody", ""))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "no such request") || up.stopCalls() != 1 {
		t.Fatalf("status %d body %q calls %d", w.Code, w.Body, up.stopCalls())
	}
}

func TestPassthroughStopWithoutIDIsForwardedUnchanged(t *testing.T) {
	up := &idUpstream{stopStatus: []int{http.StatusAccepted}, stopBody: "raw"}
	s := newIDServer(t, up)
	w := httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop", ""))
	if w.Code != http.StatusAccepted || up.stopQueries[0] != "" || w.Body.String() != "raw" {
		t.Fatalf("status %d queries %v", w.Code, up.stopQueries)
	}
	// Raw query and body are forwarded as they are.
	r := httptest.NewRequest(http.MethodPost, "/stop?slot=2&x=%41", strings.NewReader(`{"request_id":"abc"}`))
	w = httptest.NewRecorder()
	s.handleProxyStop(w, r)
	if up.stopQueries[1] != "slot=2&x=%41" || string(up.stopBodies[1]) != `{"request_id":"abc"}` {
		t.Fatalf("query %q body %q", up.stopQueries[1], up.stopBodies)
	}
}

// A client that goes away while its request runs upstream gets the upstream stopped (best effort), unless a stop
// was already sent for it.
func TestPassthroughClientGoneUpstreamSendsStop(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		up := &idUpstream{chatStarted: make(chan struct{}, 1), release: make(chan struct{})}
		s := newIDServer(t, up)
		var later []func()
		s.runStopLater = func(f func()) { later = append(later, f) }
		ctx, cancel := context.WithCancel(context.Background())
		wait := startChat(s, chatReq(ctx, "g-1"))
		recv(t, up.chatStarted)
		if explicit {
			sw := httptest.NewRecorder()
			s.handleProxyStop(sw, stopReq("/stop?id=g-1", ""))
		}
		before := up.stopCalls()
		cancel()
		close(up.release)
		wait()
		if explicit {
			if len(later) != 0 {
				t.Fatal("an explicitly stopped request must not be stopped again")
			}
			continue
		}
		if len(later) != 1 || up.stopCalls() != before {
			t.Fatalf("later %d, stop calls %d (before %d)", len(later), up.stopCalls(), before)
		}
		later[0]()
		if up.stopCalls() != before+1 || up.stopQueries[before] != "id=g-1" {
			t.Fatalf("stop queries %v", up.stopQueries)
		}
	}
}

func TestPassthroughStopOutsidePassthroughIs404(t *testing.T) {
	s := newProxyTestServer(t)
	w := httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop?id=x", ""))
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "proxy_mode passthrough") {
		t.Fatalf("status %d body %q", w.Code, w.Body)
	}
}

// A client that closes the connection while the proxy still searches is not a stop: nothing is sent to the upstream and the id is released.
func TestPassthroughClientDisconnectIsNotAStop(t *testing.T) {
	up := &idUpstream{}
	s := newIDServer(t, up)
	reached := make(chan struct{})
	var cause atomic.Value
	s.beforePassthroughRetrieve = func(ctx context.Context) {
		close(reached)
		<-ctx.Done()
		cause.Store(context.Cause(ctx))
	}
	ctx, cancel := context.WithCancel(context.Background())
	body := `{"model":"gleann/none","messages":[{"role":"user","content":"Hi"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("X-Request-Id", "gone-1")
	wait := startChat(s, r)
	recv(t, reached)
	cancel()
	w := wait()
	if got, _ := cause.Load().(error); got == errRequestStopped {
		t.Fatal("a closed connection was taken for a stop")
	}
	if w.Code == statusRequestStopped {
		t.Fatalf("a closed connection answered as a stop: %d", w.Code)
	}
	if up.stopCalls() != 0 || len(up.chatHeaders) != 0 || s.inflight.get("gone-1") != nil {
		t.Fatalf("stop calls %d, chat requests %d, id registered %v", up.stopCalls(), len(up.chatHeaders), s.inflight.get("gone-1") != nil)
	}
}

func TestPassthroughStopHonoursTargetAndTagChecks(t *testing.T) {
	up := &idUpstream{stopStatus: []int{http.StatusOK}}
	s := newIDServer(t, up)
	cancelled := false
	entry := &passthroughRequest{indexNames: []string{"alpha"}, cancel: func(error) { cancelled = true }}
	if !s.inflight.add("t-1", entry) {
		t.Fatal("add")
	}
	// A client pinned to another index may not stop a request on alpha.
	r := stopReq("/stop?id=t-1", "")
	r.Header.Set("X-Gleann-Target", "beta")
	w := httptest.NewRecorder()
	s.handleProxyStop(w, r)
	if w.Code != http.StatusForbidden || cancelled || up.stopCalls() != 0 {
		t.Fatalf("target check: status %d cancelled %v upstream calls %d", w.Code, cancelled, up.stopCalls())
	}
	// Under GLEANN_TAGS an index the tags do not cover is refused.
	t.Setenv("GLEANN_TAGS", "nothing-has-this")
	w = httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop?id=t-1", ""))
	if w.Code != http.StatusForbidden || cancelled || up.stopCalls() != 0 {
		t.Fatalf("tag check: status %d cancelled %v upstream calls %d", w.Code, cancelled, up.stopCalls())
	}
	// Unknown id, index named by header: the same tag check.
	r = stopReq("/stop?id=unknown", "")
	r.Header.Set("X-Gleann-Index", "alpha")
	w = httptest.NewRecorder()
	s.handleProxyStop(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("tag check for an unknown id: status %d", w.Code)
	}
}

func TestStopRouteNeedsTheQueryScope(t *testing.T) {
	if scope, public := requiredScope(http.MethodPost, "/stop"); public || scope != auth.ScopeQuery {
		t.Fatalf("POST /stop: scope %q public %v, want the query scope like /v1/chat/completions", scope, public)
	}
	if scope, _ := requiredScope(http.MethodGet, "/stop"); scope == auth.ScopeQuery {
		t.Error("only POST /stop is a query-scope route")
	}
}

// A streaming chunk with fields gleann does not know (here a status-only chunk with no choices) is relayed as the
// upstream wrote it.
func TestPassthroughKeepsChunksWithExtraFields(t *testing.T) {
	stream := "data: {\"choices\":[],\"x_upstream_status\":{\"queue\":2,\"phase\":\"waiting\"}}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}],\"x_upstream_note\":null}\n\n" +
		"data: [DONE]\n\n"
	up := &idUpstream{chatReply: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, stream)
	}}
	s := newIDServer(t, up)
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, chatReq(context.Background(), "x-1"))
	if w.Body.String() != stream {
		t.Fatalf("stream changed:\n%q", w.Body)
	}
}

// A settings save reaches pass-through requests without a restart: ApplyConfig swaps the list the next request uses.
func TestPassthroughResponseHeadersFollowApplyConfig(t *testing.T) {
	t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", "")
	up := &idUpstream{chatReply: func(w http.ResponseWriter) {
		w.Header().Set("X-Upstream-Budget", "123")
		_, _ = io.WriteString(w, "{}")
	}}
	s := newIDServer(t, up)
	get := func() string {
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, chatReq(context.Background(), ""))
		return w.Header().Get("X-Upstream-Budget")
	}
	if got := get(); got != "" {
		t.Fatalf("before the save: %q", got)
	}
	next := s.CurrentConfig()
	next.ProxyResponseHeaders = []string{"X-Upstream-Budget"}
	s.ApplyConfig(next)
	if got := get(); got != "123" {
		t.Fatalf("after the save: %q", got)
	}
}

// Whatever the upstream answers to a stop of a forwarded request, the proxy's own chat request for that id ends
// with the stopped status instead of running on.
func TestPassthroughStopEndsForwardedChatWhateverTheUpstreamAnswered(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusConflict, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			up := &idUpstream{chatStarted: make(chan struct{}, 1), release: make(chan struct{}),
				stopStatus: []int{status}, stopBody: `{"x":1}`}
			s := newIDServer(t, up)
			s.stopRetryWait = func(context.Context) bool { return true }
			wait := startChat(s, chatReq(context.Background(), "f-1"))
			recv(t, up.chatStarted)
			sw := httptest.NewRecorder()
			s.handleProxyStop(sw, stopReq("/stop?id=f-1", ""))
			w := wait() // returns while the upstream still holds its request: the proxy ended it
			close(up.release)
			if w.Code != statusRequestStopped {
				t.Fatalf("stop answered %d, the chat %d (want %d)", sw.Code, w.Code, statusRequestStopped)
			}
			var e map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e["error"] == nil {
				t.Fatalf("the chat's reply is not one clean JSON error: %q", w.Body)
			}
			if s.inflight.get("f-1") != nil {
				t.Fatal("the id stayed registered")
			}
		})
	}
}

// A stop sent after the client went away is retried while the upstream answers 404.
func TestPassthroughClientGoneStopIsRetried(t *testing.T) {
	up := &idUpstream{chatStarted: make(chan struct{}, 1), release: make(chan struct{}),
		stopStatus: []int{404, 404, 200}}
	s := newIDServer(t, up)
	var later []func()
	s.runStopLater = func(f func()) { later = append(later, f) }
	var waits atomic.Int32
	s.stopRetryWait = func(context.Context) bool { waits.Add(1); return true }
	ctx, cancel := context.WithCancel(context.Background())
	wait := startChat(s, chatReq(ctx, "d-1"))
	recv(t, up.chatStarted)
	cancel()
	close(up.release)
	wait()
	if len(later) != 1 {
		t.Fatalf("later %d", len(later))
	}
	later[0]()
	if up.stopCalls() != 3 || waits.Load() != 2 {
		t.Fatalf("stop calls %d (want 3), waits %d (want 2)", up.stopCalls(), waits.Load())
	}
}

// A stop whose upstream call fails is not recorded as sent: a later client disconnect still stops the generation.
func TestPassthroughFailedStopDoesNotSuppressDisconnectStop(t *testing.T) {
	up := &idUpstream{chatStarted: make(chan struct{}, 1), release: make(chan struct{})}
	s := newIDServer(t, up)
	entry := &passthroughRequest{cancel: func(error) {}, forwarded: true}
	s.inflight.add("e-1", entry)
	s.config.OpenAIBaseURL = "http://127.0.0.1:1/v1"
	w := httptest.NewRecorder()
	s.handleProxyStop(w, stopReq("/stop?id=e-1", ""))
	if w.Code != http.StatusBadGateway || !entry.goneUpstream() {
		t.Fatalf("status %d, goneUpstream %v", w.Code, entry.goneUpstream())
	}
}
