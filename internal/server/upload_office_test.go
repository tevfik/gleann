package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
)

// officeReader registers a document plugin that answers every file with status and message.
func officeReader(t *testing.T, status int, message string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
	}))
	t.Cleanup(srv.Close)
	dir, err := configpath.GetConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"plugins": []any{map[string]any{"name": "gleann-plugin-docs", "url": srv.URL,
		"capabilities": []string{gleann.CapDocumentExtraction}, "extensions": []string{".odt", ".rtf", ".pdf"}}}})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugins.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Without LibreOffice the document plugin says "unavailable" for every OpenDocument and RTF file, and the upload was told
// to try again for ever. gleann reads these itself. A file that the plugin refuses stays refused, and a scan is left to it.
func TestUploadReadsOpenDocumentAndRTFItself(t *testing.T) {
	var odt bytes.Buffer
	z := zip.NewWriter(&odt)
	f, _ := z.Create("content.xml")
	_, _ = f.Write([]byte(`<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:p>The heron sings at dawn.</text:p></office:text></office:body></office:document-content>`))
	z.Close()
	for _, tc := range []struct {
		name, file, data string
		status, want     int
		text             string
	}{
		{"no program for it", "letter.odt", odt.String(), 503, 200, "heron sings"},
		{"no program for it", "letter.rtf", `{\rtf1\ansi\ansicpg1254 The heron sings a \'feark\'fd.\par}`, 503, 200, "sings a şarkı"},
		{"a refused file", "letter.odt", odt.String(), 422, 422, ""},
		{"a scan", "scan.pdf", "%PDF-1.4 fake", 503, 503, ""},
	} {
		t.Run(tc.name+" "+tc.file, func(t *testing.T) {
			_, h, cfg := newBuildServer(t)
			officeReader(t, tc.status, "backend unavailable: this format needs LibreOffice")
			w := doUpload(t, h, "up", tc.file, tc.data)
			if w.Code != tc.want {
				t.Fatalf("upload: %d %s, want %d", w.Code, w.Body, tc.want)
			}
			if tc.want == 200 {
				p := httptest.NewRecorder()
				if h.ServeHTTP(p, httptest.NewRequest(http.MethodGet, "/api/indexes/up/passages?limit=5", nil)); !strings.Contains(p.Body.String(), tc.text) {
					t.Errorf("passages %s, want %q", p.Body, tc.text)
				}
			} else if _, err := gleann.GetIndexMeta(cfg.IndexDir, "up"); err == nil {
				t.Error("an index stayed")
			}
		})
	}
}
