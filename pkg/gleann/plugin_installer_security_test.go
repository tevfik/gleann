package gleann

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExtractTarballToDir_RejectsTraversalAndLinks(t *testing.T) {
	makeTGZ := func(name string, typeflag byte, body, linkname string) []byte {
		var buf bytes.Buffer
		gzw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gzw)
		_ = tw.WriteHeader(&tar.Header{Name: "repo-main/", Typeflag: tar.TypeDir, Mode: 0o755})
		hdr := &tar.Header{Name: name, Typeflag: typeflag, Mode: 0o644, Linkname: linkname, Size: int64(len(body))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if len(body) > 0 {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
		_ = tw.Close()
		_ = gzw.Close()
		return buf.Bytes()
	}

	dest := filepath.Join(t.TempDir(), "dest")
	if err := extractTarballToDir(bytes.NewReader(makeTGZ("repo-main/../../evil.txt", tar.TypeReg, "bad", "")), dest); err == nil {
		t.Fatal("expected path traversal error for ../ entry")
	}
	if err := extractTarballToDir(bytes.NewReader(makeTGZ("repo-main/sym", tar.TypeSymlink, "", "/etc/passwd")), dest); err == nil {
		t.Fatal("expected error for symlink entry")
	}

	// Normal file extracts cleanly with sanitized mode.
	good := makeTGZ("repo-main/hello.txt", tar.TypeReg, "ok", "")
	if err := extractTarballToDir(bytes.NewReader(good), dest); err != nil {
		t.Fatalf("unexpected error for valid tarball: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "hello.txt"))
	if err != nil || string(got) != "ok" {
		t.Fatalf("got %q, err=%v", string(got), err)
	}
}

func TestExtractBinaryFromZip_SkipsDirectoryEntry(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if _, err := zw.Create("gleann-plugin-test/"); err != nil {
		t.Fatal(err)
	}
	w, err := zw.Create("sub/gleann-plugin-test")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("BINARY-DATA"))
	_ = zw.Close()

	dest := filepath.Join(t.TempDir(), "gleann-plugin-test")
	if err := extractBinaryFromZip(bytes.NewReader(buf.Bytes()), dest, "gleann-plugin-test"); err != nil {
		t.Fatalf("extractBinaryFromZip: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != "BINARY-DATA" {
		t.Fatalf("got %q, err=%v", string(got), err)
	}
}

func TestDoRestartRetry_ReauthorizesWithRotatedToken(t *testing.T) {
	var hits atomic.Int32
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		if n == 1 {
			// Simulate abrupt plugin drop on first /convert attempt.
			hj, ok := w.(http.Hijacker)
			if ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	pm, err := NewPluginManager()
	if err != nil {
		t.Fatal(err)
	}
	p := &Plugin{
		Name:    "test-retry",
		URL:     srv.URL,
		Command: []string{"true"},
	}
	pm.tokens = map[string]string{p.Name: "rotated-secret-tok"}

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/convert", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("payload")), nil
	}
	// First request intentionally has stale/no Authorization header.
	resp, err := pm.doRestartRetry(srv.Client(), req, p)
	if err != nil {
		t.Fatalf("doRestartRetry: %v", err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer rotated-secret-tok" {
		t.Fatalf("retry Authorization = %q, want %q", gotAuth, "Bearer rotated-secret-tok")
	}
}
