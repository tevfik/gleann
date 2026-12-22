package main

import (
	"path/filepath"
	"testing"
)

func TestSearchNoHybridOnLexicalOnlyIndex(t *testing.T) {
	e := newCLIEnv(t)
	docs := t.TempDir()
	d1WriteFile(t, filepath.Join(docs, "a.txt"), "hello alpha\n")
	wantExit(t, e.run("index", "build", "lex", "--docs", docs, "--lexical-only", "--no-plugins", "--progress", "none"), 0)
	r := e.run("search", "lex", "alpha", "--no-hybrid")
	wantExit(t, r, 1)
	mustContain(t, "no-hybrid", r.Err, `index "lex" is lexical-only`)
}
