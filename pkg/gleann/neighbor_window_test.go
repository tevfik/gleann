package gleann

import (
	"context"
	"strings"
	"testing"
	"time"
)

func buildNeighborFixture(t *testing.T) (*LeannSearcher, string) {
	t.Helper()
	dir := t.TempDir()
	b, emb := newFormat2Builder(t, dir, 8)
	items := []Item{
		{
			Text: "# Report > ## Financials\n\nOpening background line with shared trailing overlap sentence here.",
			Metadata: map[string]any{
				"source":        "report.md",
				"kind":          "docs",
				"section_id":    "s1",
				"section_path":  "Report > Financials",
				"section_title": "Financials",
			},
		},
		{
			Text: "# Report > ## Financials\n\nshared trailing overlap sentence here. Center needle metric value equals forty two million. Ending bridge clause for next chunk.",
			Metadata: map[string]any{
				"source":        "report.md",
				"kind":          "docs",
				"section_id":    "s1",
				"section_path":  "Report > Financials",
				"section_title": "Financials",
			},
		},
		{
			Text: "# Report > ## Financials\n\nEnding bridge clause for next chunk. Concluding note confirms full year guidance.",
			Metadata: map[string]any{
				"source":        "report.md",
				"kind":          "docs",
				"section_id":    "s1",
				"section_path":  "Report > Financials",
				"section_title": "Financials",
			},
		},
		{
			Text: "# Report > ## Risks\n\nDifferent section content that must never bleed into Financials.",
			Metadata: map[string]any{
				"source":        "report.md",
				"kind":          "docs",
				"section_id":    "s2",
				"section_path":  "Report > Risks",
				"section_title": "Risks",
			},
		},
	}
	if err := b.Build(context.Background(), "nb", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(context.Background(), "nb"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func TestNeighborWindow_DisabledParityAndEnabledMerge(t *testing.T) {
	s, _ := buildNeighborFixture(t)
	ctx := context.Background()

	// Disabled (default): exact single chunk only.
	base, err := s.Search(ctx, "Center needle metric value", WithTopK(1), WithHybridAlpha(0.0))
	if err != nil {
		t.Fatal(err)
	}
	if len(base) != 1 {
		t.Fatalf("len(base) = %d, want 1", len(base))
	}
	if strings.Contains(base[0].Text, "Opening background line") || strings.Contains(base[0].Text, "Concluding note confirms") {
		t.Fatalf("disabled neighbor window leaked neighbors: %q", base[0].Text)
	}

	// Enabled radius=1: pulls chunks 0, 1, 2 (same section s1), trims overlap,
	// keeps breadcrumb once, excludes section s2.
	start := time.Now()
	exp, err := s.Search(ctx, "Center needle metric value", WithTopK(1), WithHybridAlpha(0.0), WithNeighborWindow(1))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(exp) != 1 {
		t.Fatalf("len(exp) = %d, want 1", len(exp))
	}
	got := exp[0]
	if !strings.Contains(got.Text, "Opening background line") {
		t.Errorf("missing left neighbor in %q", got.Text)
	}
	if !strings.Contains(got.Text, "Center needle metric value") {
		t.Errorf("missing center chunk in %q", got.Text)
	}
	if !strings.Contains(got.Text, "Concluding note confirms") {
		t.Errorf("missing right neighbor in %q", got.Text)
	}
	if strings.Contains(got.Text, "Different section content") {
		t.Errorf("neighbor window bled across section boundary: %q", got.Text)
	}
	if cnt := strings.Count(got.Text, "# Report > ## Financials"); cnt != 1 {
		t.Errorf("breadcrumb appeared %d times, want 1: %q", cnt, got.Text)
	}
	if cnt := strings.Count(got.Text, "shared trailing overlap sentence here."); cnt != 1 {
		t.Errorf("left overlap repeated %d times, want 1: %q", cnt, got.Text)
	}
	if cnt := strings.Count(got.Text, "Ending bridge clause for next chunk."); cnt != 1 {
		t.Errorf("right overlap repeated %d times, want 1: %q", cnt, got.Text)
	}
	if applied, _ := got.Metadata["neighbor_window_applied"].(bool); !applied {
		t.Errorf("expected neighbor_window_applied=true in metadata: %v", got.Metadata)
	}
	if got.Metadata["neighbor_chunk_min"] != 0 || got.Metadata["neighbor_chunk_max"] != 2 {
		t.Errorf("neighbor range = [%v,%v], want [0,2]", got.Metadata["neighbor_chunk_min"], got.Metadata["neighbor_chunk_max"])
	}
	t.Logf("neighbor window search elapsed: %v", elapsed)
}

func TestNeighborWindow_EdgeChunkNoBleed(t *testing.T) {
	s, _ := buildNeighborFixture(t)
	ctx := context.Background()

	// Chunk 3 is alone in section s2; ±1 must NOT pull chunk 2 from s1.
	rs, err := s.Search(ctx, "Different section content must never bleed", WithTopK(1), WithHybridAlpha(0.0), WithNeighborWindow(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 {
		t.Fatalf("len = %d, want 1", len(rs))
	}
	if strings.Contains(rs[0].Text, "Concluding note confirms") {
		t.Fatalf("edge chunk in s2 pulled neighbor from s1: %q", rs[0].Text)
	}
	if applied, _ := rs[0].Metadata["neighbor_window_applied"].(bool); applied {
		t.Errorf("single-chunk section should not set neighbor_window_applied")
	}
}

func TestExpandDocumentSections_SkipsParentMergeWhenNeighborWindowApplied(t *testing.T) {
	in := []SearchResult{
		{
			Text: "focused neighbor text",
			Metadata: map[string]any{
				"source":                  "doc.md",
				"section_id":              "s1",
				"neighbor_window_applied": true,
			},
		},
	}
	out := ExpandDocumentSections(context.Background(), in, SectionExpandConfig{
		DisableCrossRef: true,
		LoadDocument: func(context.Context, string) (string, bool) {
			return "# Title\n\n## Section\n\nMuch larger full section text.", true
		},
	})
	if len(out) != 1 || out[0].Text != "focused neighbor text" {
		t.Fatalf("expected parent merge to be skipped for neighbor window result, got %+v", out)
	}
}

func TestRAGConfigNeighborWindowValidationAndApply(t *testing.T) {
	cfg := DefaultRAGConfig()
	if cfg.Retrieval.NeighborWindow != 0 {
		t.Fatalf("default NeighborWindow = %d, want 0", cfg.Retrieval.NeighborWindow)
	}
	cfg.Retrieval.NeighborWindow = 9
	var rt Config
	cfg.ApplyTo(&rt)
	if rt.SearchConfig.NeighborWindow != 3 {
		t.Fatalf("ApplyTo clamped NeighborWindow = %d, want 3", rt.SearchConfig.NeighborWindow)
	}
	cfg.Retrieval.NeighborWindow = -2
	if got := cfg.Validate().Retrieval.NeighborWindow; got != 0 {
		t.Fatalf("Validate negative NeighborWindow = %d, want 0", got)
	}
}
