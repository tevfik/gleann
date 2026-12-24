package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// twoReadmes sets up the indexes "api" and "web", each with its own README.md
// in its own source directory, and returns their directories by index.
func twoReadmes(t *testing.T) (indexDir string, names []string) {
	t.Helper()
	indexDir = t.TempDir()
	for _, name := range []string{"api", "web"} {
		src := t.TempDir()
		doc := "# " + name + " guide\n\n## Setup\n\nThe " + name + " setup. See Appendix B.\n\n## Appendix B\n\nThe " + name + " appendix.\n"
		if err := os.WriteFile(filepath.Join(src, "README.md"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(IndexMeta{Name: name, SourceDir: src})
		if err := os.MkdirAll(filepath.Join(indexDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(indexDir, name, name+".meta.json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return indexDir, []string{"api", "web"}
}

func readmeHit(index string, score float32) SearchResult {
	return SearchResult{Text: "The " + index + " setup. See Appendix B.", Score: score,
		Metadata: map[string]any{"source": "README.md", "section_title": "Setup", "_index": index}}
}

// checkOwnText fails when a result of one index carries the other's text.
func checkOwnText(t *testing.T, results []SearchResult) (texts string) {
	t.Helper()
	for _, r := range results {
		own := resultIndex(r)
		other := map[string]string{"api": "web", "web": "api"}[own]
		if other == "" {
			t.Errorf("a result lost its index: %+v", r)
		} else if strings.Contains(r.Text, "The "+other) {
			t.Errorf("a result of %q carries the text of %q: %q", own, other, r.Text)
		}
		texts += r.Text + "\n"
	}
	return texts
}

func TestExpandSectionsStaysInTheIndexOfTheResult(t *testing.T) {
	dir, names := twoReadmes(t)
	out := ExpandDocumentSections(context.Background(), []SearchResult{readmeHit("web", 0.9), readmeHit("api", 0.8)},
		SectionExpandConfig{IndexDir: dir, IndexNames: names})
	texts := checkOwnText(t, out)
	for _, want := range []string{"The web setup", "The api setup", "The web appendix", "The api appendix"} {
		if !strings.Contains(texts, want) {
			t.Errorf("missing %q in:\n%s", want, texts)
		}
	}
}

func TestBudgetedContextStaysInTheIndexOfTheResult(t *testing.T) {
	dir, names := twoReadmes(t)
	out, rep := SelectBudgetedContext(context.Background(), []SearchResult{readmeHit("web", 0.9), readmeHit("api", 0.8)},
		BudgetedSelectConfig{IndexDir: dir, IndexNames: names, TokenBudget: 4000, CrossRefLambda: 0.5})
	texts := checkOwnText(t, out)
	if rep.CrossRefAdded != 2 || !strings.Contains(texts, "The web appendix") || !strings.Contains(texts, "The api appendix") {
		t.Errorf("cross references added: %d, texts:\n%s", rep.CrossRefAdded, texts)
	}
}

func TestTreeSearchTellsNamesakesApart(t *testing.T) {
	dir, names := twoReadmes(t)
	srv, last := replyWith(t, "application/json", `{"choices":[{"message":{"content":"{\"sections\":[{\"path\":\"web:README.md\",\"id\":\"Setup\"}]}"},"finish_reason":"stop"}]}`)
	search := &staticResultSearcher{results: []SearchResult{readmeHit("api", 0.9), readmeHit("web", 0.8)}}
	c := NewChat(search, ChatConfig{Provider: LLMOpenAI, Model: "m", BaseURL: srv.URL})
	out, choices, err := c.TreeSearchSelect(context.Background(), "web setup?", TreeSearchConfig{IndexDir: dir, IndexNames: names})
	if err != nil || len(choices) != 1 || len(out) != 1 {
		t.Fatalf("out %+v, choices %+v, err %v", out, choices, err)
	}
	checkOwnText(t, out)
	if resultIndex(out[0]) != "web" || !strings.Contains(out[0].Text, "The web setup") {
		t.Errorf("selected web:README.md, got %+v", out[0])
	}
	prompt, _ := json.Marshal(*last)
	if !strings.Contains(string(prompt), "Document: api:README.md") || !strings.Contains(string(prompt), "Document: web:README.md") {
		t.Errorf("the outline does not tell the two documents apart: %s", prompt)
	}
}

// A README.md in the directory the command runs in is not the indexed one.
func TestDocumentTextIsNotTakenFromTheWorkingDirectory(t *testing.T) {
	dir, _ := twoReadmes(t)
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# Unrelated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	text, ok := loadTreeSearchDoc(context.Background(), TreeSearchConfig{IndexDir: dir, IndexNames: []string{"web"}}, docRef{source: "README.md"})
	if !ok || !strings.Contains(text, "web guide") {
		t.Fatalf("text %q, %v", text, ok)
	}
	// No index says where its files are: the working directory still serves.
	if text, _ = loadTreeSearchDoc(context.Background(), TreeSearchConfig{}, docRef{source: "README.md"}); !strings.Contains(text, "Unrelated") {
		t.Fatalf("without an index: %q", text)
	}
}

func TestLabelsNameTheIndex(t *testing.T) {
	r := readmeHit("web", 1)
	if got := formatResultWithOptions(r, 1, false); !strings.HasPrefix(got, "[1] (index: web, source: README.md)\n") {
		t.Errorf("passage label: %q", got)
	}
	if got := FormatReferences(Citations{Used: []int{1}}, []SearchResult{r}); !strings.Contains(got, "[1] web:README.md") {
		t.Errorf("reference: %q", got)
	}
}

func TestTreeSearchCutsBetweenCharacters(t *testing.T) {
	doc := "# D\n\n## S\n\n" + strings.Repeat("şğı", 2000)
	srv, _ := replyWith(t, "application/json", `{"choices":[{"message":{"content":"{\"sections\":[{\"path\":\"d.md\",\"id\":\"S\"}]}"}}]}`)
	search := &staticResultSearcher{results: []SearchResult{{Text: "x", Score: 1, Metadata: map[string]any{"source": "d.md"}}}}
	c := NewChat(search, ChatConfig{Provider: LLMOpenAI, Model: "m", BaseURL: srv.URL})
	for limit := 1000; limit < 1004; limit++ {
		out, _, err := c.TreeSearchSelect(context.Background(), "q", TreeSearchConfig{MaxContextChars: limit,
			LoadDocument: func(context.Context, string) (string, bool) { return doc, true }})
		if err != nil || len(out) != 1 || !strings.Contains(out[0].Text, "[section truncated]") {
			t.Fatalf("limit %d: %v %+v", limit, err, out)
		}
		if !utf8.ValidString(out[0].Text) {
			t.Errorf("limit %d: the cut splits a character", limit)
		}
	}
}

// The count and the weights of a multi-index search come from the
// configuration unless the call overrides them.
func TestMultiSearcherUsesTheConfiguredResultCount(t *testing.T) {
	cfg, emb := buildMultiFixture(t)
	cfg.SearchConfig = DefaultConfig().SearchConfig
	cfg.SearchConfig.TopK = 2
	ms, err := LoadMultiSearcher(context.Background(), cfg, emb, []string{"tools", "fruit", "cake"})
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
	for want, opts := range map[int][]SearchOption{2: nil, 3: {WithTopK(3)}} {
		rs, err := ms.Search(context.Background(), "apple", opts...)
		if err != nil || len(rs) != want {
			t.Errorf("%d results, want %d (%v)", len(rs), want, err)
		}
	}
}

func TestCutStreamIsAnError(t *testing.T) {
	const (
		sse    = "text/event-stream"
		openAI = `data: {"choices":[{"delta":{"content":"par"}}]}` + "\n\n"
		anth   = `data: {"type":"content_block_delta","delta":{"text":"par"}}` + "\n\n"
		oll    = `{"message":{"content":"par"}}` + "\n"
	)
	for _, tc := range []struct {
		name, body string
		provider   LLMProvider
		cut        bool
	}{
		{"openai cut", openAI, LLMOpenAI, true},
		{"openai empty", "", LLMOpenAI, true},
		{"openai finish_reason only", openAI + `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n", LLMOpenAI, false},
		{"openai DONE only", openAI + "data: [DONE]\n\n", LLMOpenAI, false},
		{"openai no space after the colon", strings.ReplaceAll(openAI+"data: [DONE]\r\n\r\n", "data: ", "data:"), LLMOpenAI, false},
		{"ollama cut", oll, LLMOllama, true},
		{"ollama done", oll + `{"done":true}` + "\n", LLMOllama, false},
		{"anthropic cut", anth, LLMAnthropic, true},
		{"anthropic done", anth + `data: {"type":"message_stop"}` + "\n\n", LLMAnthropic, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStreamServer(t, http.StatusOK, sse, tc.body)
			got, err := collectStream(t, newTestChat(tc.provider, s.srv.URL))
			if errors.Is(err, ErrStreamCut) != tc.cut || (!tc.cut && err != nil) {
				t.Errorf("err = %v, want cut = %v", err, tc.cut)
			}
			if tc.body != "" && got != "par" {
				t.Errorf("streamed %q", got)
			}
		})
	}
	s := newStreamServer(t, http.StatusOK, sse, anth+`data: {"type":"error","error":{"type":"overloaded_error"}}`+"\n\n")
	if _, err := collectStream(t, newTestChat(LLMAnthropic, s.srv.URL)); err == nil || !strings.Contains(err.Error(), "overloaded_error") {
		t.Errorf("anthropic error event: %v", err)
	}
}
