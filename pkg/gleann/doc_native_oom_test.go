package gleann

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeExtractor_CorruptPDFDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	ext := NewNativeExtractor()

	corruptPayloads := map[string][]byte{
		"empty.pdf":     {},
		"truncated.pdf": []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"),
		"garbage.pdf":   []byte("%PDF-1.4\n\x00\xff\xfe\xfdxref\n0 999999\ntrailer\n<< /Root 99 0 R >>\nstartxref\n-5\n%%EOF"),
	}
	for name, data := range corruptPayloads {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		// Must never panic; returning an error or empty markdown is acceptable.
		_, _ = ext.Extract(p)
	}
}

func TestNativePDFConcurrency_EnvOverrideAndClamp(t *testing.T) {
	t.Setenv("GLEANN_NATIVE_PDF_WORKERS", "3")
	if got := nativePDFConcurrency(); got != 3 {
		t.Errorf("got %d, want 3", got)
	}
	t.Setenv("GLEANN_NATIVE_PDF_WORKERS", "99")
	if got := nativePDFConcurrency(); got != 8 {
		t.Errorf("clamped got %d, want 8", got)
	}
	t.Setenv("GLEANN_NATIVE_PDF_WORKERS", "")
	if got := nativePDFConcurrency(); got < 1 || got > 2 {
		t.Errorf("default got %d, want 1..2", got)
	}
}
