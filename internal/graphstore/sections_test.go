package graphstore

import (
	"errors"
	"testing"
)

func seedSectionTree(t *testing.T, g *SQLite) {
	t.Helper()
	insertDocNodes(t, g, []DocNode{
		{ID: "folder:docs", Type: "folder", Name: "docs"},
		{ID: "doc:docs/guide.md", Type: "document", Parent: "folder:docs", Name: "Guide", RPath: "docs/guide.md", Summary: "Guide summary"},
		{ID: "doc:docs/guide.md:s0", Type: "heading", Parent: "doc:docs/guide.md", Name: "Platform", Level: 1, Summary: "Platform overview", StartChar: 0, EndChar: 10},
		{ID: "doc:docs/guide.md:s0.0", Type: "heading", Parent: "doc:docs/guide.md:s0", Name: "Storage", Level: 2, Summary: "Storage summary", StartChar: 11, EndChar: 30},
		{ID: "doc:docs/guide.md:s0.0.0", Type: "heading", Parent: "doc:docs/guide.md:s0.0", Name: "WAL", Level: 3, StartChar: 31, EndChar: 50},
		{ID: "doc:docs/guide.md:s0.1", Type: "heading", Parent: "doc:docs/guide.md:s0", Name: "Networking", Level: 2, StartChar: 51, EndChar: 70},
		{ID: "doc:docs/guide.md:s0:chunk", Type: "chunk", Parent: "doc:docs/guide.md:s0", Text: "Platform\nIntro body", StartChar: 0, EndChar: 20},
		{ID: "doc:docs/guide.md:s0.0:chunk", Type: "chunk", Parent: "doc:docs/guide.md:s0.0", Text: "Storage\nUses SQLite WAL.", StartChar: 20, EndChar: 50},
		{ID: "doc:docs/guide.md:s0.0.0:chunk", Type: "chunk", Parent: "doc:docs/guide.md:s0.0.0", Text: "WAL\nCheckpoints every 1000 pages.", StartChar: 50, EndChar: 90},
		{ID: "doc:docs/guide.md:s0.1:chunk", Type: "chunk", Parent: "doc:docs/guide.md:s0.1", Text: "Networking\nHTTP/2 with TLS.", StartChar: 90, EndChar: 120},
	})
}

func TestSectionContextNestedBreadcrumb(t *testing.T) {
	g, _ := openTestGraph(t)
	seedSectionTree(t, g)

	for _, args := range []struct{ sid, node string }{
		{"s0.0.0", "doc:docs/guide.md:s0.0.0"},
		{"", "doc:docs/guide.md:s0.0.0"},
		{"s0.0.0", ""},
		{"WAL", ""},
	} {
		ctx, err := g.SectionContext("docs/guide.md", args.sid, args.node)
		if err != nil {
			t.Fatalf("SectionContext(%q, %q): %v", args.sid, args.node, err)
		}
		if ctx.Source != "docs/guide.md" || ctx.NodeID != "doc:docs/guide.md:s0.0.0" ||
			ctx.Title != "WAL" || ctx.Level != 3 || ctx.Summary != "" {
			t.Errorf("SectionContext(%q, %q) = %+v", args.sid, args.node, ctx)
		}
		wantBreadcrumb := "docs > Guide > Platform > Storage > WAL"
		if ctx.Breadcrumb != wantBreadcrumb {
			t.Errorf("breadcrumb = %q, want %q", ctx.Breadcrumb, wantBreadcrumb)
		}
		if ctx.SectionPath != "Platform > Storage > WAL" {
			t.Errorf("section path = %q", ctx.SectionPath)
		}
		if ctx.FolderName != "docs" || ctx.DocumentName != "Guide" {
			t.Errorf("document identity = %+v", ctx)
		}
	}
	// Missing section/document are ErrSectionNotFound.
	if _, err := g.SectionContext("docs/guide.md", "missing", ""); !errors.Is(err, ErrSectionNotFound) {
		t.Errorf("missing section err = %v, want ErrSectionNotFound", err)
	}
	if _, err := g.SectionContext("docs/missing.md", "s0", ""); !errors.Is(err, ErrSectionNotFound) {
		t.Errorf("missing document err = %v, want ErrSectionNotFound", err)
	}
}

func TestSectionTextReconstructsNestedSection(t *testing.T) {
	g, _ := openTestGraph(t)
	seedSectionTree(t, g)

	for _, ref := range []string{"s0.0", "doc:docs/guide.md:s0.0", "storage"} {
		sec, err := g.SectionText("docs/guide.md", ref)
		if err != nil {
			t.Fatalf("SectionText(%q): %v", ref, err)
		}
		if sec.ID != "s0.0" || sec.Title != "Storage" || sec.Level != 2 || sec.Summary != "Storage summary" {
			t.Errorf("SectionText(%q) metadata = %+v", ref, sec)
		}
		want := "## Storage\n\nUses SQLite WAL.\n\n### WAL\n\nCheckpoints every 1000 pages."
		if sec.Text != want {
			t.Errorf("SectionText(%q) text =\n%q\nwant\n%q", ref, sec.Text, want)
		}
		if sec.Tokens == 0 {
			t.Error("expected non-zero token estimate")
		}
	}
	// A section without descendants does not leak siblings.
	net, err := g.SectionText("docs/guide.md", "s0.1")
	if err != nil {
		t.Fatalf("SectionText(s0.1): %v", err)
	}
	if net.Text != "## Networking\n\nHTTP/2 with TLS." {
		t.Errorf("s0.1 text = %q", net.Text)
	}
	if _, err := g.SectionText("docs/guide.md", "missing"); !errors.Is(err, ErrSectionNotFound) {
		t.Errorf("missing section err = %v, want ErrSectionNotFound", err)
	}
}

func TestSectionTextHeadinglessDocument(t *testing.T) {
	g, _ := openTestGraph(t)
	insertDocNodes(t, g, []DocNode{
		{ID: "doc:docs/plain.md", Type: "document", Name: "Plain", RPath: "docs/plain.md"},
		{ID: "doc:docs/plain.md:c0", Type: "chunk", Parent: "doc:docs/plain.md", Text: "just body"},
	})
	if _, err := g.SectionText("docs/plain.md", "s0"); !errors.Is(err, ErrSectionNotFound) {
		t.Fatalf("headingless SectionText err = %v, want ErrSectionNotFound", err)
	}
	if _, err := g.SectionContext("docs/plain.md", "s0", ""); !errors.Is(err, ErrSectionNotFound) {
		t.Errorf("headingless SectionContext err = %v, want ErrSectionNotFound", err)
	}
}
