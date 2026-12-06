package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// fakeOpenAIEmbed is an OpenAI-style /v1/embeddings server that remembers every input text it was sent.
type fakeOpenAIEmbed struct {
	*httptest.Server
	mu     sync.Mutex
	inputs []string
}

func newFakeOpenAIEmbed(t *testing.T) *fakeOpenAIEmbed {
	t.Helper()
	f := &fakeOpenAIEmbed{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input any `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var texts []string
		switch v := req.Input.(type) {
		case string:
			texts = []string{v}
		case []any:
			for _, x := range v {
				texts = append(texts, x.(string))
			}
		}
		f.mu.Lock()
		f.inputs = append(f.inputs, texts...)
		f.mu.Unlock()
		data := make([]map[string]any, len(texts))
		for i, s := range texts {
			data[i] = map[string]any{"index": i, "embedding": fakeEmbedding(s, 16)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeOpenAIEmbed) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.inputs
	f.inputs = nil
	return out
}

func countPrefixed(texts []string, prefix string) (with, without int) {
	for _, s := range texts {
		if strings.HasPrefix(s, prefix) {
			with++
		} else {
			without++
		}
	}
	return
}

// saved prompt templates reach an index build, are recorded in the index, and the search then prefixes the query
// with the recorded one, whatever the config says by then. An index built without templates stays unprefixed.
func TestSavedPromptTemplatesBuildAndSearch(t *testing.T) {
	e := newCLIEnv(t)
	srv := newFakeOpenAIEmbed(t)
	e.sampleDocs()
	const qp = "Instruct: Given a question, find the passage that answers it\nQuery: "
	saved := func(build, query string) {
		b, _ := json.Marshal(map[string]any{
			"completed": true, "embedding_provider": "openai", "embedding_model": "harrier-oss-v1-0.6b",
			"embedding_base_url": srv.URL + "/v1", "build_prompt_template": build, "query_prompt_template": query,
		})
		fSaveConfig(t, e.Home, string(b))
	}

	// Instruction model: query instruction only, passages plain.
	saved("", qp)
	e.build("inst", "--model", "harrier-oss-v1-0.6b", "--provider", "openai")
	if with, _ := countPrefixed(srv.take(), "Instruct:"); with != 0 {
		t.Fatalf("passages must stay plain when only the query template is set, %d prefixed", with)
	}
	meta, err := gleann.GetIndexMeta(e.IndexDir, "inst")
	if err != nil || meta.PassagePrefix != "" || meta.QueryPrefix != qp {
		t.Fatalf("meta = %+v, %v; want only the query prefix recorded", meta, err)
	}
	// Config changed afterwards: the index keeps what it recorded.
	saved("", "other: ")
	r := e.run("search", "inst", "rate limiter", "--model", "harrier-oss-v1-0.6b", "--provider", "openai")
	if r.Code != 0 {
		t.Fatalf("search: %s %s", r.Out, r.Err)
	}
	var q []string
	for _, s := range srv.take() {
		if strings.Contains(s, "rate limiter") {
			q = append(q, s)
		}
	}
	if len(q) == 0 || q[0] != qp+"rate limiter" {
		t.Fatalf("query texts sent = %q, want the recorded prefix", q)
	}

	// Both templates: passages get the build one on build.
	saved("passage: ", "query: ")
	e.build("both", "--model", "harrier-oss-v1-0.6b", "--provider", "openai")
	in := srv.take()
	if with, without := countPrefixed(in, "passage: "); with == 0 || without != 0 {
		t.Fatalf("every passage must carry the build template: %d with, %d without", with, without)
	}
	if meta, err := gleann.GetIndexMeta(e.IndexDir, "both"); err != nil || meta.PassagePrefix != "passage: " || meta.QueryPrefix != "query: " {
		t.Fatalf("both meta = %+v, %v", meta, err)
	}

	// A sync after the config changed keeps using the recorded prefixes.
	saved("changed: ", "changed-q: ")
	e.write("docs/extra.md", "# Extra\n\nA brand new passage about gardening.\n")
	if r := e.run("index", "sync", "both", "--docs", e.Docs, "--model", "harrier-oss-v1-0.6b", "--provider", "openai"); r.Code != 0 {
		t.Fatalf("sync: %s %s", r.Out, r.Err)
	}
	in = srv.take()
	if with, without := countPrefixed(in, "passage: "); with == 0 || without != 0 {
		t.Fatalf("sync must use the recorded passage prefix: %q", in)
	}

	// No templates and a model without automatic prompts: nothing recorded, nothing prefixed.
	saved("", "")
	e.build("plain", "--model", "harrier-oss-v1-0.6b", "--provider", "openai")
	for _, s := range srv.take() {
		if strings.HasPrefix(s, "passage: ") || strings.HasPrefix(s, "Instruct:") {
			t.Fatalf("unprefixed index got a prefixed text %q", s)
		}
	}
	if meta, err := gleann.GetIndexMeta(e.IndexDir, "plain"); err != nil || meta.PassagePrefix != "" || meta.QueryPrefix != "" {
		t.Fatalf("plain meta = %+v, %v", meta, err)
	}
	if r := e.run("search", "plain", "rate limiter", "--model", "harrier-oss-v1-0.6b", "--provider", "openai"); r.Code != 0 {
		t.Fatalf("plain search: %s %s", r.Out, r.Err)
	}
	var sawQuery bool
	for _, s := range srv.take() {
		if strings.Contains(s, "rate limiter") {
			sawQuery = true
			if s != "rate limiter" {
				t.Fatalf("query to an index without a recorded prefix was changed: %q", s)
			}
		}
	}
	if !sawQuery {
		t.Fatal("the plain search never embedded its query")
	}
}

func TestConfigSetPromptTemplates(t *testing.T) {
	cfg := &tui.OnboardResult{}
	for _, c := range []struct{ key, in, want string }{
		{"query_prompt_template", `"Q: \n"`, "Q: \n"},
		{"query-prompt-template", `query: `, "query: "},
		{"query_prompt_template", `  query:  `, "  query:  "},
		{"build_prompt_template", `"passage: "`, "passage: "},
	} {
		if _, err := applyConfigSet(cfg, c.key, c.in); err != nil {
			t.Fatalf("%s: %v", c.key, err)
		}
		got := cfg.QueryPromptTemplate
		if strings.HasPrefix(c.key, "build") {
			got = cfg.BuildPromptTemplate
		}
		if got != c.want {
			t.Fatalf("%s %q = %q, want %q", c.key, c.in, got, c.want)
		}
	}
	if _, err := applyConfigSet(cfg, "query_prompt_template", `"bad\q"`); err == nil {
		t.Fatal("a malformed quoted value must be refused")
	}
	if embeddingKeyToClear("query_prompt_template", "") != "query_prompt_template" || embeddingKeyToClear("build_prompt_template", `""`) != "build_prompt_template" {
		t.Fatal("an empty template must clear the saved key")
	}
}

// What the settings screens show and confirm reads back as the same prefix.
func TestSettingsPromptTemplateRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", home+"/.gleann")
	const q = "Instruct: x\nQuery: "
	fSaveConfig(t, home, `{"completed":true,"query_prompt_template":"Instruct: x\nQuery: ","build_prompt_template":"passage: ","embedding_provider":"openai"}`)
	reg := tui.Settings()
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	disp := reg.Display(c, "query_prompt_template")
	if strings.Contains(disp, "\n") || !strings.HasPrefix(disp, `"`) {
		t.Fatalf("a prefix with a line break must show quoted on one line: %q", disp)
	}
	// Enter without a change: the displayed text is set back.
	for _, k := range []string{"query_prompt_template", "build_prompt_template"} {
		if err := reg.Set(c, k, reg.Display(c, k)); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	got := tui.LoadSavedConfig()
	if got.QueryPromptTemplate != q || got.BuildPromptTemplate != "passage: " {
		t.Fatalf("round trip changed the prefixes: %q %q", got.QueryPromptTemplate, got.BuildPromptTemplate)
	}
	// An edit takes effect, unquoted text stays itself.
	c, _ = reg.Load()
	if _, errs := reg.Update(c, map[string]any{"build_prompt_template": `"passage: "`, "query_prompt_template": "plain query:"}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	got = tui.LoadSavedConfig()
	if got.BuildPromptTemplate != "passage: " || got.QueryPromptTemplate != "plain query:" {
		t.Fatalf("edit: %q %q", got.BuildPromptTemplate, got.QueryPromptTemplate)
	}
}
