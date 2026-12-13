package server

import (
	"net/http"
	"strings"
	"testing"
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
