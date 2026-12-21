package indexer

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEnsureGoInPathUsesFallback(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	if err := os.WriteFile(filepath.Join(binDir, exe), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	env := ensureGoInPath([]string{"PATH=/nonexistent", "GOROOT=" + tmp})
	got := ""
	for _, e := range env {
		if strings.HasPrefix(e, "PATH=") {
			got = strings.TrimPrefix(e, "PATH=")
		}
	}
	if !strings.HasPrefix(got, binDir) {
		t.Fatalf("PATH = %q, want prefix %q", got, binDir)
	}
}
