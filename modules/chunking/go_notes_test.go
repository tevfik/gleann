package chunking

import (
	"strings"
	"testing"
)

// go/ast attaches a comment to a declaration or to nothing; the ones attached to
// nothing were in no chunk and no search found them.
func TestGoChunksKeepFreeStandingComments(t *testing.T) {
	src := "package a\n\n// This file explains how the zebra cache is kept warm.\n\n" +
		"// F does.\nfunc F() int {\n\treturn 1\n}\n\n// ── Section ──\n\nfunc G() {}\n\n" +
		"// The quokka table is never written after start.\n"
	cfg := DefaultASTChunkerConfig()
	cfg.AddLineNumbers = false
	chunks := NewASTChunker(cfg).ChunkCode(src, "a.go")
	lines := strings.Split(src, "\n")
	last, notes := 0, 0
	for _, ch := range chunks {
		if ch.StartLine <= last {
			t.Errorf("chunk %s starts at %d, the one before ends at %d", ch.Name, ch.StartLine, last)
		}
		last = ch.EndLine
		if ch.NodeType != "block" {
			continue
		}
		notes++
		if want := strings.Join(lines[ch.StartLine-1:ch.EndLine], "\n"); ch.Text != want {
			t.Errorf("text %q, lines hold %q", ch.Text, want)
		}
	}
	if notes != 2 {
		t.Errorf("%d notes, want the two sentences without the section heading: %+v", notes, chunks)
	}
	cfg.SignaturesOnly = true
	for _, ch := range NewASTChunker(cfg).ChunkCode(src, "a.go") {
		if ch.NodeType == "block" {
			t.Errorf("signatures only, got %q", ch.Text)
		}
	}
}
