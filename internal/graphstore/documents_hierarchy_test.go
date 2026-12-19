package graphstore

import (
	"context"
	"reflect"
	"testing"
)

func TestDocumentReadPathsFollowHeadingParents(t *testing.T) {
	g, _ := openTestGraph(t)
	insertDocNodes(t, g, []DocNode{
		{ID: "fold1", Type: "folder", Name: "docs"},
		{ID: "doc1", Type: "document", Parent: "fold1", Name: "Guide", RPath: "docs/guide.md"},
		{ID: "h1", Type: "heading", Parent: "doc1", Name: "Intro", Level: 1},
		{ID: "h2", Type: "heading", Parent: "h1", Name: "Details", Level: 2},
		{ID: "c-legacy", Type: "chunk", Parent: "doc1", Text: "legacy part", StartChar: 0, EndChar: 11},
		{ID: "c-nested", Type: "chunk", Parent: "h2", Text: "nested part", StartChar: 13, EndChar: 24},
	})
	mustApply(t, g, FileDelta{File: "a.go", Symbols: []Symbol{
		mkSym("a.Legacy", "a.go", 1),
		mkSym("a.Nested", "a.go", 5),
	}})
	if _, err := g.writer.ExecContext(context.Background(),
		`INSERT INTO doc_explains (chunk_id, fqn) VALUES ('c-legacy', 'a.Legacy'), ('c-nested', 'a.Nested')`); err != nil {
		t.Fatalf("inserting doc_explains: %v", err)
	}

	got, err := g.FullDocument("docs/guide.md")
	if err != nil {
		t.Fatalf("FullDocument: %v", err)
	}
	if got != "legacy part\n\nnested part" {
		t.Fatalf("FullDocument = %q, want both the legacy and heading-parented chunk", got)
	}

	syms, err := g.DocumentSymbols("docs/guide.md")
	if err != nil {
		t.Fatalf("DocumentSymbols: %v", err)
	}
	var fqns []string
	for _, s := range syms {
		fqns = append(fqns, s.FQN)
	}
	if !reflect.DeepEqual(fqns, []string{"a.Legacy", "a.Nested"}) {
		t.Fatalf("DocumentSymbols = %v, want both symbols", fqns)
	}

	for _, tc := range []struct {
		fqn, chunk string
	}{
		{"a.Nested", "c-nested"},
		{"a.Legacy", "c-legacy"},
	} {
		refs, err := g.SymbolDocuments(tc.fqn)
		if err != nil {
			t.Fatalf("SymbolDocuments(%s): %v", tc.fqn, err)
		}
		if len(refs) != 1 {
			t.Fatalf("SymbolDocuments(%s) = %+v, want one chunk", tc.fqn, refs)
		}
		ref := refs[0]
		if ref.RPath != "docs/guide.md" || ref.Title != "Guide" || ref.ChunkID != tc.chunk {
			t.Errorf("SymbolDocuments(%s) = %+v, want docs/guide.md (Guide) %s", tc.fqn, ref, tc.chunk)
		}
	}
}
