package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/store"
)

func cliArchDocNodes() []graphstore.DocNode {
	const src = "docs/arch.md"
	return []graphstore.DocNode{
		{ID: "folder:docs", Type: "folder", Name: "docs"},
		{ID: "doc:docs/arch.md", Type: "document", Parent: "folder:docs", Name: "Architecture", RPath: src},
		{ID: "doc:docs/arch.md:s0", Type: "heading", Parent: "doc:docs/arch.md", Name: "Platform Guide", Level: 1, StartChar: 0, EndChar: 12},
		{ID: "doc:docs/arch.md:s0.0", Type: "heading", Parent: "doc:docs/arch.md:s0", Name: "Storage Engine", Level: 2, StartChar: 12, EndChar: 36},
		{ID: "doc:docs/arch.md:s0.0.0", Type: "heading", Parent: "doc:docs/arch.md:s0.0", Name: "Compaction", Level: 3, StartChar: 36, EndChar: 60},
		{ID: "doc:docs/arch.md:s0.1", Type: "heading", Parent: "doc:docs/arch.md:s0", Name: "Networking", Level: 2, StartChar: 60, EndChar: 80},
		{ID: "doc:docs/arch.md:s0:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0", Text: "Platform Guide\nTop-level intro.", StartChar: 0, EndChar: 20},
		{ID: "doc:docs/arch.md:s0.0:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0.0", Text: "Storage Engine\nUses SQLite WAL mode.", StartChar: 20, EndChar: 50},
		{ID: "doc:docs/arch.md:s0.0.0:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0.0.0", Text: "Compaction\nRuns nightly at 02:00 UTC.", StartChar: 50, EndChar: 80},
		{ID: "doc:docs/arch.md:s0.1:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0.1", Text: "Networking\nHTTP/2 with TLS 1.3.", StartChar: 80, EndChar: 110},
	}
}

func seedCLIDocGraph(t *testing.T, e *cliEnv, name, source string, nodes []graphstore.DocNode) {
	t.Helper()
	e.seedDocIndex(name, map[string][]store.NewPassage{
		source: {{Text: "stored passage", Meta: `{"section_id":"s0"}`}},
	})
	st, err := store.Open(filepath.Join(e.IndexDir, name, name+".db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := graphstore.New(st).ApplyDocDelta(context.Background(), graphstore.DocDelta{
		RPath: source, Nodes: nodes,
	}); err != nil {
		t.Fatalf("ApplyDocDelta: %v", err)
	}
}

func TestCLIDocRead_SectionUsesDocNodesWithoutDisk(t *testing.T) {
	e := newCLIEnv(t)
	seedCLIDocGraph(t, e, "demo", "docs/arch.md", cliArchDocNodes())
	docPath := filepath.Join(e.Docs, "docs", "arch.md")
	e.write("docs/arch.md", "# Disk Title\n\nDISK ONLY body.\n")

	// doc_nodes is primary even when the file on disk differs.
	r := e.run("doc", "read", docPath, "--section", "s0.0")
	wantExit(t, r, 0)
	mustContain(t, "doc_nodes section", r.Out, "Storage Engine", "Uses SQLite WAL mode.", "Compaction", "Runs nightly at 02:00 UTC.")
	mustNotContain(t, "doc_nodes section", r.Out, "DISK ONLY")
	mustNotContain(t, "doc_nodes section", r.Out, "HTTP/2 with TLS")
	want := "## Storage Engine\n\nUses SQLite WAL mode.\n\n### Compaction\n\nRuns nightly at 02:00 UTC."
	if strings.TrimSpace(r.Out) != want {
		t.Errorf("CLI section output = %q, want %q", strings.TrimSpace(r.Out), want)
	}

	// With the file gone from disk the section still comes from doc_nodes.
	if err := os.Remove(docPath); err != nil {
		t.Fatal(err)
	}
	r = e.run("doc", "read", docPath, "--section", "s0.0")
	wantExit(t, r, 0)
	if strings.TrimSpace(r.Out) != want {
		t.Errorf("CLI section output without disk = %q, want %q", strings.TrimSpace(r.Out), want)
	}
}
