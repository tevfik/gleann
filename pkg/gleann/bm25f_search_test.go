package gleann

import (
	"context"
	"testing"
)

func TestSearchBM25F_UnfilteredPureLexicalAndFiltered(t *testing.T) {
	dir := t.TempDir()
	b, emb := newFormat2Builder(t, dir, 8)
	// Same length texts so testEmbedder yields equal dense distances.
	items := []Item{
		{
			Text:     "alpha catalyst summary catalyst detail records for review ok",
			Metadata: map[string]any{"source": "notes/general_memo.md", "kind": "docs", "doc_title": "General Memo", "section_title": "Overview"},
		},
		{
			Text:     "alpha catalyst summary notes and figures for review complete",
			Metadata: map[string]any{"source": "filings/catalyst_2023.md", "kind": "docs", "doc_title": "Catalyst 2023", "section_title": "Catalyst Liquidity"},
		},
	}
	if err := b.Build(context.Background(), "bm25fidx", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(context.Background(), "bm25fidx"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ctx := context.Background()
	// Pure lexical BM25F should rank catalyst_2023.md first.
	lexRes, err := s.Search(ctx, "catalyst", WithTopK(2), WithHybridAlpha(0), WithBM25F(true))
	if err != nil {
		t.Fatal(err)
	}
	if len(lexRes) != 2 || lexRes[0].Metadata["source"] != "filings/catalyst_2023.md" {
		t.Fatalf("pure lexical BM25F top = %v, want filings/catalyst_2023.md", sourcesOf(lexRes))
	}

	// Default lexical parity (BM25F=false): general_memo.md wins on body TF.
	defRes, err := s.Search(ctx, "catalyst", WithTopK(2), WithHybridAlpha(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(defRes) != 2 || defRes[0].Metadata["source"] != "notes/general_memo.md" {
		t.Fatalf("default lexical top = %v, want notes/general_memo.md", sourcesOf(defRes))
	}

	// Filtered BM25F path with convex fusion (preserves BM25F margin over equal dense distances).
	filt := []MetadataFilter{{Field: "kind", Operator: "eq", Value: "docs"}}
	filtRes, err := s.Search(ctx, "catalyst", WithTopK(2), WithHybridAlpha(0.5), WithFusion("convex"), WithBM25F(true), WithMetadataFilter(filt...))
	if err != nil {
		t.Fatal(err)
	}
	if len(filtRes) != 2 || filtRes[0].Metadata["source"] != "filings/catalyst_2023.md" {
		t.Fatalf("filtered BM25F top = %v, want filings/catalyst_2023.md", sourcesOf(filtRes))
	}
}
