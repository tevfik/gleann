package memory

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// truncatedBody serves a response that announces more bytes than it sends and
// then drops the connection, so reading the body fails midway.
func truncatedBody(t *testing.T, contentType string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: " + contentType + "\r\nContent-Length: 1000\r\n\r\n{\"engine\":")
		_ = buf.Flush()
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProbeAddress_TruncatedBody(t *testing.T) {
	if probeAddress(truncatedBody(t, "application/json").URL) {
		t.Fatal("a health answer cut off mid-body was accepted")
	}
}

func TestRemoteClient_ContextBodyReadFailure(t *testing.T) {
	c := NewRemoteClient(truncatedBody(t, "application/xml").URL)
	_, err := c.Context("repo")
	wantErr(t, "Context", err, "read context")
}

// Without a home directory there is no config.json or server.pid to read.
func TestRemoteDiscovery_NoHomeDirectory(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if a := readConfigServerAddr(); a != "" {
		t.Errorf("readConfigServerAddr = %q", a)
	}
	if a := readPIDServerAddr(); a != "" {
		t.Errorf("readPIDServerAddr = %q", a)
	}
}

// The same server named by config.json and server.pid is probed once.
func TestRemote_DuplicateCandidatesCollapse(t *testing.T) {
	var probes atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable) // never healthy: every candidate is tried
	}))
	defer ts.Close()

	home := isolateRemote(t)
	t.Setenv("GLEANN_REMOTE_ADDR", "")
	cfg := `{"server_addr":"` + ts.URL + `"}`
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	pid := `{"addr":"` + strings.TrimPrefix(ts.URL, "http://") + `/"}`
	if err := os.WriteFile(filepath.Join(home, ".gleann", "server.pid"), []byte(pid), 0o644); err != nil {
		t.Fatal(err)
	}
	// The built-in default is probed after these; whatever it answers does
	// not matter here, only how often the configured server was asked.
	_ = Remote()
	if n := probes.Load(); n != 1 {
		t.Fatalf("server probed %d times, want once", n)
	}
}
