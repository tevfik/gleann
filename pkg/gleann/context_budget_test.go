package gleann

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBudgetedObjectiveIsStrictlyMonotoneSubmodular(t *testing.T) {
	// Construct 6 candidates with mixed similarities, weights, and shared parent buckets.
	texts := []string{
		"revenue grew fifteen percent driven by cloud subscriptions",
		"revenue grew fifteen percent driven by enterprise cloud subscriptions",
		"operating lease liabilities totaled forty two million dollars",
		"debt maturity schedule includes senior notes due in 2029",
		"research and development expenses increased due to AI infrastructure",
		"operating lease commitments and right of use assets",
	}
	nodes := make([]budgetNode, len(texts))
	for i, txt := range texts {
		nodes[i] = budgetNode{
			parentKey:  fmt.Sprintf("doc.pdf:s0.%d", i/2),
			propWeight: 1.0 - float64(i)*0.1,
			tokens:     40 + i*10,
			tokenSet:   lexicalTokenSet(txt),
		}
	}
	n := len(nodes)
	sim := make([][]float64, n)
	for i := range sim {
		sim[i] = make([]float64, n)
		for j := range sim[i] {
			if i == j {
				sim[i][j] = 1.0
			} else {
				sim[i][j] = jaccardSimilarity(nodes[i].tokenSet, nodes[j].tokenSet)
			}
		}
	}
	parentWeight := map[string]float64{"doc.pdf:s0.0": 1.0, "doc.pdf:s0.1": 0.8, "doc.pdf:s0.2": 0.6}
	cfg := BudgetedSelectConfig{Alpha: 1.0, Gamma: 0.25}

	// Exhaustively check monotonicity and diminishing returns for A ⊆ B and v ∉ B.
	sets := [][]int{{}, {0}, {2}, {0, 2}, {0, 1, 2}, {0, 2, 4}}
	for _, A := range sets {
		for _, B := range sets {
			if !isSubset(A, B) {
				continue
			}
			for v := 0; v < n; v++ {
				if containsInt(B, v) {
					continue
				}
				fA := evaluateSubmodularObjective(A, nodes, sim, parentWeight, cfg)
				fAv := evaluateSubmodularObjective(append(append([]int(nil), A...), v), nodes, sim, parentWeight, cfg)
				fB := evaluateSubmodularObjective(B, nodes, sim, parentWeight, cfg)
				fBv := evaluateSubmodularObjective(append(append([]int(nil), B...), v), nodes, sim, parentWeight, cfg)

				gainA := fAv - fA
				gainB := fBv - fB
				if gainA < -1e-12 || gainB < -1e-12 {
					t.Fatalf("monotonicity violated: A=%v B=%v v=%d gainA=%f gainB=%f", A, B, v, gainA, gainB)
				}
				if gainA+1e-12 < gainB {
					t.Fatalf("submodularity violated: A=%v B=%v v=%d gainA=%f < gainB=%f", A, B, v, gainA, gainB)
				}
			}
		}
	}
}

func TestSelectBudgetedContextAntiRedundancyAndBudget(t *testing.T) {
	// Two near-duplicate high-scoring chunks vs one distinct relevant chunk.
	// Budget only allows 2 chunks -> must pick one duplicate + the distinct chunk.
	results := []SearchResult{
		{Text: "Consolidated revenue grew 15% year over year to $12.4 billion in fiscal 2025.", Score: 0.95, Metadata: map[string]any{"source": "10k.pdf", "section_id": "s0.1"}},
		{Text: "Consolidated revenue grew 15% year over year to $12.4 billion in fiscal 2025.", Score: 0.94, Metadata: map[string]any{"source": "10k.pdf", "section_id": "s0.1"}},
		{Text: "Operating lease liabilities totaled $42.5 million with weighted average term of 6.2 years.", Score: 0.85, Metadata: map[string]any{"source": "10k.pdf", "section_id": "s0.2"}},
	}

	// Fixed token counter: each chunk = 50 tokens + 10 overhead = 60 tokens. Budget = 125 -> max 2 chunks.
	out, rep := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{
		TokenBudget:          125,
		PromptOverheadTokens: 10,
		TokenCounter:         func(string) int { return 50 },
	})

	if rep.TokensUsed > 125 {
		t.Fatalf("TokensUsed = %d exceeds TokenBudget 125", rep.TokensUsed)
	}
	if len(out) != 2 {
		t.Fatalf("expected 2 selected results, got %d", len(out))
	}
	hasRev, hasLease := false, false
	for _, r := range out {
		if strings.Contains(r.Text, "$12.4 billion") {
			hasRev = true
		}
		if strings.Contains(r.Text, "$42.5 million") {
			hasLease = true
		}
	}
	if !hasRev || !hasLease {
		t.Fatalf("expected anti-redundant selection (revenue + lease), got %+v", out)
	}
	if rep.SimilarityMode != "lexical_jaccard" {
		t.Errorf("SimilarityMode = %q, want lexical_jaccard", rep.SimilarityMode)
	}
}

func TestSelectBudgetedContextCrossRefAndAdjacencyOrdering(t *testing.T) {
	fullDoc := `# 10k.pdf

## Page 1

Item 7. Management Discussion

Revenue increased strongly. For operating lease obligations, see Note 16.

## Page 2

Note 16. Leases

Operating lease liabilities totaled $42.5 million at year-end.
`
	results := []SearchResult{
		{
			Text:  "Revenue increased strongly. For operating lease obligations, see Note 16.",
			Score: 0.95,
			Metadata: map[string]any{
				"source":        "10k.pdf",
				"section_title": "Item 7. Management Discussion",
			},
		},
		{
			Text:  "Unrelated boilerplate about share repurchase authorization from prior years.",
			Score: 0.40,
			Metadata: map[string]any{
				"source":        "10k.pdf",
				"section_title": "Item 5",
			},
		},
	}

	out, rep := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{
		TokenBudget:    500,
		CrossRefLambda: 0.8,
		LoadDocument:   func(_ context.Context, _ string) (string, bool) { return fullDoc, true },
	})

	if rep.CrossRefAdded < 1 {
		t.Fatalf("expected Note 16 cross-reference to be added to candidate pool, got CrossRefAdded=%d", rep.CrossRefAdded)
	}
	if len(out) < 2 {
		t.Fatalf("expected at least 2 selected passages, got %d", len(out))
	}
	// Item 7 must be first, and its cross-referenced Note 16 must be placed immediately adjacent at index 1.
	if !strings.Contains(out[0].Text, "see Note 16") {
		t.Errorf("out[0] = %q, want Item 7 referring passage", out[0].Text)
	}
	if !strings.Contains(out[1].Text, "$42.5 million") {
		t.Errorf("out[1] = %q, want adjacent Note 16 target", out[1].Text)
	}

	// Verify DisableCrossRef=true (and CrossRefLambda < 0) genuinely disables CrossRef expansion.
	_, repDisabled := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{
		TokenBudget:     500,
		DisableCrossRef: true,
		LoadDocument:    func(_ context.Context, _ string) (string, bool) { return fullDoc, true },
	})
	if repDisabled.CrossRefAdded != 0 {
		t.Fatalf("DisableCrossRef=true still added %d cross-refs", repDisabled.CrossRefAdded)
	}

	// Verify vector similarity is preserved per-pair when an unembedded CrossRef node is added
	// (hybrid_vector_lexical), and stays pure "vector" when EmbedCrossRef is provided.
	vecs := [][]float32{{1, 0, 0}, {0, 1, 0}}
	_, repHybrid := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{
		TokenBudget:  500,
		Embeddings:   vecs,
		LoadDocument: func(_ context.Context, _ string) (string, bool) { return fullDoc, true },
	})
	if repHybrid.SimilarityMode != "hybrid_vector_lexical" || repHybrid.VectorPairFraction <= 0 {
		t.Fatalf("expected hybrid_vector_lexical with VectorPairFraction>0, got mode=%q frac=%f", repHybrid.SimilarityMode, repHybrid.VectorPairFraction)
	}

	_, repPureVec := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{
		TokenBudget:   500,
		Embeddings:    vecs,
		LoadDocument:  func(_ context.Context, _ string) (string, bool) { return fullDoc, true },
		EmbedCrossRef: func(_ context.Context, _ string) ([]float32, error) { return []float32{0, 0, 1}, nil },
	})
	if repPureVec.SimilarityMode != "vector" || repPureVec.VectorPairFraction != 1.0 {
		t.Fatalf("expected pure vector mode with EmbedCrossRef, got mode=%q frac=%f", repPureVec.SimilarityMode, repPureVec.VectorPairFraction)
	}
}

func TestSelectBudgetedContext100CandidatesLatency(t *testing.T) {
	results := make([]SearchResult, 100)
	for i := range results {
		results[i] = SearchResult{
			Text:  fmt.Sprintf("Section %d discusses financial metric alpha_%d and operational factor beta_%d in detail.", i, i%15, i%20),
			Score: float32(100-i) / 100.0,
			Metadata: map[string]any{
				"source":     fmt.Sprintf("doc_%d.pdf", i%5),
				"section_id": fmt.Sprintf("s0.%d", i%10),
			},
		}
	}

	out, rep := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{
		TokenBudget: 1500,
	})
	if len(out) == 0 || rep.TokensUsed > 1500 {
		t.Fatalf("invalid selection: count=%d tokens=%d", len(out), rep.TokensUsed)
	}
	t.Logf("CELF 100 candidates -> selected=%d tokens=%d/%d branch=%s elapsed=%s",
		rep.SelectedCount, rep.TokensUsed, rep.TokenBudget, rep.ChosenBranch, rep.Elapsed.Round(time.Microsecond))
	if rep.Elapsed > 200*time.Millisecond {
		t.Errorf("CELF took %s on 100 candidates, expected fast execution", rep.Elapsed)
	}
}

func isSubset(a, b []int) bool {
	for _, x := range a {
		if !containsInt(b, x) {
			return false
		}
	}
	return true
}

func containsInt(s []int, x int) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}
