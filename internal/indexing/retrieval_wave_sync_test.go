package indexing

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestEnrichDocContext_PersistsAcrossSyncAndRebuild(t *testing.T) {
	ctx := context.Background()
	docsDir := t.TempDir()
	indexDir := t.TempDir()

	writeFile := func(name, content string) {
		t.Helper()
		full := filepath.Join(docsDir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("acme_2023_10k.md", "# Item 7\n\n## Results of Operations\n\nConsolidated Revenue\n(in millions)\n\n| Metric | FY2023 |\n| --- | --- |\n| Sales | 450 |\n")
	writeFile("beta_2022_10k.md", "# Item 7\n\n## Results of Operations\n\nOperating expenses totaled 120 million in FY2022.\n")

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = indexDir
	cfg.Backend = "hnsw"
	cfg.EmbeddingModel = "bow-test"
	cfg.ChunkConfig.ChunkSize = 256
	cfg.ChunkConfig.ChunkOverlap = 16
	cfg.ChunkConfig.EnrichDocContext = true

	emb := bowComputer{model: cfg.EmbeddingModel}
	opts := Options{
		Config:    cfg,
		Embedder:  emb,
		NoPlugins: true,
	}

	// 1. Initial build
	if _, err := Build(ctx, BuildOptions{Options: opts, Name: "enrich-sync", DocsDir: docsDir}); err != nil {
		t.Fatalf("Build: %v", err)
	}

	checkPassages := func(label string, wantSubstr map[string]string, absent []string) {
		t.Helper()
		ps, err := gleann.OpenPassageStore(filepath.Join(indexDir, "enrich-sync", "enrich-sync"), true)
		if err != nil {
			t.Fatal(err)
		}
		if err := ps.Load(); err != nil {
			t.Fatal(err)
		}
		defer ps.Close()
		all := ps.All()
		bySource := make(map[string]string)
		for _, p := range all {
			src, _ := p.Metadata["source"].(string)
			bySource[src] += "\n" + p.Text
		}
		for src, sub := range wantSubstr {
			txt, ok := bySource[src]
			if !ok {
				t.Errorf("%s: missing source %q (have %v)", label, src, bySource)
				continue
			}
			if !strings.Contains(txt, sub) {
				t.Errorf("%s: source %q missing %q in %q", label, src, sub, txt)
			}
		}
		for _, src := range absent {
			if _, ok := bySource[src]; ok {
				t.Errorf("%s: deleted source %q still present", label, src)
			}
		}
	}

	checkPassages("after build", map[string]string{
		"acme_2023_10k.md": "[Doc: acme 2023 10k]",
		"beta_2022_10k.md": "[Doc: beta 2022 10k]",
	}, nil)
	checkPassages("after build table", map[string]string{
		"acme_2023_10k.md": "in millions",
	}, nil)

	// 2. Modify acme, add gamma, delete beta -> incremental Sync
	writeFile("acme_2023_10k.md", "# Item 7\n\n## Results of Operations\n\nUpdated Revenue Table\n(in millions)\n\n| Metric | FY2023 |\n| --- | --- |\n| Sales | 495 |\n")
	writeFile("gamma_2024_10k.md", "# Item 7\n\n## Results of Operations\n\nGamma segment earnings reached 88 million.\n")
	if err := os.Remove(filepath.Join(docsDir, "beta_2022_10k.md")); err != nil {
		t.Fatal(err)
	}

	if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "enrich-sync", DocsDir: docsDir}); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	checkPassages("after sync", map[string]string{
		"acme_2023_10k.md":  "[Doc: acme 2023 10k]",
		"gamma_2024_10k.md": "[Doc: gamma 2024 10k]",
	}, []string{"beta_2022_10k.md"})
	checkPassages("after sync table", map[string]string{
		"acme_2023_10k.md": "495",
	}, nil)

	// 3. Full rebuild preserves doc/table enrichment identically.
	if _, err := Build(ctx, BuildOptions{Options: opts, Name: "enrich-sync", DocsDir: docsDir}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	checkPassages("after rebuild", map[string]string{
		"acme_2023_10k.md":  "[Doc: acme 2023 10k]",
		"gamma_2024_10k.md": "[Doc: gamma 2024 10k]",
	}, []string{"beta_2022_10k.md"})
}

func TestBM25F_PersistsAcrossSyncRebuildAndLegacyFormat2Compat(t *testing.T) {
	ctx := context.Background()
	docsDir := t.TempDir()
	indexDir := t.TempDir()

	writeFile := func(name, content string) {
		t.Helper()
		full := filepath.Join(docsDir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("notes/general_memo.md", "# Overview\n\nalpha catalyst summary catalyst detail records for review ok\n")
	writeFile("filings/catalyst_2023.md", "# Catalyst Liquidity\n\nalpha catalyst summary notes and figures for review complete\n")

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = indexDir
	cfg.Backend = "hnsw"
	cfg.EmbeddingModel = "bow-test"
	cfg.ChunkConfig.ChunkSize = 256
	cfg.ChunkConfig.ChunkOverlap = 0

	emb := bowComputer{model: cfg.EmbeddingModel}
	opts := Options{Config: cfg, Embedder: emb, NoPlugins: true}

	if _, err := Build(ctx, BuildOptions{Options: opts, Name: "bm25f-sync", DocsDir: docsDir}); err != nil {
		t.Fatalf("Build: %v", err)
	}

	dbPath := filepath.Join(indexDir, "bm25f-sync", "bm25f-sync.db")
	checkRowParity := func(label string) {
		t.Helper()
		st, err := store.OpenReadOnly(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		var pCount, bCount int
		if err := st.ReaderDB().QueryRow(`SELECT count(*) FROM passages`).Scan(&pCount); err != nil {
			t.Fatal(err)
		}
		if err := st.ReaderDB().QueryRow(`SELECT count(*) FROM lex_bm25f`).Scan(&bCount); err != nil {
			t.Fatal(err)
		}
		if pCount != bCount {
			t.Fatalf("%s: passages=%d vs lex_bm25f=%d", label, pCount, bCount)
		}
	}
	checkRowParity("after build")

	// Incremental sync: update memo, add aurora, delete catalyst_2023.
	writeFile("notes/general_memo.md", "# Overview\n\nupdated general memo text mentioning catalyst once\n")
	writeFile("filings/aurora_2024.md", "# Aurora Capital\n\naurora annual revenue guidance and debt summary\n")
	if err := os.Remove(filepath.Join(docsDir, "filings", "catalyst_2023.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "bm25f-sync", DocsDir: docsDir}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	checkRowParity("after sync")

	// Search via BM25F: deleted catalyst_2023 must be gone, aurora_2024 found.
	searchWithBM25F := func(query string, bm25f bool) []gleann.SearchResult {
		t.Helper()
		s := gleann.NewSearcher(cfg, emb)
		if err := s.Load(ctx, "bm25f-sync"); err != nil {
			t.Fatalf("Load: %v", err)
		}
		defer s.Close()
		res, err := s.Search(ctx, query, gleann.WithTopK(5), gleann.WithHybridAlpha(0), gleann.WithBM25F(bm25f))
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		return res
	}
	resCat := searchWithBM25F("catalyst", true)
	for _, r := range resCat {
		if r.Metadata["source"] == "filings/catalyst_2023.md" {
			t.Fatalf("deleted source still returned by BM25F: %+v", resCat)
		}
	}
	resAur := searchWithBM25F("aurora", true)
	if len(resAur) == 0 || resAur[0].Metadata["source"] != "filings/aurora_2024.md" {
		t.Fatalf("added source not ranked first by BM25F: %+v", resAur)
	}

	// Simulate a legacy format-2 DB predating lex_bm25f.
	stRW, err := store.Open(dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stRW.WriterDB().Exec(`DROP TABLE lex_bm25f`); err != nil {
		t.Fatal(err)
	}
	if _, err := stRW.WriterDB().Exec(`DELETE FROM meta WHERE key = 'migration:lex_bm25f'`); err != nil {
		t.Fatal(err)
	}
	_ = stRW.Close()

	// Searcher must load cleanly and fall back to lex when BM25F=true on legacy DB.
	legacyRes := searchWithBM25F("aurora", true)
	if len(legacyRes) == 0 || legacyRes[0].Metadata["source"] != "filings/aurora_2024.md" {
		t.Fatalf("legacy format-2 BM25F fallback failed: %+v", legacyRes)
	}

	// Re-open RW migrates lex_bm25f; Rebuild backfills all passages cleanly.
	stMig, err := store.Open(dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := stMig.Rebuild(ctx, analysis.New("en")); err != nil {
		t.Fatal(err)
	}
	_ = stMig.Close()
	checkRowParity("after migration + rebuild")
}
