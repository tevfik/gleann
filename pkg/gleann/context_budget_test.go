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
	// It takes 2 to 7 ms. One run can be held up by whatever else the machine
	// does, so only a selection that is slow every time fails.
	fastest := rep.Elapsed
	for range 4 {
		if fastest <= 200*time.Millisecond {
			break
		}
		_, again := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{TokenBudget: 1500})
		fastest = min(fastest, again.Elapsed)
	}
	if fastest > 200*time.Millisecond {
		t.Errorf("CELF took %s on 100 candidates at best, expected fast execution", fastest)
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

func TestSelectBudgetedContextCELFVsBruteForceAndAblations(t *testing.T) {
	// 10 items with varying token costs and overlapping topics -> brute-force all 2^10 subsets
	// and verify CELF satisfies the exact CEF Theorem 3 bound: f(S_CELF) >= 0.5*(1 - 1/e) * f(S_OPT).
	texts := []string{
		"cloud revenue growth enterprise subscription",
		"cloud revenue growth enterprise margin",
		"operating lease liabilities maturity schedule",
		"debt refinancing senior notes 2029",
		"research development AI infrastructure spend",
		"gross margin expansion software licensing",
		"foreign currency hedging derivative risk",
		"goodwill impairment testing segment allocation",
		"free cash flow capital expenditure guidance",
		"stock repurchase authorization dividend policy",
	}
	costs := []int{45, 50, 70, 60, 80, 40, 55, 65, 50, 45}
	results := make([]SearchResult, len(texts))
	for i, txt := range texts {
		results[i] = SearchResult{
			Text:  txt,
			Score: float32(10-i) / 10.0,
			Metadata: map[string]any{
				"source":     "10k.pdf",
				"section_id": fmt.Sprintf("s0.%d", i/3),
			},
		}
	}
	costOf := make(map[string]int, len(texts))
	for i, txt := range texts {
		costOf[txt] = costs[i]
	}

	budget := 180
	overhead := 10
	cfg := BudgetedSelectConfig{
		TokenBudget:          budget,
		PromptOverheadTokens: overhead,
		Alpha:                1.0,
		Gamma:                0.2,
		DisableCrossRef:      true,
		TokenCounter:         func(s string) int { return costOf[s] },
	}
	out, rep := SelectBudgetedContext(context.Background(), results, cfg)
	if rep.TokensUsed > budget {
		t.Fatalf("TokensUsed %d > budget %d", rep.TokensUsed, budget)
	}
	for _, r := range out {
		if _, ok := r.Metadata["budget_tokens"]; !ok {
			t.Errorf("missing budget_tokens metadata on selected result")
		}
	}

	// Build identical node/sim structures for exact brute-force OPT over 2^10 subsets.
	nodes := make([]budgetNode, len(texts))
	for i, r := range results {
		w := float64(r.Score) / 1.0
		nodes[i] = budgetNode{
			parentKey:  parentBucketKey("10k.pdf", fmt.Sprintf("s0.%d", i/3)),
			propWeight: w,
			tokens:     costs[i] + overhead,
			tokenSet:   lexicalTokenSet(r.Text),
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
	pw := map[string]float64{}
	for _, nd := range nodes {
		if nd.propWeight > pw[nd.parentKey] {
			pw[nd.parentKey] = nd.propWeight
		}
	}

	optVal := 0.0
	for mask := 1; mask < (1 << n); mask++ {
		var subset []int
		toks := 0
		for i := 0; i < n; i++ {
			if mask&(1<<i) != 0 {
				toks += nodes[i].tokens
				subset = append(subset, i)
			}
		}
		if toks > budget {
			continue
		}
		if v := evaluateSubmodularObjective(subset, nodes, sim, pw, cfg); v > optVal {
			optVal = v
		}
	}

	// Theorem 3 bound: 0.5 * (1 - 1/e) ≈ 0.31606
	minGuaranteed := 0.31606 * optVal
	if rep.ObjectiveValue+1e-9 < minGuaranteed {
		t.Fatalf("CELF objective %.4f below Theorem 3 bound %.4f (OPT=%.4f)", rep.ObjectiveValue, minGuaranteed, optVal)
	}
	t.Logf("CELF=%.4f vs BruteForce OPT=%.4f (ratio=%.1f%%, branch=%s)",
		rep.ObjectiveValue, optVal, (rep.ObjectiveValue/optVal)*100.0, rep.ChosenBranch)

	// Ablation switches: G2a (Gamma=0, DisableCrossRef=true) vs G2b (Gamma=0.2, DisableCrossRef=true).
	_, repG2a := SelectBudgetedContext(context.Background(), results, BudgetedSelectConfig{
		TokenBudget:          budget,
		PromptOverheadTokens: overhead,
		Alpha:                1.0,
		Gamma:                0.0,
		CrossRefLambda:       -1,
		MaxCrossRefHops:      -1,
		TokenCounter:         func(s string) int { return costOf[s] },
	})
	if repG2a.CrossRefAdded != 0 || repG2a.ObjectiveValue >= rep.ObjectiveValue {
		t.Errorf("G2a (Gamma=0) should have strictly lower objective than G2b (Gamma=0.2): G2a=%.4f G2b=%.4f", repG2a.ObjectiveValue, rep.ObjectiveValue)
	}
}

func TestParentBucketKeyGroupsSubsectionsUnderTopLevelSection(t *testing.T) {
	cases := []struct {
		src, secID, want string
	}{
		{"10k.pdf", "s0", "10k.pdf:s0"},
		{"10k.pdf", "s0.1", "10k.pdf:s0.1"},
		{"10k.pdf", "s0.2", "10k.pdf:s0.2"},
		{"10k.pdf", "s0.2.0", "10k.pdf:s0.2"},
		{"10k.pdf", "s0.2.3.1", "10k.pdf:s0.2"},
		{"10k.pdf", "", "10k.pdf"},
		{"", "s0.1", ""},
	}
	for _, tc := range cases {
		if got := parentBucketKey(tc.src, tc.secID); got != tc.want {
			t.Errorf("parentBucketKey(%q, %q) = %q, want %q", tc.src, tc.secID, got, tc.want)
		}
	}
}

func TestChatPrepareContextForwardsPreserveTopMAndDisableCrossRef(t *testing.T) {
	// Construct a tight budget where top-1 is huge (cost 90) and two medium items
	// (cost 45 each) have higher combined density than top-1 alone.
	// With PreserveTopM=1, top-1 is forced in; with PreserveTopM=0, CELF is free
	// to pick the two denser items instead.
	bigTop := strings.Repeat("alpha ", 65) // ~85-90 tokens
	medA := strings.Repeat("beta ", 28)    // ~37 tokens
	medB := strings.Repeat("gamma ", 28)   // ~37 tokens

	results := []SearchResult{
		{Text: bigTop, Score: 0.99, Metadata: map[string]any{"source": "a.pdf", "section_id": "s0.1"}},
		{Text: medA, Score: 0.90, Metadata: map[string]any{"source": "b.pdf", "section_id": "s0.1"}},
		{Text: medB, Score: 0.88, Metadata: map[string]any{"source": "c.pdf", "section_id": "s0.1"}},
	}

	cfgKeep := DefaultChatConfig()
	cfgKeep.ContextBudget = 120
	cfgKeep.PreserveTopM = 1
	chatKeep := NewChat(nil, cfgKeep)
	outKeep := chatKeep.prepareContextResults(context.Background(), results)
	if len(outKeep) == 0 || outKeep[0].Text != bigTop {
		t.Fatalf("PreserveTopM=1 should force top-1 into selection, got %d items", len(outKeep))
	}

	cfgFree := DefaultChatConfig()
	cfgFree.ContextBudget = 120
	cfgFree.PreserveTopM = 0
	chatFree := NewChat(nil, cfgFree)
	outFree := chatFree.prepareContextResults(context.Background(), results)
	if len(outFree) != 2 {
		t.Fatalf("PreserveTopM=0 should allow CELF to select both medium items (2), got %d", len(outFree))
	}
	for _, r := range outFree {
		if r.Text == bigTop {
			t.Errorf("PreserveTopM=0 unexpectedly forced bigTop into tight budget")
		}
	}

	// Verify DisableCrossRef is honored in CELF mode too.
	cfgNoXRef := DefaultChatConfig()
	cfgNoXRef.ContextBudget = 500
	cfgNoXRef.DisableCrossRef = true
	chatNoXRef := NewChat(nil, cfgNoXRef)
	_ = chatNoXRef.prepareContextResults(context.Background(), []SearchResult{
		{Text: "For lease obligations see Note 16.", Score: 0.95, Metadata: map[string]any{"source": "10k.pdf", "section_id": "s0.1"}},
	})
	if rep := chatNoXRef.LastBudgetReport(); rep == nil || rep.CrossRefAdded != 0 {
		t.Fatalf("DisableCrossRef=true should produce CrossRefAdded=0, got %+v", rep)
	}
}
