package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/pkg/gleann"
)

const upstreamKey = "sk-configured-key"

// recReq is one request a recUpstream got.
type recReq struct {
	Path, Query, Auth, Cookie, ReqID string
	Header                           http.Header
	Body                             []byte
}

// recUpstream is a fake LLM server that records every request and can hold chat requests until released.
type recUpstream struct {
	ts          *httptest.Server
	mu          sync.Mutex
	reqs        []recReq
	chatStarted chan struct{}
	release     chan struct{}
	reply       func(w http.ResponseWriter, r *http.Request) bool // true: it answered
	stopStatus  []int                                             // status of each /stop call in turn (the last repeats); empty: 200
}

func newRecUpstream(t *testing.T) *recUpstream {
	t.Helper()
	u := &recUpstream{}
	u.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.reqs = append(u.reqs, recReq{r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Cookie"),
			r.Header.Get("X-Request-Id"), r.Header.Clone(), body})
		u.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/stop") {
			u.mu.Lock()
			n := 0
			for _, q := range u.reqs {
				if strings.HasSuffix(q.Path, "/stop") {
					n++
				}
			}
			status := http.StatusOK
			if len(u.stopStatus) > 0 {
				status = u.stopStatus[min(n-1, len(u.stopStatus)-1)]
			}
			u.mu.Unlock()
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"ok":true}`)
			return
		}
		if u.chatStarted != nil {
			u.chatStarted <- struct{}{}
		}
		if u.release != nil {
			<-u.release
		}
		if u.reply != nil && u.reply(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(u.ts.Close)
	return u
}

func (u *recUpstream) url() string { return u.ts.URL }

func (u *recUpstream) all() []recReq {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]recReq(nil), u.reqs...)
}

// stops returns the stop requests only.
func (u *recUpstream) stops() []recReq {
	var out []recReq
	for _, r := range u.all() {
		if strings.HasSuffix(r.Path, "/stop") {
			out = append(out, r)
		}
	}
	return out
}

func (u *recUpstream) none(t *testing.T, what string) {
	t.Helper()
	if got := u.all(); len(got) != 0 {
		t.Fatalf("%s: the upstream got %d request(s), first %+v", what, len(got), got[0])
	}
}

// lockedBuf is a log sink that is safe for the goroutines that log.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func captureUpstreamLog(t *testing.T) *lockedBuf {
	t.Helper()
	buf := &lockedBuf{}
	old := log.Writer()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return buf
}

// noSecretsIn fails when the log or a response holds the API key, a bearer token or a user name and password.
func noSecretsIn(t *testing.T, what, text string) {
	t.Helper()
	for _, bad := range []string{upstreamKey, "Bearer ", "user:pw", "gl_client", "SECRET"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s contains %q:\n%s", what, bad, text)
		}
	}
}

// newUpstreamsServer is a pass-through server whose configured upstream is a (with an API key), and whose
// allowlist is allow (URLs of fake servers or literal strings).
func newUpstreamsServer(t *testing.T, a *recUpstream, allow ...string) *Server {
	t.Helper()
	t.Setenv("GLEANN_PROXY_UPSTREAMS", "")
	t.Setenv("GLEANN_PROXY_MODE", "")
	t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", "")
	s := newProxyTestServer(t)
	s.config.ProxyMode = "passthrough"
	s.config.LLMProvider = "openai"
	s.config.OpenAIBaseURL = a.url() + "/v1"
	s.config.OpenAIAPIKey = upstreamKey
	s.config.LLMModel = "llm"
	s.config.ProxyUpstreams = allow
	t.Cleanup(s.altTransport.closeIdle)
	return s
}

// chatTo sends a chat request with the given X-Gleann-Upstream value (none when upstream is "-") and id.
func chatTo(s *Server, ctx context.Context, upstream, id string) (*httptest.ResponseRecorder, *http.Request) {
	r := chatReq(ctx, id)
	r.Header.Set("Authorization", "Bearer gl_client_token")
	r.Header.Set("Cookie", "session=client")
	r.Header.Set("X-Conversation-Id", "conv-1")
	if upstream != "-" {
		r.Header.Set("X-Gleann-Upstream", upstream)
	}
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, r)
	return w, r
}

func stopTo(s *Server, target, id, upstream string) *httptest.ResponseRecorder {
	r := stopReq(target, id)
	if upstream != "" {
		r.Header.Set("X-Gleann-Upstream", upstream)
	}
	w := httptest.NewRecorder()
	s.handleProxyStop(w, r)
	return w
}

func checkNoClientCredentials(t *testing.T, u *recUpstream) {
	t.Helper()
	for _, r := range u.all() {
		if r.Cookie != "" || strings.Contains(r.Auth, "gl_client") {
			t.Errorf("client credentials forwarded: %+v", r)
		}
		for k := range r.Header {
			if strings.HasPrefix(http.CanonicalHeaderKey(k), "X-Gleann-") {
				t.Errorf("%s forwarded to the upstream", k)
			}
		}
	}
}

func TestPassthroughUpstreamNoHeaderUsesConfigured(t *testing.T) {
	logs := captureUpstreamLog(t)
	a, b := newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a, b.url())
	for _, h := range []string{"-", "", "   "} {
		w, _ := chatTo(s, context.Background(), h, "")
		if w.Code != 200 || w.Header().Get("X-Gleann-Upstream") != "" {
			t.Fatalf("header %q: %d, echo %q", h, w.Code, w.Header().Get("X-Gleann-Upstream"))
		}
	}
	reqs := a.all()
	if len(reqs) != 3 || reqs[0].Path != "/v1/chat/completions" || reqs[0].Auth != "Bearer "+upstreamKey {
		t.Fatalf("configured upstream got %+v", reqs)
	}
	b.none(t, "the alternate")
	checkNoClientCredentials(t, a)
	if reqs[0].Header.Get("X-Conversation-Id") != "conv-1" {
		t.Errorf("X-Conversation-Id not forwarded: %v", reqs[0].Header)
	}
	noSecretsIn(t, "log", logs.String())
}

func TestPassthroughUpstreamHeaderNamingConfiguredIsAlwaysAllowed(t *testing.T) {
	a := newRecUpstream(t)
	u, _ := url.Parse(a.url())
	canon := "http://" + u.Host
	for _, allow := range [][]string{nil, {"http://10.0.0.9:1"}} {
		s := newUpstreamsServer(t, a, allow...)
		for _, h := range []string{a.url(), a.url() + "/", a.url() + "/v1", strings.ToUpper(a.url()[:4]) + a.url()[4:], "  " + a.url() + " "} {
			w, _ := chatTo(s, context.Background(), h, "")
			if w.Code != 200 || w.Header().Get("X-Gleann-Upstream") != canon {
				t.Fatalf("header %q, allowlist %v: %d echo %q (want %q)", h, allow, w.Code, w.Header().Get("X-Gleann-Upstream"), canon)
			}
		}
	}
	for _, r := range a.all() {
		if r.Auth != "Bearer "+upstreamKey || r.Path != "/v1/chat/completions" {
			t.Fatalf("configured upstream got %+v", r)
		}
	}
	if len(a.all()) != 10 {
		t.Fatalf("requests: %d", len(a.all()))
	}
}

func TestPassthroughUpstreamAlternateGetsNoKey(t *testing.T) {
	logs := captureUpstreamLog(t)
	a, b := newRecUpstream(t), newRecUpstream(t)
	b.reply = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("X-Gleann-Upstream", "evil") // an upstream cannot overwrite gleann's echo
		w.Header().Set("X-Request-Id", "from-b")
		_, _ = io.WriteString(w, `{"from":"b"}`)
		return true
	}
	s := newUpstreamsServer(t, a, b.url()+"/") // stored as the operator wrote it; matched in canonical form
	w, _ := chatTo(s, context.Background(), b.url(), "alt-2")
	u, _ := url.Parse(b.url())
	if w.Code != 200 || w.Header().Get("X-Gleann-Upstream") != "http://"+u.Host || w.Header().Get("X-Request-Id") != "from-b" ||
		w.Body.String() != `{"from":"b"}` {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	reqs := b.all()
	if len(reqs) != 1 || reqs[0].Path != "/v1/chat/completions" || reqs[0].Auth != "" || reqs[0].ReqID != "alt-2" {
		t.Fatalf("alternate got %+v", reqs)
	}
	if _, has := reqs[0].Header["Authorization"]; has {
		t.Fatalf("an Authorization header was sent: %v", reqs[0].Header)
	}
	checkNoClientCredentials(t, b)
	a.none(t, "the configured upstream")
	noSecretsIn(t, "log", logs.String())
}

func TestPassthroughUpstreamRewritesGleannModelOnAlternate(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a, b.url())
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gleann/","extra":{"k":1},"messages":[{"role":"user","content":"Hi"}]}`))
	r.Header.Set("X-Gleann-Upstream", b.url())
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, r)
	reqs := b.all()
	if w.Code != 200 || len(reqs) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var sent map[string]any
	_ = json.Unmarshal(reqs[0].Body, &sent)
	if sent["model"] != "llm" || sent["extra"] == nil {
		t.Fatalf("body: %s", reqs[0].Body)
	}
}

func TestPassthroughUpstreamEmptyAllowlistRefusesOthers(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a)
	called := false
	s.beforePassthroughRetrieve = func(context.Context) { called = true }
	w, _ := chatTo(s, context.Background(), b.url(), "refused-1")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "not an allowed upstream") ||
		strings.Contains(w.Body.String(), a.url()) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	a.none(t, "configured")
	b.none(t, "alternate")
	if called {
		t.Fatal("retrieval ran for a refused request")
	}
	if s.inflight.get("refused-1") != nil {
		t.Fatal("a refused request was registered")
	}
	// The same request without a body: the header error comes first.
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("not json"))
	r.Header.Set("X-Gleann-Upstream", b.url())
	w = httptest.NewRecorder()
	s.handleChatCompletions(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("a bad body hid the header error: %d %s", w.Code, w.Body)
	}
}

// resolveUpstream on its own: what every spelling of the header resolves to, and that the target is always the
// allowlist's string.
func TestPassthroughUpstreamResolveTable(t *testing.T) {
	a := newRecUpstream(t)
	s := newUpstreamsServer(t, a, "http://10.0.0.2:8080", "https://Host-2.example", "http://[fe80::1]:9998", "http://example.com", "http://u3:80/v1/")
	type want struct {
		status int // 0 = resolved
		base   string
	}
	cases := map[string]want{
		"http://10.0.0.2:8080":                     {0, "http://10.0.0.2:8080"},
		"HTTP://10.0.0.2:8080/":                    {0, "http://10.0.0.2:8080"},
		"http://10.0.0.2:8080/v1":                  {0, "http://10.0.0.2:8080"},
		"https://host-2.example:443/":              {0, "https://host-2.example"},
		"https://HOST-2.example":                   {0, "https://host-2.example"},
		"http://[FE80:0:0::1]:9998":                {0, "http://[fe80::1]:9998"},
		"http://example.com.":                      {0, "http://example.com"},
		"http://u3:80":                             {0, "http://u3"},
		"http://u3":                                {0, "http://u3"},
		"http://10.0.0.20:8080":                    {403, ""}, // a prefix of the host is not a match
		"http://10.0.0.2.evil.example:8080":        {403, ""},
		"http://10.0.0.2:80801":                    {400, ""},
		"http://10.0.0.2:8081":                     {403, ""},
		"https://10.0.0.2:8080":                    {403, ""},
		"http://host-2.example":                    {403, ""}, // another scheme
		"http://[::ffff:10.0.0.2]:8080":            {403, ""},
		"http://[fe80::1]:9999":                    {403, ""},
		"http://10.0.0.2@evil:8080":                {400, ""},
		"http://10.0.0.2:8080@evil":                {400, ""},
		"http://user:pw@10.0.0.2:8080":             {400, ""},
		"http://10.0.0.2:8080?@evil":               {400, ""},
		"http://10.0.0.2:8080#@evil":               {400, ""},
		"http://10.0.0.2:8080\\@evil":              {400, ""},
		"http://10.0.0.2:8080/api":                 {400, ""},
		"http://10.0.0.2:8080/v1/chat/completions": {400, ""},
		"http://10.0.0.2:8080//":                   {400, ""},
		"http://bücher.example":                    {400, ""},
		"http://[fe80::1%25eth0]:9998":             {400, ""},
		"http://example.com..":                     {400, ""},
		"http://010.0.0.2:8080":                    {400, ""},
		"http://10.0.2:8080":                       {400, ""},
		"10.0.0.2:8080":                            {400, ""},
		"ftp://10.0.0.2":                           {400, ""},
		"http://10.0.0.2:8080, http://10.0.0.3":    {400, ""},
		"http://10.0.0.2:8080,http://10.0.0.3":     {400, ""},
		"http://evil.example":                      {403, ""},
	}
	for header, w := range cases {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Gleann-Upstream", header)
		up, err := s.resolveUpstream(r)
		if w.status == 0 {
			if err != nil || up.base != w.base || !up.alt || up.key != "" || up.echo != w.base {
				t.Errorf("%q: %+v, %v; want %s", header, up, err, w.base)
			}
			continue
		}
		var ue *upstreamError
		if err == nil || !errorsAs(err, &ue) || ue.status != w.status {
			t.Errorf("%q: %+v, %v; want status %d", header, up, err, w.status)
			continue
		}
		if strings.Contains(ue.msg, "pw") || strings.Contains(ue.msg, "evil") && w.status == 400 {
			t.Errorf("%q: the error repeats the value: %s", header, ue.msg)
		}
	}
	// Two header lines.
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.Header.Add("X-Gleann-Upstream", "http://10.0.0.2:8080")
	r.Header.Add("X-Gleann-Upstream", "http://10.0.0.2:8080")
	if _, err := s.resolveUpstream(r); err == nil {
		t.Error("two header lines accepted")
	}
	a.none(t, "resolution sends nothing")
}

func errorsAs(err error, target **upstreamError) bool {
	ue, ok := err.(*upstreamError)
	if ok {
		*target = ue
	}
	return ok
}

// Every refused header, end to end: neither server gets anything.
func TestPassthroughUpstreamBypassAttemptsSendNothing(t *testing.T) {
	logs := captureUpstreamLog(t)
	a, b := newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a, b.url(), "http://10.0.0.2:8080")
	for _, h := range []string{
		"http://10.0.0.20:8080", "http://10.0.0.2.evil.example:8080", "http://10.0.0.2@127.0.0.1:" + portOf(b.url()),
		"http://127.0.0.1:" + portOf(b.url()) + "?@evil", "http://127.0.0.1:" + portOf(b.url()) + "#@evil",
		"https://127.0.0.1:" + portOf(b.url()), "http://[::ffff:127.0.0.1]:" + portOf(b.url()), "http://bücher.example",
		"http://127.0.0.1:" + portOf(b.url()) + "/api", "http://127.0.0.1:" + portOf(b.url()) + ", http://10.0.0.3",
		"http://127.1:" + portOf(b.url()), "http://2130706433:" + portOf(b.url()), "http://user:pw@127.0.0.1:" + portOf(b.url()),
	} {
		w, _ := chatTo(s, context.Background(), h, "")
		if w.Code != 400 && w.Code != 403 {
			t.Errorf("%q: %d %s", h, w.Code, w.Body)
		}
		if w := stopTo(s, "/stop?id=never-seen", "", h); w.Code != 400 && w.Code != 403 {
			t.Errorf("stop %q: %d %s", h, w.Code, w.Body)
		}
	}
	// Two header lines.
	r := chatReq(context.Background(), "")
	r.Header.Add("X-Gleann-Upstream", b.url())
	r.Header.Add("X-Gleann-Upstream", b.url())
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, r)
	if w.Code != 400 {
		t.Errorf("two header lines: %d", w.Code)
	}
	a.none(t, "configured")
	b.none(t, "alternate")
	noSecretsIn(t, "log", logs.String())
	if strings.Contains(logs.String(), "evil") {
		t.Errorf("a raw header value was logged:\n%s", logs.String())
	}
}

func portHost(raw string) string {
	u, _ := url.Parse(raw)
	return u.Host
}

func portOf(raw string) string {
	u, _ := url.Parse(raw)
	return u.Port()
}

func TestPassthroughUpstreamDoesNotFollowRedirects(t *testing.T) {
	logs := captureUpstreamLog(t)
	a, b, c := newRecUpstream(t), newRecUpstream(t), newRecUpstream(t)
	b.reply = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Location", c.url()+"/v1/chat/completions")
		w.Header().Set("Content-Location", c.url())
		w.WriteHeader(http.StatusFound)
		return true
	}
	s := newUpstreamsServer(t, a, b.url())
	s.config.ProxyResponseHeaders = []string{"Location", "Content-Location", "Refresh"} // refused when used
	w, _ := chatTo(s, context.Background(), b.url(), "")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "" || w.Header().Get("Content-Location") != "" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	c.none(t, "the redirect target")
	a.none(t, "configured")
	if len(b.all()) != 1 {
		t.Fatalf("alternate requests: %d", len(b.all()))
	}
	for _, h := range []string{"Location", "Content-Location", "Refresh", "location"} {
		if err := gleann.CheckProxyResponseHeader(h); err == nil {
			t.Errorf("%s may be listed in proxy_response_headers", h)
		}
	}
	noSecretsIn(t, "log", logs.String())
}

func TestPassthroughUpstreamDialGuardForNames(t *testing.T) {
	logs := captureUpstreamLog(t)
	a, b := newRecUpstream(t), newRecUpstream(t)
	port := portOf(b.url())
	s := newUpstreamsServer(t, a, "http://upstream-a.test:"+port, "http://upstream-b.test:"+port)
	resolved := map[string][]net.IPAddr{
		"upstream-a.test": {{IP: net.ParseIP("169.254.169.254")}},
		"upstream-b.test": {{IP: net.ParseIP("127.0.0.1")}},
	}
	s.altTransport.lookup = func(_ context.Context, host string) ([]net.IPAddr, error) { return resolved[host], nil }

	w, _ := chatTo(s, context.Background(), "http://upstream-a.test:"+port, "")
	if w.Code != http.StatusBadGateway || w.Body.String() != `{"error":"LLM server unreachable"}`+"\n" {
		t.Fatalf("link-local name: %d %q", w.Code, w.Body)
	}
	for _, leak := range []string{"169.254", port, "refusing", "dial"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("the 502 body leaks %q: %s", leak, w.Body)
		}
	}
	if !strings.Contains(logs.String(), "refusing to connect") {
		t.Errorf("the cause is not logged: %s", logs.String())
	}
	b.none(t, "nothing was dialled")

	w, _ = chatTo(s, context.Background(), "http://upstream-b.test:"+port, "")
	if w.Code != 200 || len(b.all()) != 1 {
		t.Fatalf("a name that resolves to loopback must work: %d %s", w.Code, w.Body)
	}
	if b.all()[0].Auth != "" {
		t.Fatal("key sent")
	}
	noSecretsIn(t, "log", logs.String())
}

func TestAlternateDialContextAddresses(t *testing.T) {
	for ip, refused := range map[string]bool{
		"127.0.0.1": false, "10.0.0.5": false, "192.168.1.9": false, "172.16.0.1": false, "::1": false, "8.8.8.8": false,
		"169.254.169.254": true, "169.254.0.1": true, "fe80::1": true, "0.0.0.0": true, "0.1.2.3": true, "::": true,
		"224.0.0.1": true, "ff02::1": true, "ff05::2": true, "::ffff:169.254.169.254": true,
		"64:ff9b::a9fe:a9fe": true, "64:ff9b::169.254.169.254": true, "::a9fe:a9fe": true, "::169.254.0.1": true,
		"::ffff:0:a9fe:a9fe": true, "2002:a9fe:a9fe::1": true, "64:ff9b:1::1": true, "::ffff:0.1.2.3": true, "64:ff9b::0.1.2.3": true,
		"64:ff9b::a00:5": false, "64:ff9b::7f00:1": false, "::a00:5": false, "2002:a00:5::1": false, "::ffff:10.0.0.5": false, "::ffff:127.0.0.1": false,
		"fd00:ec2::254": false, "2001:db8::1": false,
	} {
		if got := refuseAlternateAddress(net.ParseIP(ip)); got != refused {
			t.Errorf("refuseAlternateAddress(%s) = %v, want %v", ip, got, refused)
		}
	}
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}, {IP: net.ParseIP("169.254.169.254")}}, nil
	}
	dial := alternateDialContext(lookup)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// One bad address among the answers refuses the name.
	if _, err := dial(ctx, "tcp", "mixed.test:80"); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("a mixed answer: %v", err)
	}
	// An IP literal is dialled as it is, even a link-local one (the cancelled context stops the connect).
	if _, err := dial(ctx, "tcp", "169.254.169.254:80"); err == nil || strings.Contains(err.Error(), "refusing") {
		t.Fatalf("a literal must not be vetted: %v", err)
	}
	if _, err := dial(ctx, "tcp", "[fe80::1]:80"); err == nil || strings.Contains(err.Error(), "refusing") {
		t.Fatalf("an IPv6 literal must not be vetted: %v", err)
	}
	tr := (&upstreamTransport{}).get()
	if tr.Proxy != nil || tr.ResponseHeaderTimeout != 0 {
		t.Fatal("the alternate transport must not use an environment proxy or a response timeout")
	}
}

// With an environment proxy set, an alternate is still dialled directly.
func TestPassthroughUpstreamIgnoresEnvironmentProxy(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	proxyHits := newRecUpstream(t)
	t.Setenv("HTTP_PROXY", proxyHits.url())
	t.Setenv("http_proxy", proxyHits.url())
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	port := portOf(b.url())
	s := newUpstreamsServer(t, a, "http://upstream-b.test:"+port)
	s.altTransport.lookup = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}
	if w, _ := chatTo(s, context.Background(), "http://upstream-b.test:"+port, ""); w.Code != 200 || len(b.all()) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	proxyHits.none(t, "the environment proxy")
}

func TestPassthroughUpstreamConfiguredWithPath(t *testing.T) {
	a := newRecUpstream(t)
	for _, allowBare := range []bool{false, true} {
		var allow []string
		if allowBare {
			allow = []string{a.url()}
		}
		s := newUpstreamsServer(t, a, allow...)
		s.config.OpenAIBaseURL = a.url() + "/llm/v1"
		w, _ := chatTo(s, context.Background(), a.url(), "")
		if !allowBare {
			if w.Code != http.StatusForbidden {
				t.Fatalf("the bare origin of a path-carrying upstream, not allowlisted: %d", w.Code)
			}
			continue
		}
		if w.Code != 200 {
			t.Fatalf("allowlisted bare origin: %d %s", w.Code, w.Body)
		}
	}
	reqs := a.all()
	if len(reqs) != 1 || reqs[0].Path != "/v1/chat/completions" || reqs[0].Auth != "" {
		t.Fatalf("got %+v", reqs)
	}
	// Without a header the configured path and key apply.
	s := newUpstreamsServer(t, a)
	s.config.OpenAIBaseURL = a.url() + "/llm/v1"
	if w, _ := chatTo(s, context.Background(), "-", ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if got := a.all()[1]; got.Path != "/llm/v1/chat/completions" || got.Auth != "Bearer "+upstreamKey {
		t.Fatalf("got %+v", got)
	}
}

func TestPassthroughUpstreamWithoutConfiguredEndpoint(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "")
	b := newRecUpstream(t)
	s := newUpstreamsServer(t, newRecUpstream(t), b.url())
	s.config.OpenAIBaseURL = ""
	if w, _ := chatTo(s, context.Background(), "-", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no header: %d", w.Code)
	}
	if w, _ := chatTo(s, context.Background(), b.url(), ""); w.Code != 200 || len(b.all()) != 1 {
		t.Fatalf("an allowlisted server needs no configured one: %d %s", w.Code, w.Body)
	}
	if w := stopTo(s, "/stop?id=x", "", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("stop: %d", w.Code)
	}
}

func TestPassthroughUpstreamStopFollowsTheRequest(t *testing.T) {
	logs := captureUpstreamLog(t)
	a := newRecUpstream(t)
	b := newRecUpstream(t)
	b.chatStarted, b.release = make(chan struct{}, 1), make(chan struct{})
	s := newUpstreamsServer(t, a, b.url())
	wait := startChat(s, func() *http.Request {
		r := chatReq(context.Background(), "t-1")
		r.Header.Set("X-Gleann-Upstream", b.url())
		return r
	}())
	recv(t, b.chatStarted)
	// A malformed header on a tracked stop is not read: the request's own server is stopped.
	w := stopTo(s, "/stop?id=t-1", "", "http://bad@host")
	if w.Code != 200 || w.Header().Get("X-Gleann-Upstream") != "http://"+portHost(b.url()) {
		t.Fatalf("stop: %d %v %s", w.Code, w.Header(), w.Body)
	}
	close(b.release)
	if got := wait(); got.Code != statusRequestStopped && got.Code != 200 {
		t.Fatalf("chat: %d", got.Code)
	}
	if st := b.stops(); len(st) != 1 || st[0].Query != "id=t-1" || st[0].Auth != "" {
		t.Fatalf("alternate stops: %+v", st)
	}
	a.none(t, "configured")

	// A conflicting header on a tracked stop is not read either.
	b2 := newRecUpstream(t)
	b2.chatStarted, b2.release = make(chan struct{}, 1), make(chan struct{})
	s = newUpstreamsServer(t, a, b2.url())
	wait = startChat(s, func() *http.Request {
		r := chatReq(context.Background(), "t-2")
		r.Header.Set("X-Gleann-Upstream", b2.url())
		return r
	}())
	recv(t, b2.chatStarted)
	if w := stopTo(s, "/stop?id=t-2", "", a.url()); w.Code != 200 || w.Header().Get("X-Gleann-Upstream") == "" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	close(b2.release)
	wait()
	if len(b2.stops()) != 1 || len(a.stops()) != 0 {
		t.Fatalf("stops: alternate %d, configured %d", len(b2.stops()), len(a.stops()))
	}
	noSecretsIn(t, "log", logs.String())
}

func TestPassthroughUpstreamStopOfUnknownIDUsesItsOwnHeader(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a, b.url())
	if w := stopTo(s, "/stop?id=u-1", "", b.url()); w.Code != 200 || w.Header().Get("X-Gleann-Upstream") == "" {
		t.Fatalf("%d", w.Code)
	}
	if st := b.stops(); len(st) != 1 || st[0].Auth != "" || st[0].Query != "id=u-1" {
		t.Fatalf("alternate: %+v", st)
	}
	a.none(t, "configured")
	if w := stopTo(s, "/stop?id=u-2", "", "http://10.9.9.9:1"); w.Code != http.StatusForbidden {
		t.Fatalf("not allowed: %d", w.Code)
	}
	if w := stopTo(s, "/stop?id=u-3", "", ""); w.Code != 200 || w.Header().Get("X-Gleann-Upstream") != "" {
		t.Fatalf("configured: %d %v", w.Code, w.Header())
	}
	if st := a.stops(); len(st) != 1 || st[0].Auth != "Bearer "+upstreamKey || st[0].Query != "id=u-3" {
		t.Fatalf("configured stops: %+v", st)
	}
	if len(b.stops()) != 1 {
		t.Fatal("the refused stop reached the alternate")
	}
}

func TestPassthroughUpstreamStopWithoutIDIsForwardedRaw(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a, b.url())
	r := httptest.NewRequest(http.MethodPost, "/stop?mode=all&x=1", strings.NewReader(`{"all":true}`))
	r.Header.Set("X-Gleann-Upstream", b.url())
	w := httptest.NewRecorder()
	s.handleProxyStop(w, r)
	reqs := b.all()
	if w.Code != 200 || len(reqs) != 1 || reqs[0].Path != "/stop" || reqs[0].Query != "mode=all&x=1" ||
		string(reqs[0].Body) != `{"all":true}` || reqs[0].Auth != "" {
		t.Fatalf("%d %+v", w.Code, reqs)
	}
	a.none(t, "configured")
}

func TestPassthroughUpstreamDuplicateIDAcrossUpstreams(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	a.chatStarted, a.release = make(chan struct{}, 1), make(chan struct{})
	s := newUpstreamsServer(t, a, b.url())
	wait := startChat(s, chatReq(context.Background(), "dup-1"))
	recv(t, a.chatStarted)
	w, _ := chatTo(s, context.Background(), b.url(), "dup-1")
	if w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
	b.none(t, "the alternate")
	close(a.release)
	wait()
	if w, _ := chatTo(s, context.Background(), b.url(), "dup-1"); w.Code != 200 || len(b.all()) != 1 {
		t.Fatalf("after the first finished: %d", w.Code)
	}
}

func TestPassthroughUpstreamClientGoneStopsTheRightServer(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	b.chatStarted, b.release = make(chan struct{}, 1), make(chan struct{})
	s := newUpstreamsServer(t, a, b.url())
	var later []func()
	s.runStopLater = func(f func()) { later = append(later, f) }
	ctx, cancel := context.WithCancel(context.Background())
	r := chatReq(ctx, "gone-1")
	r.Header.Set("X-Gleann-Upstream", b.url())
	wait := startChat(s, r)
	recv(t, b.chatStarted)
	cancel()
	close(b.release)
	wait()
	if len(later) != 1 {
		t.Fatalf("stops scheduled: %d", len(later))
	}
	later[0]()
	if st := b.stops(); len(st) != 1 || st[0].Query != "id=gone-1" || st[0].Auth != "" {
		t.Fatalf("alternate stops: %+v", st)
	}
	a.none(t, "configured")
}

// An admitted request keeps its server for its stop, whatever is edited meanwhile.
func TestPassthroughUpstreamStopIgnoresLaterConfigChanges(t *testing.T) {
	a, b, c := newRecUpstream(t), newRecUpstream(t), newRecUpstream(t)
	// An alternate removed from the allowlist while its request runs.
	b.chatStarted, b.release = make(chan struct{}, 1), make(chan struct{})
	s := newUpstreamsServer(t, a, b.url())
	r := chatReq(context.Background(), "live-1")
	r.Header.Set("X-Gleann-Upstream", b.url())
	wait := startChat(s, r)
	recv(t, b.chatStarted)
	next := s.CurrentConfig()
	next.ProxyUpstreams = nil
	s.ApplyConfig(next)
	if w := stopTo(s, "/stop?id=live-1", "", ""); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	close(b.release)
	wait()
	if st := b.stops(); len(st) != 1 || st[0].Auth != "" {
		t.Fatalf("alternate stops: %+v", st)
	}

	// The configured server changed while a request to it runs: the stop goes to the old one, with the old key.
	a.chatStarted, a.release = make(chan struct{}, 1), make(chan struct{})
	s = newUpstreamsServer(t, a)
	wait = startChat(s, chatReq(context.Background(), "live-2"))
	recv(t, a.chatStarted)
	next = s.CurrentConfig()
	next.OpenAIBaseURL = c.url() + "/v1"
	next.OpenAIAPIKey = "sk-new-key"
	s.ApplyConfig(next)
	if w := stopTo(s, "/stop?id=live-2", "", ""); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	close(a.release)
	wait()
	if st := a.stops(); len(st) != 1 || st[0].Auth != "Bearer "+upstreamKey {
		t.Fatalf("old server stops: %+v", st)
	}
	c.none(t, "the new configured server")
}

func TestPassthroughUpstreamHeaderInDefaultModeIs400(t *testing.T) {
	t.Setenv("GLEANN_PROXY_MODE", "")
	a := newRecUpstream(t)
	s := newUpstreamsServer(t, a)
	s.config.ProxyMode = ""
	w, _ := chatTo(s, context.Background(), a.url(), "")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "passthrough only") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	a.none(t, "configured")
	// A blank header is no header.
	for _, h := range []string{"", "  "} {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
		r.Header.Set("X-Gleann-Upstream", h)
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, r)
		if strings.Contains(w.Body.String(), "passthrough only") {
			t.Fatalf("blank header %q refused: %s", h, w.Body)
		}
	}
	// The model list is local and ignores the header.
	r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	r.Header.Set("X-Gleann-Upstream", "http://10.9.9.9:1")
	w = httptest.NewRecorder()
	s.handleListModels(w, r)
	if w.Code != 200 {
		t.Fatalf("/v1/models: %d", w.Code)
	}
	a.none(t, "configured")
}

func TestHealthListsFeatures(t *testing.T) {
	s := newProxyTestServer(t)
	w := httptest.NewRecorder()
	s.handleHealth(w, httptest.NewRequest(http.MethodGet, "/health", nil))
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	feats, _ := got["features"].([]any)
	if len(feats) != 1 || feats[0] != "upstream_header" || got["status"] != "ok" || got["engine"] != "gleann-go" || got["version"] != "proxy-test" {
		t.Fatalf("%s", w.Body)
	}
}

func TestUpstreamHeaderNeedsOnlyTheQueryScope(t *testing.T) {
	for _, route := range [][2]string{{http.MethodPost, "/v1/chat/completions"}, {http.MethodPost, "/stop"}} {
		if scope, public := requiredScope(route[0], route[1]); public || scope != auth.ScopeQuery {
			t.Errorf("%v: scope %q public %v", route, scope, public)
		}
	}
	for _, route := range [][2]string{{http.MethodGet, "/api/settings"}, {http.MethodPut, "/api/settings"}, {http.MethodPost, "/api/config"}} {
		if scope, _ := requiredScope(route[0], route[1]); scope != auth.ScopeAdmin {
			t.Errorf("%v: scope %q, want admin", route, scope)
		}
	}
	// With a real token store a query token passes for the chat and the stop routes.
	h, _, q := authFixture(t, "127.0.0.1:8081", nil)
	hdr := map[string]string{"Authorization": "Bearer " + q, "X-Gleann-Upstream": "http://10.0.0.2:8080"}
	for _, p := range []string{"/v1/chat/completions", "/stop"} {
		if got := do(h, "POST", p, "127.0.0.1:8081", hdr).Code; got != 200 {
			t.Errorf("%s: %d", p, got)
		}
	}
	for _, m := range []string{"GET", "PUT"} {
		if got := do(h, m, "/api/settings", "127.0.0.1:8081", hdr).Code; got != 403 {
			t.Errorf("%s /api/settings with a query token: %d", m, got)
		}
	}
}

func TestPassthroughUpstreamAllowlistFromConfigAndEnv(t *testing.T) {
	logs := captureUpstreamLog(t)
	a, b, c := newRecUpstream(t), newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a, "bad value", "http://user:pw@host", "http://SECRETTOKEN@other:1/SECRETPATH?k=SECRET#SECRET", b.url())
	for i := 0; i < 3; i++ {
		if w, _ := chatTo(s, context.Background(), b.url(), ""); w.Code != 200 {
			t.Fatalf("a bad entry must not hide the good ones: %d %s", w.Code, w.Body)
		}
	}
	text := logs.String()
	if strings.Count(text, "proxy_upstreams: (unparseable value) skipped") != 1 || strings.Count(text, "proxy_upstreams: http://other:1 skipped") != 1 || strings.Count(text, "proxy_upstreams: http://host skipped") != 1 {
		t.Errorf("each bad entry is logged once:\n%s", text)
	}
	noSecretsIn(t, "log", text)

	// The environment replaces the config list.
	t.Setenv("GLEANN_PROXY_UPSTREAMS", c.url())
	if w, _ := chatTo(s, context.Background(), b.url(), ""); w.Code != http.StatusForbidden {
		t.Fatalf("config list used although the environment is set: %d", w.Code)
	}
	if w, _ := chatTo(s, context.Background(), c.url(), ""); w.Code != 200 {
		t.Fatalf("environment list: %d", w.Code)
	}
	if len(b.all()) != 3 || len(c.all()) != 1 {
		t.Fatalf("b %d, c %d", len(b.all()), len(c.all()))
	}
}

func TestPassthroughUpstreamEditsApplyLive(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	s := newUpstreamsServer(t, a)
	if w, _ := chatTo(s, context.Background(), b.url(), ""); w.Code != http.StatusForbidden {
		t.Fatalf("%d", w.Code)
	}
	next := s.CurrentConfig()
	next.ProxyUpstreams = []string{b.url()}
	s.ApplyConfig(next)
	if w, _ := chatTo(s, context.Background(), b.url(), ""); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
}

func TestPostConfigChecksProxyUpstreams(t *testing.T) {
	_, cfgPath := isolateHome(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := gleann.DefaultConfig()
	cfg.OllamaHost = "http://127.0.0.1:1"
	s := &Server{config: cfg, searchers: map[string]*gleann.LeannSearcher{}}
	w := postConfig(s, `{"proxy_upstreams":["http://10.0.0.2:8080","http://user:secretpw@10.0.0.3"]}`)
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "secretpw") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(s.CurrentConfig().ProxyUpstreams) != 0 {
		t.Fatal("a refused update changed the running config")
	}
	if _, err := os.Stat(cfgPath); err == nil {
		t.Fatal("a refused update wrote the file")
	}
	w = postConfig(s, `{"proxy_upstreams":[" HTTP://10.0.0.2:8080/ ","http://10.0.0.2:8080"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := s.CurrentConfig().ProxyUpstreams; len(got) != 1 || got[0] != "http://10.0.0.2:8080" {
		t.Fatalf("not stored in canonical form: %v", got)
	}
	var onDisk struct {
		ProxyUpstreams []string `json:"proxy_upstreams"`
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil || json.Unmarshal(data, &onDisk) != nil || len(onDisk.ProxyUpstreams) != 1 || onDisk.ProxyUpstreams[0] != "http://10.0.0.2:8080" {
		t.Fatalf("config.json: %v %s", err, data)
	}
	// An update that leaves the list alone passes although a hand edit made it invalid.
	next := s.CurrentConfig()
	next.ProxyUpstreams = []string{"bad value"}
	s.ApplyConfig(next)
	if w := postConfig(s, `{"llm_model":"m"}`); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A stop the alternate answers with 404 (it has not admitted the request yet) is retried against the same
// alternate, still without a key; the configured server sees nothing.
func TestPassthroughUpstreamStopRetryGoesToTheRecordedAlternate(t *testing.T) {
	a, b := newRecUpstream(t), newRecUpstream(t)
	b.stopStatus = []int{http.StatusNotFound, http.StatusNotFound, http.StatusOK}
	b.chatStarted, b.release = make(chan struct{}, 1), make(chan struct{})
	s := newUpstreamsServer(t, a, b.url())
	s.stopRetryWait = func(context.Context) bool { return true } // no sleeping
	r := chatReq(context.Background(), "retry-1")
	r.Header.Set("X-Gleann-Upstream", b.url())
	wait := startChat(s, r)
	recv(t, b.chatStarted)
	if w := stopTo(s, "/stop?id=retry-1", "", ""); w.Code != 200 {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
	close(b.release)
	wait()
	st := b.stops()
	if len(st) != 3 {
		t.Fatalf("alternate stop calls: %d, want 2 retries and the answer", len(st))
	}
	for _, c := range st {
		if c.Query != "id=retry-1" || c.Auth != "" {
			t.Fatalf("stop call %+v", c)
		}
		if _, has := c.Header["Authorization"]; has {
			t.Fatalf("Authorization sent: %v", c.Header)
		}
	}
	a.none(t, "configured")
}

func TestCORSAllowsAndExposesUpstreamHeaders(t *testing.T) {
	h, _, q := authFixture(t, "127.0.0.1:8081", []string{"http://ok.example"})
	get := func(origin string) http.Header {
		hdr := map[string]string{"Authorization": "Bearer " + q}
		if origin != "" {
			hdr["Origin"] = origin
		}
		return do(h, "GET", "/api/indexes", "127.0.0.1:8081", hdr).Header()
	}
	allowed := get("http://ok.example")
	for _, want := range []string{"X-Gleann-Upstream", "X-Request-Id", "X-Conversation-Id"} {
		if !strings.Contains(allowed.Get("Access-Control-Allow-Headers"), want) {
			t.Errorf("Allow-Headers lacks %s: %q", want, allowed.Get("Access-Control-Allow-Headers"))
		}
	}
	for _, want := range []string{"X-Gleann-Upstream", "X-Request-Id", "X-Gleann-Sources", "X-Gleann-Skipped-Indexes"} {
		if !strings.Contains(allowed.Get("Access-Control-Expose-Headers"), want) {
			t.Errorf("Expose-Headers lacks %s: %q", want, allowed.Get("Access-Control-Expose-Headers"))
		}
	}
	for _, origin := range []string{"http://other.example", ""} {
		other := get(origin)
		if other.Get("Access-Control-Allow-Headers") != "" || other.Get("Access-Control-Expose-Headers") != "" || other.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("origin %q got CORS headers: %v", origin, other)
		}
	}
}
