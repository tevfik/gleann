package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"

	mcpsdk "github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

// newDatedServer has two indexes whose documents state their dates.
func newDatedServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("GLEANN_TAGS", "")
	dir := t.TempDir()
	embedder := &testBudgetEmbedder{dim: 4}
	cfg := gleann.DefaultConfig()
	cfg.IndexDir, cfg.Backend = dir, "hnsw"
	item := func(file, date, text string) gleann.Item {
		return gleann.Item{Text: text, Metadata: map[string]any{"source": file, gleann.MetaDate: date}}
	}
	s := NewServer(Config{IndexDir: dir, EmbeddingProvider: "custom", EmbeddingModel: "test-model"})
	s.embedder = embedder
	t.Cleanup(s.Close)
	for name, items := range map[string][]gleann.Item{
		"bills": {
			item("internet-08.md", "2026-08-01", "internet invoice of august"), item("internet-10.md", "2026-10-01", "internet invoice of october"),
			item("gas-12.md", "2026-12-01", "gas invoice of december"),
		},
		"mail": {item("reminder.eml", "2026-11-05T09:30", "reminder: the internet invoice is due"), item("hello.eml", "2026-12-20T08:00", "greetings")},
	} {
		b, err := gleann.NewBuilder(cfg, embedder)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Build(context.Background(), name, items); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// inOrder reports whether the parts are in text, one after the other.
func inOrder(text string, parts ...string) bool {
	at := 0
	for _, p := range parts {
		i := strings.Index(text[at:], p)
		if i < 0 {
			return false
		}
		at += i + len(p)
	}
	return true
}

func TestSearchByDate(t *testing.T) {
	s := newDatedServer(t)
	search := func(args map[string]interface{}) string {
		t.Helper()
		return searchText(t, s, args)
	}
	// Across indexes: the newest of the documents with both words first, each with its date.
	out := search(map[string]interface{}{"index": "@all", "query": "internet invoice", "order": "newest", "top_k": 3.0})
	if !inOrder(out, "reminder.eml", "Date: 2026-11-05 09:30 (stated in the document)", "internet-10.md", "internet-08.md") {
		t.Errorf("newest across indexes:\n%s", out)
	}
	out = search(map[string]interface{}{"index": "bills", "query": "internet invoice", "order": "oldest", "top_k": 1.0})
	if !strings.Contains(out, "internet-08.md") || strings.Contains(out, "internet-10.md") {
		t.Errorf("oldest:\n%s", out)
	}
	out = search(map[string]interface{}{"index": "bills", "query": "invoice", "date_from": "2026-09", "date_to": "2026-10", "top_k": 5.0})
	if !strings.Contains(out, "internet-10.md") || strings.Contains(out, "internet-08.md") || strings.Contains(out, "gas-12.md") {
		t.Errorf("from September to October:\n%s", out)
	}
	// Without a query the documents are listed by date.
	out = search(map[string]interface{}{"index": "mail", "query": "", "order": "newest", "top_k": 1.0})
	if !strings.Contains(out, "hello.eml") || strings.Contains(out, "reminder.eml") {
		t.Errorf("the newest mail:\n%s", out)
	}
	for name, args := range map[string]map[string]interface{}{
		"date_from": {"index": "bills", "query": "invoice", "date_from": "last month"},
		"date_to":   {"index": "bills", "query": "invoice", "date_to": "15.10.2026"},
		"order":     {"index": "bills", "query": "invoice", "order": "latest"},
		"query":     {"index": "bills", "query": ""},
	} {
		res := callToolResult(t, s.handleSearch, args)
		if text := res.Content[0].(mcpsdk.TextContent).Text; !res.IsError || !strings.Contains(text, name) {
			t.Errorf("a wrong %s is not refused: %s", name, text)
		}
	}
	out = callTool(t, s.handleSearchMulti, map[string]interface{}{"query": "internet invoice", "order": "newest", "top_k": 2.0})
	if !inOrder(out, "reminder.eml", "internet-10.md") || strings.Contains(out, "internet-08.md") {
		t.Errorf("gleann_search_multi, newest:\n%s", out)
	}
	// The other tools that search take the same parameters.
	for name, call := range map[string]func(map[string]interface{}) string{
		"gleann_search_ids": func(a map[string]interface{}) string {
			a["index"] = "bills"
			return callTool(t, s.handleSearchIDs, a)
		},
		"gleann_retrieve": func(a map[string]interface{}) string {
			a["indexes"] = []any{"bills"}
			return callTool(t, s.handleRetrieve, a)
		},
	} {
		if out := call(map[string]interface{}{"query": "invoice", "date_from": "2026-09", "date_to": "2026-10"}); !strings.Contains(out, "internet-10.md") || strings.Contains(out, "internet-08.md") || strings.Contains(out, "gas-12.md") {
			t.Errorf("%s, from September to October:\n%s", name, out)
		}
		if out := call(map[string]interface{}{"query": "internet invoice", "order": "oldest", "top_k": 1.0}); !strings.Contains(out, "internet-08.md") || strings.Contains(out, "internet-10.md") {
			t.Errorf("%s, oldest:\n%s", name, out)
		}
	}
	if out := callTool(t, s.handleSearchIDs, map[string]interface{}{"index": "bills", "query": "gas invoice", "order": "newest"}); !strings.Contains(out, `"date": "2026-12-01"`) {
		t.Errorf("gleann_search_ids does not show the date:\n%s", out)
	}
	if got := retrieveSkipReason(fmt.Errorf("index x: %w", gleann.ErrNoDates), true); !strings.Contains(got, "rebuild") {
		t.Errorf("an index without dates is left out because of %q", got)
	}
	for name, res := range map[string]*mcpsdk.CallToolResult{
		"gleann_search_ids": callToolResult(t, s.handleSearchIDs, map[string]interface{}{"index": "bills", "query": "x", "order": "latest"}),
		"gleann_retrieve":   callToolResult(t, s.handleRetrieve, map[string]interface{}{"indexes": []any{"bills"}, "query": "x", "order": "latest"}),
		"gleann_ask":        callToolResult(t, s.handleAsk, map[string]interface{}{"index": "bills", "question": "x", "order": "latest"}),
	} {
		if text := res.Content[0].(mcpsdk.TextContent).Text; !res.IsError || !strings.Contains(text, "order") {
			t.Errorf("%s does not refuse a wrong order: %s", name, text)
		}
	}
}
