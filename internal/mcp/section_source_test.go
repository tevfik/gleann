package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

func mcpArchDocNodes() []graphstore.DocNode {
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

func seedMCPDocGraph(t *testing.T, srv *Server, index, source string, nodes []graphstore.DocNode) {
	t.Helper()
	seedDocStore(t, srv, index, docSeed{
		source:   source,
		passages: []store.NewPassage{{Text: "stored passage", Meta: `{"section_id":"s0"}`}},
	})
	st, err := store.Open(filepath.Join(srv.config.IndexDir, index, index+".db"), store.Options{})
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

func TestReadTool_SectionUsesDocNodesWithoutDisk(t *testing.T) {
	srv, src := serverWithSource(t)
	seedMCPDocGraph(t, srv, "src", "docs/arch.md", mcpArchDocNodes())
	docPath := filepath.Join(src, "docs", "arch.md")
	if err := os.MkdirAll(filepath.Dir(docPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docPath, []byte("# Disk Title\n\nDISK ONLY body.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, isErr := callRead(t, srv, map[string]any{"path": docPath, "section": "s0.0"})
	if isErr {
		t.Fatalf("section read error: %s", out)
	}
	wantText := "## Storage Engine\n\nUses SQLite WAL mode.\n\n### Compaction\n\nRuns nightly at 02:00 UTC."
	if !strings.Contains(out, wantText) {
		t.Errorf("output lacks doc_nodes section text:\n%s", out)
	}
	if !strings.Contains(out, `section=s0.0 "Storage Engine"`) {
		t.Errorf("header lacks resolved section id/title:\n%s", out)
	}
	if strings.Contains(out, "DISK ONLY") || strings.Contains(out, "HTTP/2 with TLS") {
		t.Errorf("output came from disk or leaked a sibling section:\n%s", out)
	}

	// The same section_id and content are resolved through the shared helper
	// used by CLI/tree search (parity).
	sec, found, err := gleann.ReadIndexedSection(context.Background(), srv.config.IndexDir, "src", "docs/arch.md", "s0.0")
	if err != nil || !found || sec.Text != wantText || sec.Title != "Storage Engine" {
		t.Fatalf("shared doc_nodes helper = %+v, found=%v, err=%v", sec, found, err)
	}
}
