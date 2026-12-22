package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Messages and help must name the real default port (8081) and the real memory
// store (SQLite); both were left behind when they changed.
func TestCLITextsNameTheRealPortAndStore(t *testing.T) {
	stale := regexp.MustCompile(`localhost:8080|Runs on :8080|BBolt|direct bbolt`)
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if m := stale.FindString(line); m != "" {
				t.Errorf("%s:%d says %q", f, i+1, m)
			}
		}
	}
}
