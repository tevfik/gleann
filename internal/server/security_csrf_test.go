package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// csrfFixture is the auth-off (loopback admin) handler with a counter of
// how many requests reached the application.
func csrfFixture(t *testing.T, cors []string) (http.Handler, *int) {
	t.Helper()
	hits := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; w.WriteHeader(200) })
	return securityMiddleware(newSecurityConfig("127.0.0.1:8081", nil, cors), inner), &hits
}

func post(h http.Handler, method, path, host, ctype string, hdr map[string]string) int {
	r := httptest.NewRequest(method, path, strings.NewReader(`{"x":1}`))
	r.Host = host
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

// The reported attack: a web page posts a "simple" text/plain request with a
// foreign Origin to the loopback API; with auth off it used to be accepted.
func TestCSRF_SimpleCrossOriginPostRejected(t *testing.T) {
	h, hits := csrfFixture(t, nil)
	for _, p := range []string{"/api/indexes/x/search", "/api/config", "/api/indexes/x", "/api/indexes/x/build"} {
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			got := post(h, m, p, "127.0.0.1:8081", "text/plain", map[string]string{"Origin": "https://evil.example"})
			if got != 403 {
				t.Errorf("%s %s: got %d want 403", m, p, got)
			}
		}
	}
	if *hits != 0 {
		t.Errorf("handler reached %d times", *hits)
	}
}

func TestCSRF_OriginRules(t *testing.T) {
	h, _ := csrfFixture(t, []string{"https://app.example.com"})
	cases := []struct {
		name, ctype, host string
		hdr               map[string]string
		want              int
	}{
		{"no origin (curl, CLI, MCP)", "application/json", "127.0.0.1:8081", nil, 200},
		{"no origin, no content type", "", "127.0.0.1:8081", nil, 200},
		{"no origin, curl -d default", "application/x-www-form-urlencoded", "127.0.0.1:8081", nil, 200},
		{"same origin", "application/json", "127.0.0.1:8081", map[string]string{"Origin": "http://127.0.0.1:8081"}, 200},
		{"same origin localhost", "application/json", "localhost:8081", map[string]string{"Origin": "http://localhost:8081"}, 200},
		{"allow-listed origin", "application/json", "127.0.0.1:8081", map[string]string{"Origin": "https://app.example.com"}, 200},
		{"foreign origin", "application/json", "127.0.0.1:8081", map[string]string{"Origin": "https://evil.example"}, 403},
		{"other loopback port", "application/json", "127.0.0.1:8081", map[string]string{"Origin": "http://127.0.0.1:3000"}, 403},
		{"localhost vs 127.0.0.1", "application/json", "127.0.0.1:8081", map[string]string{"Origin": "http://localhost:8081"}, 403},
		{"null origin", "application/json", "127.0.0.1:8081", map[string]string{"Origin": "null"}, 403},
		{"referer other site, no origin", "application/x-www-form-urlencoded", "127.0.0.1:8081", map[string]string{"Referer": "https://evil.example/page"}, 403},
		{"referer same host, no origin", "application/json", "127.0.0.1:8081", map[string]string{"Referer": "http://127.0.0.1:8081/ui"}, 200},
		{"garbage origin", "application/json", "127.0.0.1:8081", map[string]string{"Origin": "://%"}, 403},
		{"rebinding host", "application/json", "evil.example:8081", nil, 403},
		{"rebinding host with same-origin origin", "application/json", "evil.example:8081", map[string]string{"Origin": "http://evil.example:8081"}, 403},
	}
	for _, c := range cases {
		if got := post(h, "POST", "/api/config", c.host, c.ctype, c.hdr); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestCSRF_NullNeverAllowListed(t *testing.T) {
	h, _ := csrfFixture(t, []string{"null", "https://app.example.com"})
	if got := post(h, "POST", "/api/config", "127.0.0.1:8081", "application/json", map[string]string{"Origin": "null"}); got != 403 {
		t.Errorf("null origin allow-listed: got %d", got)
	}
}

// A non-loopback bind has no Host check; a rebinding page whose Origin matches
// its own Host passes the guard and must be stopped by authentication.
func TestCSRF_NonLoopbackRebindingNeedsToken(t *testing.T) {
	h, _, _ := authFixture(t, "0.0.0.0:8081", nil)
	hdr := map[string]string{"Origin": "http://evil.example:8081"}
	if got := post(h, "POST", "/api/config", "evil.example:8081", "application/json", hdr); got != 401 {
		t.Errorf("got %d want 401", got)
	}
}

// The same rules through the real mux and middleware chain, not a stub.
func TestCSRF_RealMux(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	s := &Server{config: cfg, searchers: make(map[string]*gleann.LeannSearcher)}
	h := securityMiddleware(newSecurityConfig("127.0.0.1:8081", nil, nil), withMiddleware(s.buildMux()))
	evil := map[string]string{"Origin": "https://evil.example"}
	if got := post(h, "POST", "/api/indexes/x/search", "127.0.0.1:8081", "text/plain", evil); got != 403 {
		t.Errorf("search: got %d want 403", got)
	}
	if got := post(h, "POST", "/api/config", "127.0.0.1:8081", "text/plain", nil); got != 415 {
		t.Errorf("config text/plain: got %d want 415", got)
	}
	// Legitimate request reaches the real handler (a missing index, not a guard error).
	if got := post(h, "POST", "/api/indexes/nope/search", "127.0.0.1:8081", "application/json", nil); got == 403 || got == 415 {
		t.Errorf("legit request blocked: %d", got)
	}
}

func TestCSRF_ContentTypeRules(t *testing.T) {
	h, _ := csrfFixture(t, nil)
	cases := []struct {
		name, path, ctype string
		want              int
	}{
		{"json", "/api/config", "application/json", 200},
		{"json charset", "/api/config", "application/json; charset=utf-8", 200},
		{"none", "/api/config", "", 200},
		{"text/plain", "/api/config", "text/plain", 415},
		{"text/plain charset", "/api/config", "Text/Plain;charset=UTF-8", 415},
		{"form", "/api/config", "application/x-www-form-urlencoded", 200}, // curl -d without a header; Origin check covers browsers
		{"multipart on JSON route", "/api/config", "multipart/form-data; boundary=x", 415},
		{"multipart on upload", "/api/indexes/x/upload", "multipart/form-data; boundary=x", 200},
		{"text/ping", "/api/config", "text/ping", 415},
		{"csp report", "/api/config", "application/csp-report", 415},
		{"unparsable", "/api/config", "application/json; charset", 415},
		{"text/plain on upload", "/api/indexes/x/upload", "text/plain", 415},
	}
	for _, c := range cases {
		if got := post(h, "POST", c.path, "127.0.0.1:8081", c.ctype, nil); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
	if got := post(h, "GET", "/api/config", "127.0.0.1:8081", "text/plain", map[string]string{"Origin": "https://evil.example"}); got != 200 {
		t.Errorf("safe method must pass the guard, got %d", got)
	}
	// Upload from the same origin is allowed; from a foreign one it is not.
	if got := post(h, "POST", "/api/indexes/x/upload", "127.0.0.1:8081", "multipart/form-data; boundary=x", map[string]string{"Origin": "http://127.0.0.1:8081"}); got != 200 {
		t.Errorf("same-origin upload got %d", got)
	}
	if got := post(h, "POST", "/api/indexes/x/upload", "127.0.0.1:8081", "multipart/form-data; boundary=x", map[string]string{"Origin": "https://evil.example"}); got != 403 {
		t.Errorf("cross-origin upload got %d", got)
	}
}

// With auth on, a foreign Origin is refused too (even with a valid bearer).
func TestCSRF_AuthOnForeignOriginRejected(t *testing.T) {
	h, admin, _ := authFixture(t, "127.0.0.1:8081", nil)
	hdr := map[string]string{"Authorization": "Bearer " + admin, "Origin": "https://evil.example"}
	if got := post(h, "POST", "/api/config", "127.0.0.1:8081", "application/json", hdr); got != 403 {
		t.Errorf("got %d want 403", got)
	}
	hdr["Origin"] = "http://127.0.0.1:8081"
	if got := post(h, "POST", "/api/config", "127.0.0.1:8081", "application/json", hdr); got != 200 {
		t.Errorf("same origin got %d want 200", got)
	}
}
