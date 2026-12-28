package gleann

import (
	"context"
	"math"
	"testing"
)

func TestNormalizeAndValidateFusionMode(t *testing.T) {
	cases := []struct {
		in    string
		norm  string
		valid bool
	}{
		{"", "rrf", true},
		{"rrf", "rrf", true},
		{" RRF ", "rrf", true},
		{"convex", "convex", true},
		{"CONVEX", "convex", true},
		{"cc", "convex", true},
		{"CC", "convex", true},
		{"unknown", "unknown", false},
	}
	for _, tc := range cases {
		if got := NormalizeFusionMode(tc.in); got != tc.norm {
			t.Errorf("NormalizeFusionMode(%q) = %q, want %q", tc.in, got, tc.norm)
		}
		if got := IsValidFusionMode(tc.in); got != tc.valid {
			t.Errorf("IsValidFusionMode(%q) = %v, want %v", tc.in, got, tc.valid)
		}
	}
}

func TestEffectiveHybridAlpha(t *testing.T) {
	cases := []struct {
		name     string
		query    string
		alpha    float32
		adaptive bool
		want     float32
	}{
		{"identifier capped without adaptive", "LeannSearcher", 0.7, false, 0.45},
		{"disabled keeps alpha", "What was revenue in FY2023?", 0.7, false, 0.7},
		{"pure lexical untouched", "LeannSearcher", 0.0, true, 0.0},
		{"pure vector untouched", "LeannSearcher", 1.0, true, 1.0},
		{"identifier capped at 0.45", "LeannSearcher", 0.7, true, 0.45},
		{"identifier below cap unchanged", "LeannSearcher", 0.3, true, 0.3},
		{"year query capped at 0.55", "What was revenue in FY2023?", 0.7, true, 0.55},
		{"currency query capped at 0.55", "Operating margin $120 million", 0.7, true, 0.55},
		{"percent query capped at 0.55", "Did gross margin exceed 40%?", 0.7, true, 0.55},
		{"item ref capped at 0.55", "Summarize Item 7 liquidity discussion", 0.7, true, 0.55},
		{"note ref capped at 0.55", "Check Note 12 debt covenants", 0.7, true, 0.55},
		{"quoted phrase capped at 0.55", `Where is "free cash flow" defined?`, 0.7, true, 0.55},
		{"acronyms capped at 0.55", "Compare EBITDA and GAAP results", 0.7, true, 0.55},
		{"plain natural language unchanged", "how does the cache handle eviction", 0.7, true, 0.7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := effectiveHybridAlpha(tc.query, tc.alpha, tc.adaptive)
			if math.Abs(float64(got-tc.want)) > 1e-6 {
				t.Errorf("effectiveHybridAlpha(%q, %v, %v) = %v, want %v", tc.query, tc.alpha, tc.adaptive, got, tc.want)
			}
		})
	}
}

func TestFuseHybridScores_RRFParity(t *testing.T) {
	vecIDs := []int64{10, 20, 30}
	rawDist := map[int64]float32{10: 0.1, 20: 0.4, 30: 0.9}
	bm25IDs := []int64{20, 40, 10}
	bm25Raw := map[int64]float32{20: 9.0, 40: 4.0, 10: 1.0}
	fallback := map[int64]float32{10: 0.89, 20: 0.56, 30: 0.0}
	const alpha float32 = 0.7

	gotDefault := fuseHybridScores("", alpha, vecIDs, rawDist, bm25IDs, bm25Raw, fallback)
	gotRRF := fuseHybridScores("rrf", alpha, vecIDs, rawDist, bm25IDs, bm25Raw, fallback)

	// Hand-computed normalized RRF (k=60): maxRRF = 1/61.
	maxRRF := float32(1.0 / 61.0)
	want := map[int64]float32{
		10: (alpha/61.0 + (1-alpha)/63.0) / maxRRF,
		20: (alpha/62.0 + (1-alpha)/61.0) / maxRRF,
		30: (alpha / 63.0) / maxRRF,
		40: ((1 - alpha) / 62.0) / maxRRF,
	}
	for id, w := range want {
		if math.Abs(float64(gotDefault[id]-w)) > 1e-6 {
			t.Errorf("default RRF[%d] = %v, want %v", id, gotDefault[id], w)
		}
		if gotDefault[id] != gotRRF[id] {
			t.Errorf("default vs explicit rrf mismatch for id %d: %v vs %v", id, gotDefault[id], gotRRF[id])
		}
	}
}

func TestFuseHybridScores_ConvexPreservesMargins(t *testing.T) {
	// ID 10 is rank 1 in both legs? Here ID 10 dominates vector strongly while
	// ID 20 dominates BM25 by a large score margin over ID 10.
	vecIDs := []int64{10, 20, 30}
	rawDist := map[int64]float32{10: 0.05, 20: 0.06, 30: 1.00}
	bm25IDs := []int64{20, 10}
	bm25Raw := map[int64]float32{20: 10.0, 10: 1.0}
	fallback := map[int64]float32{10: 0.95, 20: 0.94, 30: 0.0}
	const alpha float32 = 0.7

	rrf := fuseHybridScores("rrf", alpha, vecIDs, rawDist, bm25IDs, bm25Raw, fallback)
	cc := fuseHybridScores("convex", alpha, vecIDs, rawDist, bm25IDs, bm25Raw, fallback)

	// Under RRF (k=60), rank 1 vs rank 2 ignores the tiny vector gap (0.05 vs 0.06)
	// and huge BM25 gap (10.0 vs 1.0), so ID 10 still wins at alpha=0.7.
	if rrf[10] <= rrf[20] {
		t.Fatalf("expected RRF to favor vector rank-1 id 10 (%v) over id 20 (%v)", rrf[10], rrf[20])
	}
	// Under convex combination, score margins are preserved so ID 20 overtakes ID 10.
	if cc[20] <= cc[10] {
		t.Fatalf("expected convex fusion to preserve BM25 margin and rank id 20 (%v) above id 10 (%v)", cc[20], cc[10])
	}
	// Worst dense-only hit keeps positive floor (0.05 * alpha = 0.035).
	want30 := alpha * float32(0.05)
	if math.Abs(float64(cc[30]-want30)) > 1e-6 {
		t.Errorf("convex[30] = %v, want %v", cc[30], want30)
	}
}

func TestSearchConvexAndAdaptiveAlpha_EndToEnd(t *testing.T) {
	dir := t.TempDir()
	b, emb := newFormat2Builder(t, dir, 8)
	// Keep all three passages the same byte length because testEmbedder encodes
	// only len(text); equal lengths yield equal dense distances so fusion is
	// decided cleanly by the lexical leg.
	items := []Item{
		{Text: "acme corporation fy2023 consolidated revenue 45 billion cash", Metadata: map[string]any{"source": "acme_2023.pdf", "kind": "docs", "year": 2023}},
		{Text: "beta corporation fy2021 operating expenses summary notes ok.", Metadata: map[string]any{"source": "beta_2021.pdf", "kind": "docs", "year": 2021}},
		{Text: "general accounting policy overview for annual filing records", Metadata: map[string]any{"source": "policy_01.pdf", "kind": "docs", "year": 2022}},
	}
	if err := b.Build(context.Background(), "fusionmix", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(context.Background(), "fusionmix"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ctx := context.Background()
	// Unfiltered path
	rs, err := s.Search(ctx, "acme FY2023 revenue", WithTopK(3), WithHybridAlpha(0.7), WithFusion("convex"), WithAdaptiveAlpha(true))
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) == 0 || rs[0].Metadata["source"] != "acme_2023.pdf" {
		t.Fatalf("unfiltered convex+adaptive top = %v, want acme_2023.pdf", sourcesOf(rs))
	}

	// Pre-selected (metadata filter) path
	filters := []MetadataFilter{{Field: "kind", Operator: "eq", Value: "docs"}}
	rsFilt, err := s.Search(ctx, "acme FY2023 revenue", WithTopK(3), WithHybridAlpha(0.7), WithFusion("cc"), WithAdaptiveAlpha(true), WithMetadataFilter(filters...))
	if err != nil {
		t.Fatal(err)
	}
	if len(rsFilt) == 0 || rsFilt[0].Metadata["source"] != "acme_2023.pdf" {
		t.Fatalf("filtered convex+adaptive top = %v, want acme_2023.pdf", sourcesOf(rsFilt))
	}
}

func TestRAGConfigFusionValidationAndApply(t *testing.T) {
	cfg := DefaultRAGConfig()
	if cfg.Retrieval.Fusion != "rrf" {
		t.Fatalf("default Fusion = %q, want rrf", cfg.Retrieval.Fusion)
	}
	if cfg.Retrieval.AdaptiveAlpha {
		t.Fatal("default AdaptiveAlpha must be false")
	}

	cfg.Retrieval.Fusion = "cc"
	cfg.Retrieval.AdaptiveAlpha = true
	var runtimeCfg Config
	cfg.ApplyTo(&runtimeCfg)
	if runtimeCfg.SearchConfig.Fusion != "convex" {
		t.Fatalf("ApplyTo Fusion = %q, want convex", runtimeCfg.SearchConfig.Fusion)
	}
	if !runtimeCfg.SearchConfig.AdaptiveAlpha {
		t.Fatal("ApplyTo did not project AdaptiveAlpha=true")
	}

	cfg.Retrieval.Fusion = "invalid"
	if got := cfg.Validate().Retrieval.Fusion; got != "rrf" {
		t.Fatalf("Validate invalid Fusion = %q, want rrf", got)
	}
}
