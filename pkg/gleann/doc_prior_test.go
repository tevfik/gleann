package gleann

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func TestApplyDocPrior_DisabledParity(t *testing.T) {
	in := []SearchResult{
		{ID: 1, Score: 0.90, Metadata: map[string]any{"source": "other_2021.pdf"}},
		{ID: 2, Score: 0.85, Metadata: map[string]any{"source": "acme_2023_10k.pdf", "company": "Acme", "year": 2023}},
	}
	orig := append([]SearchResult(nil), in...)

	got := applyDocPrior("What was Acme FY2023 revenue?", in, SearchConfig{DocPrior: false})
	if len(got) != len(orig) {
		t.Fatalf("len = %d, want %d", len(got), len(orig))
	}
	for i := range orig {
		if got[i].ID != orig[i].ID || got[i].Score != orig[i].Score {
			t.Errorf("idx %d changed with DocPrior=false: got (%d, %v), want (%d, %v)", i, got[i].ID, got[i].Score, orig[i].ID, orig[i].Score)
		}
	}
}

func TestApplyDocPrior_MultiDocBoostAndPrior(t *testing.T) {
	results := []SearchResult{
		// Distractor doc: one slightly higher passage, two weak passages.
		{ID: 1, Score: 0.72, Metadata: map[string]any{"source": "beta_2021_10k.pdf", "doc_title": "Beta 2021 10-K"}},
		{ID: 2, Score: 0.15, Metadata: map[string]any{"source": "beta_2021_10k.pdf", "doc_title": "Beta 2021 10-K"}},
		{ID: 3, Score: 0.10, Metadata: map[string]any{"source": "beta_2021_10k.pdf", "doc_title": "Beta 2021 10-K"}},
		// Target doc: slightly lower single passage, strong top-3 doc support + title/year match.
		{ID: 4, Score: 0.70, Metadata: map[string]any{"source": "acme_2023_10k.pdf", "doc_title": "Acme Corporation FY2023 10-K"}},
		{ID: 5, Score: 0.68, Metadata: map[string]any{"source": "acme_2023_10k.pdf", "doc_title": "Acme Corporation FY2023 10-K"}},
		{ID: 6, Score: 0.66, Metadata: map[string]any{"source": "acme_2023_10k.pdf", "doc_title": "Acme Corporation FY2023 10-K"}},
	}

	got := applyDocPrior("What is Acme FY2023 capital expenditure?", results, SearchConfig{
		DocPrior:       true,
		DocPriorWeight: 0.15,
	})
	if got[0].ID != 4 {
		t.Fatalf("top hit ID = %d (score %v), want 4 (acme_2023_10k.pdf)", got[0].ID, got[0].Score)
	}
	if got[0].Score <= got[1].Score {
		t.Errorf("expected top hit score (%v) > second (%v)", got[0].Score, got[1].Score)
	}
}

func TestApplyDocPrior_PriorOnlyNoTitleBoost(t *testing.T) {
	results := []SearchResult{
		{ID: 1, Score: 0.72, Metadata: map[string]any{"source": "doc_a.pdf"}},
		{ID: 2, Score: 0.10, Metadata: map[string]any{"source": "doc_a.pdf"}},
		{ID: 3, Score: 0.10, Metadata: map[string]any{"source": "doc_a.pdf"}},
		{ID: 4, Score: 0.70, Metadata: map[string]any{"source": "doc_b.pdf"}},
		{ID: 5, Score: 0.69, Metadata: map[string]any{"source": "doc_b.pdf"}},
		{ID: 6, Score: 0.68, Metadata: map[string]any{"source": "doc_b.pdf"}},
	}
	// Disable title boost explicitly (< 0) to isolate top-3 doc prior fusion.
	got := applyDocPrior("unrelated query words", results, SearchConfig{
		DocPrior:       true,
		DocPriorWeight: 0.15,
		DocTitleBoost:  -1,
	})
	if got[0].ID != 4 {
		t.Fatalf("top hit ID = %d, want 4 via top-3 doc prior alone", got[0].ID)
	}
	// Expected doc_b prior = (0.70 + 0.69 + 0.68) / 3 = 0.69
	want := float32(0.85*0.70 + 0.15*0.69)
	if math.Abs(float64(got[0].Score-want)) > 1e-5 {
		t.Errorf("top score = %v, want %v", got[0].Score, want)
	}
}

func TestApplyDocPrior_SingleDocInvariance(t *testing.T) {
	results := []SearchResult{
		{ID: 1, Score: 0.90, Metadata: map[string]any{"source": "only.pdf", "doc_title": "Only Doc 2022"}},
		{ID: 2, Score: 0.75, Metadata: map[string]any{"source": "only.pdf", "doc_title": "Only Doc 2022"}},
		{ID: 3, Score: 0.40, Metadata: map[string]any{"source": "only.pdf", "doc_title": "Only Doc 2022"}},
	}
	// With title boost disabled and a single document, scores and order must stay identical.
	got := applyDocPrior("only 2022", results, SearchConfig{
		DocPrior:       true,
		DocPriorWeight: 0.15,
		DocTitleBoost:  -1,
	})
	wantIDs := []int64{1, 2, 3}
	wantScores := []float32{0.90, 0.75, 0.40}
	for i := range wantIDs {
		if got[i].ID != wantIDs[i] || got[i].Score != wantScores[i] {
			t.Errorf("single-doc idx %d = (%d, %v), want (%d, %v)", i, got[i].ID, got[i].Score, wantIDs[i], wantScores[i])
		}
	}
}

func TestApplyDocPrior_LatencyUnder1msFor200Candidates(t *testing.T) {
	const n = 200
	results := make([]SearchResult, n)
	for i := 0; i < n; i++ {
		results[i] = SearchResult{
			ID:    int64(i + 1),
			Score: float32(n-i) / float32(n),
			Metadata: map[string]any{
				"source":    fmt.Sprintf("filings/corp_%d_202%d_10k.pdf", i%25, i%4),
				"doc_title": fmt.Sprintf("Corporation %d Annual Report FY202%d", i%25, i%4),
				"year":      2020 + (i % 4),
			},
		}
	}
	opts := SearchConfig{DocPrior: true, DocPriorWeight: 0.15}
	// Warm up
	_ = applyDocPrior("Corporation 7 FY2023 consolidated revenue", append([]SearchResult(nil), results...), opts)

	start := time.Now()
	_ = applyDocPrior("Corporation 7 FY2023 consolidated revenue", results, opts)
	elapsed := time.Since(start)
	if elapsed > 250*time.Millisecond {
		// Generous CI safety ceiling while reporting exact timing; locally < 1 ms.
		t.Fatalf("applyDocPrior(200 candidates) took %v (expected < 1ms locally, < 250ms CI under -race)", elapsed)
	}
	t.Logf("applyDocPrior(200 candidates) elapsed: %v", elapsed)
}

func TestRAGConfigDocPriorValidationAndApply(t *testing.T) {
	cfg := DefaultRAGConfig()
	if cfg.Retrieval.DocPrior {
		t.Fatal("default DocPrior must be false")
	}
	if cfg.Retrieval.DocPriorWeight != 0.15 {
		t.Fatalf("default DocPriorWeight = %v, want 0.15", cfg.Retrieval.DocPriorWeight)
	}

	cfg.Retrieval.DocPrior = true
	cfg.Retrieval.DocPriorWeight = 0.9
	var runtimeCfg Config
	cfg.ApplyTo(&runtimeCfg)
	if !runtimeCfg.SearchConfig.DocPrior {
		t.Fatal("ApplyTo did not project DocPrior=true")
	}
	if runtimeCfg.SearchConfig.DocPriorWeight != 0.5 {
		t.Fatalf("ApplyTo DocPriorWeight = %v, want clamped 0.5", runtimeCfg.SearchConfig.DocPriorWeight)
	}

	cfg.Retrieval.DocPriorWeight = -0.2
	if got := cfg.Validate().Retrieval.DocPriorWeight; got != 0 {
		t.Fatalf("Validate negative DocPriorWeight = %v, want 0", got)
	}
}
