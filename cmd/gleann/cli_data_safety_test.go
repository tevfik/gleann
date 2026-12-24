package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// `uninstall --all` names the directory it deletes and stops before it removes
// anything when that directory is not gleann's.
func TestCLIUninstallAllChecksTheDataDir(t *testing.T) {
	e := newCLIEnv(t)
	runs := 0
	orig := runUninstall
	t.Cleanup(func() { runUninstall = orig })
	runUninstall = func(bool) { runs++ }

	own := filepath.Join(filepath.Dir(e.Home), "gleann-data")
	if err := os.MkdirAll(filepath.Join(own, "indexes"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GLEANN_CONFIG_DIR", own)
	r := e.runIn("n\n", "uninstall", "--all")
	wantExit(t, r, 0)
	mustContain(t, "prompt", r.Out, "long-term memory in "+own+".")

	t.Setenv("GLEANN_CONFIG_DIR", "~")
	r = e.run("uninstall", "--all", "--yes")
	wantExit(t, r, 1)
	mustContain(t, "home", r.Err, "nothing was removed", "home directory")
	if runs != 0 {
		t.Errorf("uninstall ran %d times", runs)
	}
}

// A rebuild that cannot succeed leaves the index as it is.
func TestCLIRebuildFailureKeepsTheIndex(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	wantExit(t, e.run("index", "build", "demo", "--docs", e.Docs, "--no-report", "--no-agents"), 0)
	search := func(what string) {
		t.Helper()
		r := e.run("search", "demo", "rate limiter")
		wantExit(t, r, 0)
		mustContain(t, what, r.Out, "server/main.go")
	}
	search("before")

	moved := e.Docs + "-moved"
	if err := os.Rename(e.Docs, moved); err != nil {
		t.Fatal(err)
	}
	r := e.run("index", "rebuild", "demo")
	wantExit(t, r, 1)
	mustContain(t, "source directory gone", r.Err, "nothing was changed")
	search("source directory gone")

	if err := os.Mkdir(e.Docs, 0o755); err != nil {
		t.Fatal(err)
	}
	r = e.run("index", "rebuild", "demo")
	wantExit(t, r, 1)
	mustContain(t, "source directory empty", r.Err, "no documents found", `The existing index "demo" was kept`)
	search("source directory empty")

	// A dual-model rebuild replaces the single index with two, once both exist.
	dual := []string{"index", "rebuild", "demo", "--docs", moved, "--code-model", "code-embed", "--doc-model", "doc-embed", "--no-report", "--no-agents"}
	e.Ollama.mu.Lock()
	e.Ollama.failEmb = true
	e.Ollama.mu.Unlock()
	if r = e.run(dual...); r.Code == 0 {
		t.Fatal("dual rebuild without an embedder succeeded")
	}
	if !gleann.IsIndexDir(e.IndexDir, "demo") {
		t.Fatal("the failed dual rebuild removed the index")
	}
	e.Ollama.mu.Lock()
	e.Ollama.failEmb = false
	e.Ollama.mu.Unlock()
	wantExit(t, e.run(dual...), 0)
	for name, want := range map[string]bool{"demo": false, "demo-code": true, "demo-docs": true} {
		if got := gleann.IsIndexDir(e.IndexDir, name); got != want {
			t.Errorf("after the dual rebuild: index %s exists %v, want %v", name, got, want)
		}
	}
}
