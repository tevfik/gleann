package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIAskAgentSearches(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	e.build("demo")
	llm := eScriptedLLM(t,
		eLLMStep{Reply: "Thought: search first\nAction: leann_search\nAction Input: token"},
		eLLMStep{Reply: "Thought: done\nFinal Answer: found it"},
	)
	r := e.run("ask", "demo", "how are tokens validated", "--agent", "--no-cache", "--base-url", llm.URL)
	wantExit(t, r, 0)
	mustContain(t, "search step", r.Err, `Action="leann_search"`)
	mustContain(t, "answer", r.Out, "found it")
}

func TestCLIMemoryAddShortKeepsTheNote(t *testing.T) {
	e := newCLIEnv(t)
	r := e.run("memory", "add", "short", "refactoring", "auth")
	wantExit(t, r, 0)
	mustContain(t, "add short", r.Out, "Added to medium", "refactoring auth")
	mustContain(t, "add short note", r.Err, "gleann serve")
	r = e.run("memory", "list", "--tier", "medium")
	wantExit(t, r, 0)
	mustContain(t, "list", r.Out, "refactoring auth")
}

func TestCLIMemoryStatsNamesTheDatabase(t *testing.T) {
	e := newCLIEnv(t)
	wantExit(t, e.run("memory", "remember", "a fact"), 0)
	r := e.run("memory", "stats")
	wantExit(t, r, 0)
	_, path, ok := strings.Cut(r.Out, "Store path:")
	path, _, _ = strings.Cut(strings.TrimSpace(path), "\n")
	if !ok || !strings.HasSuffix(path, "memory.sqlite") {
		t.Fatalf("Store path = %q, want the SQLite database\n%s", path, r.Out)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error(err)
	}
}

func TestCLIVersionFlags(t *testing.T) {
	e := newCLIEnv(t)
	want := e.run("version")
	for _, f := range []string{"--version", "-v"} {
		r := e.run(f)
		wantExit(t, r, 0)
		if r.Out != want.Out {
			t.Errorf("gleann %s = %q, want %q", f, r.Out, want.Out)
		}
	}
	if !configExemptCommands["--version"] || !configExemptCommands["-v"] {
		t.Error("--version and -v must run with a malformed config, like version")
	}
}

func TestCLIGraphPathShortNames(t *testing.T) {
	e := newCGraphEnv(t)
	r := e.graph("path", "main", "validate")
	wantExit(t, r, 0)
	mustContain(t, "path by short names", r.Out, "1. ", "example.com/fixture/service.validate")

	r = e.graph("path", "main", "NoSuchSymbolAnywhere")
	wantExit(t, r, 1)
	mustContain(t, "unknown symbol", r.Err, "no path")
}

func TestCLIGraphTOCOutput(t *testing.T) {
	e := newCGraphEnv(t)
	for _, args := range [][]string{{"toc"}, {"toc", "--json"}} {
		want := e.graph(args...)
		wantExit(t, want, 0)
		file := filepath.Join(t.TempDir(), "toc.txt")
		r := e.graph(append(args, "--output", file)...)
		wantExit(t, r, 0)
		got, err := os.ReadFile(file)
		if err != nil || string(got) != want.Out {
			t.Errorf("%v --output wrote %q, %v; want %q", args, got, err, want.Out)
		}
		mustContain(t, "message", r.Out, file)
	}
	r := e.graph("toc", "--output", filepath.Join(t.TempDir(), "missing", "toc.txt"))
	wantExit(t, r, 1)
}

func TestCLISetupIncludeSubmodules(t *testing.T) {
	for _, include := range []bool{false, true} {
		e := newCLIEnv(t)
		e.sampleDocs()
		e.write(".gitmodules", "[submodule \"sub\"]\n\tpath = sub\n\turl = https://example.com/sub.git\n")
		e.write("sub/inside.md", "# Inside\n\nText of the submodule.\n")
		args := []string{"setup", "--auto", "--yes", "--host", e.Ollama.URL, "--docs", e.Docs, "--name", "proj"}
		if include {
			args = append(args, "--include-submodules")
		}
		wantExit(t, e.run(args...), 0)
		r := e.run("search", "proj", "submodule", "--no-rerank", "--json")
		wantExit(t, r, 0)
		if got := strings.Contains(r.Out, "inside.md"); got != include {
			t.Errorf("--include-submodules %v: submodule file indexed = %v", include, got)
		}
	}
}
