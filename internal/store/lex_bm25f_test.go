package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

func TestLexBM25F_TitleAndSectionWeightingAndParity(t *testing.T) {
	ctx := context.Background()
	an := analysis.New("en")
	dbPath := filepath.Join(t.TempDir(), "bm25f.db")
	st, err := Open(dbPath, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Doc A mentions "liquid" once in body; Doc B mentions "liquid" in title/section.
	// Note body tokens are identical count/frequency for "catalyst" so BM25F
	// clearly boosts the title/section hit over body-only hits.
	_, err = st.ApplySource(ctx, SourceDelta{
		Source: "notes/body_only.md",
		Passages: []NewPassage{
			{
				Text:          "alpha catalyst report summary catalyst detail",
				Kind:          "prose",
				Meta:          `{"doc_title":"General Memo","section_title":"Overview"}`,
				Tokens:        an.TokenString("alpha catalyst report summary catalyst detail", analysis.KindProse),
				TitleTokens:   an.TokenString("General Memo body only", analysis.KindProse),
				SectionTokens: an.TokenString("Overview", analysis.KindProse),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	idsB, err := st.ApplySource(ctx, SourceDelta{
		Source: "filings/catalyst_2023.md",
		Passages: []NewPassage{
			{
				Text:          "alpha catalyst report summary detail",
				Kind:          "prose",
				Meta:          `{"doc_title":"Catalyst FY2023 10-K","section_title":"Catalyst Liquidity"}`,
				Tokens:        an.TokenString("alpha catalyst report summary detail", analysis.KindProse),
				TitleTokens:   an.TokenString("Catalyst FY2023 10-K catalyst 2023", analysis.KindProse),
				SectionTokens: an.TokenString("Catalyst Liquidity", analysis.KindProse),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Default lex (BM25F=false): Doc A has higher body TF for "catalyst".
	defHits, err := st.Search(ctx, LexQuery{Text: "catalyst", Analyzer: an}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(defHits) != 2 || defHits[0].ID == idsB[0] {
		t.Fatalf("expected default single-column lex to prefer higher body-TF doc A, got %+v", defHits)
	}

	// BM25F=true: Doc B wins strongly due to title=3.0 + section=2.0 weighting.
	bm25fHits, err := st.Search(ctx, LexQuery{Text: "catalyst", Analyzer: an, Options: LexQueryOptions{BM25F: true}}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(bm25fHits) != 2 || bm25fHits[0].ID != idsB[0] {
		t.Fatalf("expected BM25F to rank title/section hit %d first, got %+v", idsB[0], bm25fHits)
	}

	// ScoreIDs with BM25F matches ranking order.
	scores, err := st.ScoreIDs(ctx, LexQuery{Text: "catalyst", Analyzer: an, Options: LexQueryOptions{BM25F: true}}, []int64{defHits[0].ID, idsB[0]})
	if err != nil {
		t.Fatal(err)
	}
	if scores[idsB[0]] <= scores[defHits[0].ID] {
		t.Fatalf("BM25F ScoreIDs: want doc B (%v) > doc A (%v)", scores[idsB[0]], scores[defHits[0].ID])
	}

	// RemoveSource clears lex_bm25f cleanly.
	if _, err := st.RemoveSource(ctx, "filings/catalyst_2023.md"); err != nil {
		t.Fatal(err)
	}
	afterDel, err := st.Search(ctx, LexQuery{Text: "catalyst", Analyzer: an, Options: LexQueryOptions{BM25F: true}}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterDel) != 1 || afterDel[0].ID == idsB[0] {
		t.Fatalf("expected deleted source to vanish from lex_bm25f, got %+v", afterDel)
	}
}

func TestLexBM25F_ReadOnlyFallbackAndRebuildBackfill(t *testing.T) {
	ctx := context.Background()
	an := analysis.New("en")
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	st, err := Open(dbPath, Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.ApplySource(ctx, SourceDelta{
		Source: "filings/acme_2023.pdf",
		Passages: []NewPassage{
			{
				Text:   "consolidated operating income grew strongly",
				Kind:   "prose",
				Meta:   `{"doc_title":"Acme 2023 Annual Report","section_title":"Item 7 Results"}`,
				Tokens: an.TokenString("consolidated operating income grew strongly", analysis.KindProse),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-lex_bm25f database by dropping the table and marker.
	if _, err := st.WriterDB().Exec(`DROP TABLE lex_bm25f`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriterDB().Exec(`DELETE FROM meta WHERE key = 'migration:lex_bm25f'`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Read-only open must NOT migrate and BM25F must fall back gracefully to lex.
	ro, err := OpenReadOnly(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if ro.hasLexBM25F {
		t.Fatal("expected read-only open of pre-lex_bm25f DB to detect table absence")
	}
	hits, err := ro.Search(ctx, LexQuery{Text: "operating income", Analyzer: an, Options: LexQueryOptions{BM25F: true}}, 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("read-only BM25F fallback failed: hits=%+v err=%v", hits, err)
	}
	_ = ro.Close()

	// Read-write open migrates lex_bm25f; empty table still falls back to lex,
	// and Rebuild backfills lex_bm25f from passages + meta JSON.
	rw, err := Open(dbPath, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if !rw.hasLexBM25F {
		t.Fatal("expected RW open to migrate lex_bm25f")
	}
	if hits, err := rw.Search(ctx, LexQuery{Text: "operating income", Analyzer: an, Options: LexQueryOptions{BM25F: true}}, 5); err != nil || len(hits) != 1 {
		t.Fatalf("empty lex_bm25f fallback failed: hits=%+v err=%v", hits, err)
	}
	if err := rw.Rebuild(ctx, an); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := rw.ReaderDB().QueryRow(`SELECT count(*) FROM lex_bm25f`).Scan(&count); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected Rebuild to populate lex_bm25f with 1 row, got %d", count)
	}
	// Title-only query ("acme") now matches via BM25F after Rebuild backfill!
	titleHits, err := rw.Search(ctx, LexQuery{Text: "acme", Analyzer: an, Options: LexQueryOptions{BM25F: true}}, 5)
	if err != nil || len(titleHits) != 1 {
		t.Fatalf("expected BM25F title match after Rebuild, got hits=%+v err=%v", titleHits, err)
	}
}
