package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A value that cannot be used is an error (exit 2) that names the flag; the
// command must not run with some other value instead.
func TestCLIBadFlagValuesAreErrors(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	wantExit(t, e.run("index", "build", "demo", "--docs", e.Docs, "--graph"), 0)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"search", "demo", "q", "--hybrid-alpha", "abc"}, "--hybrid-alpha needs a number"},
		{[]string{"search", "demo", "q", "--hybrid-alpha", "7"}, "--hybrid-alpha is a weight from 0 to 1"},
		{[]string{"search", "demo", "q", "--rerank-pool", "abc"}, "--rerank-pool needs a number"},
		{[]string{"search", "demo", "q", "--rerank", "--rerank-url", "http://127.0.0.1:1", "--rerank-chars", "abc"}, "--rerank-chars needs a number"},
		{[]string{"search", "demo", "q", "--top-k"}, "--top-k needs a value"},
		{[]string{"ask", "demo", "q", "--rerank-pool", "abc"}, "--rerank-pool needs a number"},
		{[]string{"ask", "demo", "q", "--context-budget", "abc"}, "--context-budget needs a number"},
		{[]string{"ask", "demo", "q", "--preserve-top-m", "-3"}, "--preserve-top-m needs a number"},
		{[]string{"ask", "demo", "q", "--repeat-penalty", "abc"}, "--repeat-penalty needs a number"},
		{[]string{"ask", "demo", "q", "--repeat-penalty", "-1"}, "--repeat-penalty needs a number"},
		{[]string{"def", "Thing", "--index", "demo", "-k", "abc"}, "-k needs a number"},
		{[]string{"def", "Thing", "--index", "demo", "-k"}, "-k needs a value"},
		{[]string{"def", "Thing", "--index", "demo", "--kind", "bogus"}, `unknown --kind "bogus"`},
		{[]string{"graph", "query", "Thing", "--index", "demo", "--depth", "abc"}, "--depth needs a number"},
		{[]string{"index", "build", "other", "--docs", e.Docs, "--max-minutes", "abc"}, "--max-minutes needs a number"},
		{[]string{"index", "build", "other", "--docs", e.Docs, "--mcp=maybe"}, `--mcp must be true or false, got "maybe"`},
		{[]string{"index", "set", "demo", "--mcp=maybe"}, `--mcp must be true or false, got "maybe"`},
		{[]string{"memory", "prune", "--age"}, "--age needs a value"},
	} {
		r := e.run(tc.args...)
		if r.Code != 2 || !strings.Contains(r.Err, tc.want) {
			t.Errorf("gleann %s: exit %d, stderr %q; want exit 2 and %q", strings.Join(tc.args, " "), r.Code, r.Err, tc.want)
		}
	}
	idx := e.IndexDir
	if meta, err := gleann.GetIndexMeta(idx, "demo"); err != nil || !meta.IsMCPExposed() {
		t.Errorf("--mcp=maybe hid the index from MCP (err %v)", err)
	}
	if _, err := gleann.GetIndexMeta(idx, "other"); err == nil {
		t.Error("a refused build left an index")
	}
}

func TestCLIIndexUsageNamesRealCommands(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	for _, sub := range []string{"remove", "info"} {
		r := e.run("index", sub)
		wantExit(t, r, 1)
		mustContain(t, sub, r.Err, "usage: gleann index "+sub+" <name")
	}
}

// Setting one key is not the setup: a later setup must not ask for --force,
// and it keeps what was set.
func TestCLIConfigSetDoesNotCompleteTheSetup(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	cfgPath := filepath.Join(e.Home, ".gleann", "config.json")
	read := func() map[string]any {
		t.Helper()
		data, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, kv := range [][2]string{{"top_k", "3"}, {"llm_model", "my-model"}, {"rag.retrieval.expand", "false"}, {"max_tokens", "123"}} {
		wantExit(t, e.run("config", "set", kv[0], kv[1]), 0)
		if m := read(); m["completed"] == true {
			t.Fatalf("config set %s marked the setup as completed: %v", kv[0], m)
		}
	}
	r := e.run("doctor")
	mustContain(t, "doctor", r.Out, "Config loaded", "Setup was not run")

	wantExit(t, e.run("setup", "--bootstrap", "--host", e.Ollama.URL), 0)
	m := read()
	if m["completed"] != true || m["top_k"] != 3.0 || m["llm_model"] != "my-model" || m["max_tokens"] != 123.0 {
		t.Errorf("setup after config set: %v", m)
	}
	wantExit(t, e.run("config", "set", "top_k", "4"), 0)
	if m := read(); m["completed"] != true || m["top_k"] != 4.0 {
		t.Errorf("config set after the setup: %v", m)
	}
}

func TestCLIConfigProviderNames(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	for _, key := range []string{"embedding_provider", "code_embedding_provider", "doc_embedding_provider", "llm_provider"} {
		r := e.run("config", "set", key, "bogus")
		if r.Code != 1 || !strings.Contains(r.Err, `unknown provider "bogus"`) {
			t.Errorf("config set %s bogus: exit %d, %q", key, r.Code, r.Err)
		}
		wantExit(t, e.run("config", "set", key, "openai"), 0)

		fSaveConfig(t, e.Home, `{"completed":true,"`+key+`":"bogus"}`)
		r = e.run("config", "validate")
		if r.Code != 1 || !strings.Contains(r.Err, key+`: unknown provider "bogus"`) {
			t.Errorf("config validate with %s bogus: exit %d, %q", key, r.Code, r.Err)
		}
		if err := os.Remove(filepath.Join(e.Home, ".gleann", "config.json")); err != nil {
			t.Fatal(err)
		}
	}
	wantExit(t, e.run("config", "set", "embedding_provider", "gemini"), 0)
}

// `search --all` is the owner's search: an index hidden from MCP agents is
// found like the others.
func TestCLISearchAllCoversIndexesHiddenFromMCP(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	wantExit(t, e.run("index", "build", "hidden", "--docs", e.Docs), 0)
	wantExit(t, e.run("index", "set", "hidden", "--private"), 0)
	r := e.run("search", "--all", "deploy", "--json")
	wantExit(t, r, 0)
	mustContain(t, "search --all", r.Out, `"hidden"`)
}
