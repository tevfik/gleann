package server

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestUploadBodyLimitReturns413(t *testing.T) {
	t.Setenv("GLEANN_MAX_UPLOAD_BYTES", "128")
	// Trigger the MaxBytesReader branch with a payload well past limit + framing overhead.
	// Use a small custom limit check and test the UploadFile limit directly via oversized body.
	s := NewServer(gleann.Config{IndexDir: t.TempDir()}, ":0", "test")
	t.Cleanup(func() { s.bgManager.Stop() })

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "big.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(bytes.Repeat([]byte("a"), 2<<20)); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/indexes/bigidx/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.SetPathValue("name", "bigidx")
	w := httptest.NewRecorder()
	s.handleUpload(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("handleUpload status = %d, want 413; body=%s", w.Code, w.Body.String())
	}
}

func TestDefaultChatCompletionsBodyLimitReturns413(t *testing.T) {
	s := NewServer(gleann.Config{IndexDir: t.TempDir()}, ":0", "test")
	t.Cleanup(func() { s.bgManager.Stop() })

	// Stream valid JSON just over maxPassthroughBody (64 MiB) so json.Decoder hits MaxBytesReader.
	overLimit := &chunkedJSONReader{
		prefix:    []byte(`{"model":"gleann/demo","messages":[{"role":"user","content":"`),
		fill:      'a',
		fillBytes: maxPassthroughBody + 1024,
		suffix:    []byte(`"}]}`),
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", overLimit)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("handleChatCompletions status = %d, want 413; body=%s", w.Code, w.Body.String())
	}
}

type chunkedJSONReader struct {
	prefix    []byte
	fill      byte
	fillBytes int64
	suffix    []byte
}

func (r *chunkedJSONReader) Read(p []byte) (int, error) {
	written := 0
	if len(r.prefix) > 0 {
		n := copy(p, r.prefix)
		r.prefix = r.prefix[n:]
		written += n
	}
	if written < len(p) && r.fillBytes > 0 {
		want := int64(len(p) - written)
		if want > r.fillBytes {
			want = r.fillBytes
		}
		for i := int64(0); i < want; i++ {
			p[written+int(i)] = r.fill
		}
		r.fillBytes -= want
		written += int(want)
	}
	if written < len(p) && len(r.suffix) > 0 {
		n := copy(p[written:], r.suffix)
		r.suffix = r.suffix[n:]
		written += n
	}
	if written == 0 {
		return 0, bytes.ErrTooLarge // never reached once MaxBytesReader stops reading
	}
	return written, nil
}

// The body cap of POST /mcp must leave room for a gleann_index_file upload at
// its documented limit (64 MiB decoded, sent as base64), and still be a cap.
func TestMCPBodyLimitFitsIndexFileUpload(t *testing.T) {
	read := func(path string, n int64) error {
		var err error
		h := bodyLimitMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			_, err = io.Copy(io.Discard, r.Body)
		}))
		body := io.LimitReader(&chunkedJSONReader{fill: 'a', fillBytes: n + 1}, n)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, body))
		return err
	}
	encoded := int64(base64.StdEncoding.EncodedLen(64 << 20))
	if err := read("/mcp", encoded+1024); err != nil {
		t.Errorf("a 64 MiB file does not fit: %v", err)
	}
	if err := read("/mcp", encoded+4<<20); err == nil {
		t.Error("POST /mcp has no body limit")
	}
	if err := read("/api/search", encoded); err == nil {
		t.Error("the limit of the other routes was raised too")
	}

	t.Setenv("GLEANN_MCP_MAX_UPLOAD_BYTES", "100663296") // 96 MiB
	if err := read("/mcp", int64(base64.StdEncoding.EncodedLen(96<<20))); err != nil {
		t.Errorf("GLEANN_MCP_MAX_UPLOAD_BYTES is not honoured: %v", err)
	}
}

// An upload over the general 16 MiB cap reaches the tool.
func TestMCPHTTPIndexFileOverGeneralBodyLimit(t *testing.T) {
	_, _, ts, admin, _ := newMCPHTTPFixture(t, "full")
	c := newMCPHTTPClient(t, ts.URL+"/mcp", admin)
	res := callMCPTool(t, c, "gleann_index_file", map[string]any{
		"index":          "idx", // not empty: the tool refuses it without building
		"source_name":    "big.txt",
		"content_base64": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("word "), 18<<20/5)),
	})
	if !res.IsError || structuredErrorCode(t, res) == "" {
		t.Errorf("want the tool's own refusal of a non-empty index, got %+v", res)
	}
}
