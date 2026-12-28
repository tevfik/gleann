package gleann

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A document is found by the name of its file, which is also in its vector, after
// updates too; source code is embedded as it is.
func TestDocumentsHaveNames(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	b, _ := newTestBuilder(t, dir, 8)
	emb := &recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: "m"}
	b.embedder = emb
	if err := b.Build(ctx, "n", wornItems("Bills/water.txt", "Bills/power.txt", "main.go")); err != nil {
		t.Fatal(err)
	}
	if err := b.UpdateIndex(ctx, "n", wornItems("Bills/gas_2024-02.txt"), nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"Bills water\namount due 120", "Bills power\namount due 120", "amount due 120", "Bills gas 2024-02 (February Şubat 2024)\namount due 120"}
	if !slices.Equal(emb.texts, want) {
		t.Errorf("embedded %q", emb.texts)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(ctx, "n"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for q, src := range map[string]string{"water bills": "Bills/water.txt", "gas february": "Bills/gas_2024-02.txt"} {
		rs, err := s.SearchBM25(ctx, q, 1)
		if err != nil || len(rs) == 0 || rs[0].Metadata["source"] != src || rs[0].Text != "amount due 120" {
			t.Errorf("%q finds %+v, %v", q, rs, err)
		}
	}
}

// Updates of an index whose vectors were computed without names go on without.
func TestOldIndexStaysWithoutNames(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	b, _ := newTestBuilder(t, dir, 8)
	emb := &recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: "m"}
	b.embedder = emb
	if err := b.Build(ctx, "n", wornItems("water.txt")); err != nil {
		t.Fatal(err)
	}
	if err := UpdateIndexMeta(dir, "n", func(m *IndexMeta) { m.NamesEmbedded = false }); err != nil {
		t.Fatal(err)
	}
	emb.texts = nil
	if err := b.UpdateIndex(ctx, "n", wornItems("power.txt"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Compact(ctx, "n"); err != nil {
		t.Fatal(err)
	}
	if len(emb.texts) == 0 || slices.ContainsFunc(emb.texts, func(s string) bool { return s != "amount due 120" }) {
		t.Errorf("embedded %q", emb.texts)
	}
}

// An index of an older version that cannot be written is searched as it is.
func TestOldReadOnlyIndexStillAnswers(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	b, emb := newTestBuilder(t, dir, 8)
	if err := b.Build(ctx, "n", wornItems("water.txt")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "n", "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`UPDATE meta SET value = 'gleann-tok/1' WHERE key = 'analyzer'`,
		`CREATE TRIGGER no_write BEFORE UPDATE ON meta WHEN new.key = 'analyzer' BEGIN SELECT RAISE(ABORT, 'read-only'); END`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(ctx, "n"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if rs, err := s.SearchBM25(ctx, "amount", 1); err != nil || len(rs) != 1 {
		t.Errorf("%v, %v", rs, err)
	}
	if an, err := s.passages.(*storePassages).st.Meta(ctx, "analyzer"); err != nil || strings.HasSuffix(an, "+names+days") {
		t.Errorf("analyzer %q, %v", an, err)
	}
}

// The reranker reads the name before the text, but the results keep their text.
func TestRerankerReadsNames(t *testing.T) {
	r := &CrossEncoderReranker{config: RerankerConfig{MaxDocChars: 6}}
	res := SearchResult{Text: "amount due", Metadata: map[string]any{"source": "Bills/water.txt"}}
	if got := docText("q", res, r.config.MaxDocChars); got != "Bills water\namount" {
		t.Errorf("document %q", got)
	}
	if got := docText("may 2023", SearchResult{Text: "due 14.05.2023"}, 0); got != "due 14.05.2023 (14 may 2023)" {
		t.Errorf("with a month in the query %q", got)
	}
	res.Metadata["source"] = "main.go"
	if got := docText("q", res, r.config.MaxDocChars); got != "amount" {
		t.Errorf("source code %q", got)
	}
}
