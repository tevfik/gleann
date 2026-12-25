package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The index name of a search may be left out, and flags may stand anywhere.
func TestCLISearchTarget(t *testing.T) {
	e := newCLIEnv(t)
	wantExit(t, e.run("search", "rate limiter"), 2) // no index yet
	e.sampleDocs()
	wantExit(t, e.run("index", "build", "demo", "--docs", e.Docs, "--no-report", "--no-agents"), 0)
	for _, args := range [][]string{
		{"rate limiter"},
		{"demo", "rate limiter"},
		{"demo", "rate", "limiter"},
		{"--top-k", "3", "demo", "rate limiter"},
		{"--top-k", "3", "rate limiter"},
		{"--all", "rate limiter"},
		{"demo", "rate limiter", "--all"},
	} {
		r := e.run(append([]string{"search"}, args...)...)
		wantExit(t, r, 0)
		mustContain(t, args[0], r.Out, "rate limiter", "server/main.go")
	}
	for _, args := range [][]string{{"demo"}, {"--json"}, {"demo", "--json"}} {
		r := e.run(append([]string{"search"}, args...)...)
		wantExit(t, r, 2)
		mustContain(t, args[0], r.Err, "no query given")
	}

	// Several indexes: the one of the working directory, else none.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "a.md"), []byte("Another project."), 0o600); err != nil {
		t.Fatal(err)
	}
	wantExit(t, e.run("index", "build", "other", "--docs", other, "--no-report", "--no-agents"), 0)
	t.Chdir(filepath.Join(e.Docs, "server"))
	r := e.run("search", "rate limiter")
	wantExit(t, r, 0)
	mustContain(t, "in the directory", r.Out, "server/main.go")
	if err := os.WriteFile("new.go", []byte("package main\n\nfunc quokkaSync() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = e.run("index", "sync")
	wantExit(t, r, 0)
	mustContain(t, "sync in the directory", r.Err, "Using index: demo")
	mustContain(t, "after the sync", e.run("search", "quokkaSync").Out, "server/new.go")
	t.Chdir(other + "/..")
	wantExit(t, e.run("index", "sync"), 1)
	r = e.run("search", "rate limiter")
	wantExit(t, r, 2)
	mustContain(t, "elsewhere", r.Err, "several indexes exist (demo, other)")
}
