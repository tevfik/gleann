package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestUploadEmptyAndUnsupportedReturnClientErrors(t *testing.T) {
	_, h, _ := newBuildServer(t)

	// 1. Empty text file -> 422 Unprocessable Entity (not 500).
	w := doUpload(t, h, "t-empty", "empty.txt", "")
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty file: got %d %s, want 422", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "no text to index") {
		t.Fatalf("empty file body = %q, want 'no text to index'", w.Body.String())
	}

	// 2. Whitespace-only text file -> 422 Unprocessable Entity.
	w = doUpload(t, h, "t-blank", "blank.txt", "   \n\t\n  ")
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("blank file: got %d %s, want 422", w.Code, w.Body.String())
	}

	// 3. Unsupported binary file (.bin) -> 415 Unsupported Media Type.
	binPayload := "\x7fELF\x00\x01\x02\x03binary payload\x00\xff"
	w = doUpload(t, h, "t-bin", "program.bin", binPayload)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported .bin: got %d %s, want 415", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "unsupported file type .bin") {
		t.Fatalf("unsupported .bin body = %q", w.Body.String())
	}

	// 4. Extensionless binary file -> 415 with clear "no extension" message.
	w = doUpload(t, h, "t-noext", "passwd", binPayload)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("extensionless binary: got %d %s, want 415", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "no extension") {
		t.Fatalf("extensionless binary body = %q, want 'no extension'", w.Body.String())
	}
}

// A document that cannot be read or holds only pictures is the fault of the file,
// and no index is left behind that holds nothing but its name.
func TestUploadOfUnreadableDocuments(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	t.Setenv("PATH", t.TempDir()) // no pdftotext
	noText := "%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n" +
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>\nendobj\n"
	noText += fmt.Sprintf("xref\n0 4\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n%010d 00000 n \ntrailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		strings.Index(noText, "1 0 obj"), strings.Index(noText, "2 0 obj"), strings.Index(noText, "3 0 obj"), len(noText))
	for name, tc := range map[string]struct{ content, want string }{
		"scan.pdf":    {noText, "no text to index; if it is a scan"},
		"broken.pdf":  {"%PDF-1.4 junk", "could not read broken.pdf: the file is damaged"},
		"broken.docx": {"PK junk", "could not read broken.docx: the file is damaged"},
		"broken.xlsx": {"junk", "could not read broken.xlsx: the file is damaged"},
		"broken.epub": {"junk", "could not read broken.epub: the file is damaged"},
	} {
		index := strings.ReplaceAll(name, ".", "-")
		w := doUpload(t, h, index, name, tc.content)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want 422 with %q", name, w.Code, w.Body.String(), tc.want)
		}
		if _, err := gleann.GetIndexMeta(cfg.IndexDir, index); err == nil {
			t.Errorf("%s: an index was left behind", name)
		}
	}
}

// An index directory that cannot be written is not a busy index: waiting does not help.
func TestUnwritableIndexDirectoryIsNotBusy(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	// A directory where the lock file should be fails to open for every user, root included.
	if err := os.MkdirAll(filepath.Join(cfg.IndexDir, "t-dir.lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	upload := doUpload(t, h, "t-dir", "a.txt", "some text")
	build := httptest.NewRecorder()
	h.ServeHTTP(build, httptest.NewRequest(http.MethodPost, "/api/indexes/t-dir/build", strings.NewReader(`{"texts":["some text"]}`)))
	for route, w := range map[string]*httptest.ResponseRecorder{"upload": upload, "build": build} {
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "retry") || strings.Contains(w.Body.String(), cfg.IndexDir) {
			t.Errorf("%s = %d %s, want 500 without a call to retry and without the path", route, w.Code, w.Body.String())
		}
	}
}
