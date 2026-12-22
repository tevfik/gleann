package multimodal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeArgPath(t *testing.T) {
	if got := safeArgPath("-evil.pdf"); got != "./-evil.pdf" {
		t.Fatalf("safeArgPath(-evil.pdf) = %q", got)
	}
	if got := safeArgPath("normal.pdf"); got != "normal.pdf" {
		t.Fatalf("safeArgPath(normal.pdf) = %q", got)
	}
}

func TestProcessFile_RejectsOversizedBeforeRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "huge.png")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(51 << 20); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	proc := NewProcessor("http://127.0.0.1:1", "llava")
	res := proc.ProcessFile(p)
	if res.Error == nil || !strings.Contains(res.Error.Error(), "too large") {
		t.Fatalf("expected too-large error, got %v", res.Error)
	}
}
