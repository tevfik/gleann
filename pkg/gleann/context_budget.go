package gleann

import (
	"container/heap"
	"context"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

// BudgetedSelectConfig configures strictly monotone submodular budgeted context
// selection (CELF-knapsack, Leskovec et al. 2007) over retrieved passages and
// their document graph (parent sections + multi-hop cross-references).
type BudgetedSelectConfig struct {
	// TokenBudget is the maximum total tokens allowed in the selected context
	// (including per-item prompt framing overhead). Default: 4000.
	TokenBudget int

	// PromptOverheadTokens is the fixed framing overhead charged per selected
	// passage (e.g. "[1] [source]\n...\n\n"). Default: 16.
	PromptOverheadTokens int

	// Alpha weights the Facility Location term (relevance + anti-redundancy).
	// Must be >= 0. Default: 1.0.
	Alpha float64

	// Gamma weights the concave Hierarchical Coverage term log(1 + |S ∩ children(p)|).
	// Must be >= 0. Default: 0.15.
	Gamma float64

	// CrossRefLambda is the static relevance propagation factor from a referring
	// node to its cross-referenced target(s) prior to optimization. Keeping
	// weights static preserves strict monotone submodularity. Default: 0.5.
	// Set DisableCrossRef=true (or CrossRefLambda < 0) to disable CrossRef.
	CrossRefLambda float64

	// DisableCrossRef explicitly turns off cross-reference candidate expansion
	// and weight propagation (for component-isolated ablations).
	DisableCrossRef bool

	// CrossRefDecay is the per-hop geometric decay η ∈ (0, 1] for multi-hop
	// cross-reference weight propagation. Default: 0.6.
	CrossRefDecay float64

	// MaxCrossRefHops limits multi-hop cross-reference expansion (cycle-guarded).
	// Default: 2. Set DisableCrossRef=true (or MaxCrossRefHops < 0) to disable.
	MaxCrossRefHops int

	// IndexDir / IndexNames / IndexDirs locate stored extracted documents when
	// resolving cross-referenced sections.
	IndexDir   string
	IndexNames []string
	IndexDirs  map[string]string

	// LoadDocument optionally overrides document loading (for tests).
	LoadDocument func(ctx context.Context, source string) (string, bool)

	// TokenCounter optionally provides an exact model tokenizer for cost c(v).
	// When nil, a calibrated token estimator is used.
	TokenCounter func(text string) int

	// Embeddings optionally supplies pre-computed L2-normalized vectors per
	// candidate index (matching input results order) for cosine similarity.
	// Pairs where both nodes have vectors use cosine similarity; pairs missing
	// a vector fall back to lexical Jaccard per-pair (never downgrading pairs
	// that already have vectors).
	Embeddings [][]float32

	// EmbedCrossRef optionally computes an embedding vector for newly added
	// CrossRef section candidates so the entire similarity matrix stays in
	// pure vector mode.
	EmbedCrossRef func(ctx context.Context, text string) ([]float32, error)

	// PreserveTopM reserves the top-M base results by score before CELF runs,
	// so relevance-maximizing diversity selection cannot drop the strongest
	// evidence to save tokens. Default 0 = pure CELF (legacy behaviour).
	PreserveTopM int
}

func (c BudgetedSelectConfig) withDefaults() BudgetedSelectConfig {
	if c.TokenBudget <= 0 {
		c.TokenBudget = 4000
	}
	if c.PromptOverheadTokens <= 0 {
		c.PromptOverheadTokens = 16
	}
	if c.Alpha == 0 && c.Gamma == 0 {
		c.Alpha = 1.0
		c.Gamma = 0.15
	}
	if c.Alpha < 0 {
		c.Alpha = 0
	}
	if c.Gamma < 0 {
		c.Gamma = 0
	}
	if c.DisableCrossRef || c.CrossRefLambda < 0 || c.MaxCrossRefHops < 0 {
		c.DisableCrossRef = true
		c.CrossRefLambda = 0
		c.MaxCrossRefHops = 0
	} else {
		if c.CrossRefLambda == 0 {
			c.CrossRefLambda = 0.5
		}
		if c.MaxCrossRefHops == 0 {
			c.MaxCrossRefHops = 2
		}
	}
	if c.CrossRefDecay <= 0 || c.CrossRefDecay > 1 {
		c.CrossRefDecay = 0.6
	}
	return c
}

// BudgetedSelectReport summarizes the execution of SelectBudgetedContext for
// experiment telemetry and ablations.
type BudgetedSelectReport struct {
	CandidateCount     int           `json:"candidate_count"`
	SelectedCount      int           `json:"selected_count"`
	TokensUsed         int           `json:"tokens_used"`
	TokenBudget        int           `json:"token_budget"`
	ObjectiveValue     float64       `json:"objective_value"`
	ChosenBranch       string        `json:"chosen_branch"`        // "unit" or "density"
	SimilarityMode     string        `json:"similarity_mode"`      // "vector", "hybrid_vector_lexical", or "lexical_jaccard"
	VectorPairFraction float64       `json:"vector_pair_fraction"` // fraction of off-diagonal pairs scored by vector cosine
	CrossRefAdded      int           `json:"crossref_added"`
	Elapsed            time.Duration `json:"elapsed"`
}

type budgetNode struct {
	result     SearchResult
	source     string
	sectionID  string
	parentKey  string // source + ":" + top-level parent section
	baseWeight float64
	propWeight float64 // static query-propagated weight w_q^prop(v) >= 0
	tokens     int
	vector     []float32
	tokenSet   map[string]struct{}
	xrefOut    []int // indices of cross-referenced target nodes in candidates
	isCrossRef bool
}

// SelectBudgetedContext selects a non-redundant, cross-reference-aware subset
// of passages under a strict token budget B using CELF-knapsack maximization
// of a strictly monotone submodular objective (Leskovec et al. 2007, Theorem 1:
// >= (1/2)(1 - 1/e) approximation guarantee).
func SelectBudgetedContext(ctx context.Context, results []SearchResult, cfg BudgetedSelectConfig) ([]SearchResult, BudgetedSelectReport) {
	start := time.Now()
	cfg = cfg.withDefaults()
	rep := BudgetedSelectReport{TokenBudget: cfg.TokenBudget}
	if len(results) == 0 {
		rep.Elapsed = time.Since(start)
		return results, rep
	}

	countTokens := cfg.TokenCounter
	if countTokens == nil {
		countTokens = estimateTokensCalibrated
	}

	// 1. Build base candidate pool V_0 with normalized non-negative weights.
	nodes := make([]budgetNode, 0, len(results)+8)
	maxScore := float64(0)
	for _, r := range results {
		if float64(r.Score) > maxScore {
			maxScore = float64(r.Score)
		}
	}
	if maxScore <= 0 {
		maxScore = 1.0
	}

	seenSec := make(map[string]int, len(results))
	for i, r := range results {
		w := float64(r.Score) / maxScore
		if w <= 0 {
			w = 0.01 / float64(i+1)
		}
		src := resultSourcePath(r)
		secRef := resultSectionRef(r)
		var vec []float32
		if i < len(cfg.Embeddings) && len(cfg.Embeddings[i]) > 0 {
			vec = cfg.Embeddings[i]
		}
		cost := countTokens(r.Text) + cfg.PromptOverheadTokens
		if cost < 1 {
			cost = 1
		}
		idx := len(nodes)
		nodes = append(nodes, budgetNode{
			result:     r,
			source:     src,
			sectionID:  secRef,
			parentKey:  parentBucketKey(src, secRef),
			baseWeight: w,
			propWeight: w,
			tokens:     cost,
			vector:     vec,
			tokenSet:   lexicalTokenSet(r.Text),
		})
		if src != "" && secRef != "" {
			seenSec[src+"\x00"+strings.ToLower(secRef)] = idx
		}
	}

	// 2. Expand candidate pool with cycle-guarded multi-hop CrossRef targets and
	//    propagate static query weights w_q^prop(v) BEFORE optimization.
	if !cfg.DisableCrossRef && cfg.CrossRefLambda > 0 && cfg.MaxCrossRefHops > 0 && (cfg.LoadDocument != nil || cfg.IndexDir != "" || len(cfg.IndexDirs) > 0) {
		tsCfg := TreeSearchConfig{
			IndexDir:     cfg.IndexDir,
			IndexNames:   cfg.IndexNames,
			IndexDirs:    cfg.IndexDirs,
			LoadDocument: cfg.LoadDocument,
		}
		docCache := make(map[string]string)
		docLoaded := make(map[string]bool)
		loadDoc := func(src string) (string, bool) {
			if docLoaded[src] {
				t := docCache[src]
				return t, t != ""
			}
			docLoaded[src] = true
			t, ok := loadTreeSearchDoc(ctx, tsCfg, src)
			if ok {
				docCache[src] = t
			}
			return t, ok
		}

		type frontierItem struct {
			nodeIdx int
			hop     int
		}
		queue := make([]frontierItem, 0, len(nodes))
		for i := range nodes {
			queue = append(queue, frontierItem{nodeIdx: i, hop: 0})
		}
		visitedEdge := make(map[[2]int]bool)

		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if cur.hop >= cfg.MaxCrossRefHops {
				continue
			}
			src := nodes[cur.nodeIdx].source
			if src == "" {
				continue
			}
			refs := ExtractCrossReferences(nodes[cur.nodeIdx].result.Text)
			if len(refs) == 0 {
				continue
			}
			docText, ok := loadDoc(src)
			if !ok {
				continue
			}
			for _, ref := range refs {
				sec, err := ExtractMarkdownSection(docText, ref)
				if err != nil || sec == nil || strings.TrimSpace(sec.Text) == "" {
					continue
				}
				key := src + "\x00" + strings.ToLower(sec.ID)
				targetIdx, exists := seenSec[key]
				if !exists {
					targetIdx = len(nodes)
					seenSec[key] = targetIdx
					cost := countTokens(sec.Text) + cfg.PromptOverheadTokens
					if cost < 1 {
						cost = 1
					}
					xrefRes := SearchResult{
						Text:  sec.Text,
						Score: nodes[cur.nodeIdx].result.Score * float32(cfg.CrossRefDecay),
						Metadata: map[string]any{
							"source":            src,
							"section_id":        sec.ID,
							"section_title":     sec.Title,
							"cross_ref_from":    ref,
							"section_cross_ref": true,
						},
					}
					var xrefVec []float32
					if cfg.EmbedCrossRef != nil {
						if v, verr := cfg.EmbedCrossRef(ctx, sec.Text); verr == nil && len(v) > 0 {
							xrefVec = v
						}
					}
					nodes = append(nodes, budgetNode{
						result:     xrefRes,
						source:     src,
						sectionID:  sec.ID,
						parentKey:  parentBucketKey(src, sec.ID),
						baseWeight: 0,
						propWeight: 0,
						tokens:     cost,
						vector:     xrefVec,
						tokenSet:   lexicalTokenSet(sec.Text),
						isCrossRef: true,
					})
					rep.CrossRefAdded++
					queue = append(queue, frontierItem{nodeIdx: targetIdx, hop: cur.hop + 1})
				}
				if targetIdx == cur.nodeIdx {
					continue
				}
				edge := [2]int{cur.nodeIdx, targetIdx}
				if visitedEdge[edge] {
					continue
				}
				visitedEdge[edge] = true
				nodes[cur.nodeIdx].xrefOut = append(nodes[cur.nodeIdx].xrefOut, targetIdx)
				// Static weight propagation: w_q^prop(v) += lambda * w_q(u) * eta^hop.
				hopWeight := cfg.CrossRefLambda * nodes[cur.nodeIdx].baseWeight * math.Pow(cfg.CrossRefDecay, float64(cur.hop+1))
				if hopWeight > 0 {
					nodes[targetIdx].propWeight += hopWeight
				}
			}
		}
	}

	// 3. Precompute symmetric similarity matrix sim(u, v) ∈ [0, 1] per pair:
	//    any pair where both nodes carry vectors uses cosine similarity, so
	//    adding an unembedded CrossRef target never downgrades existing vector pairs.
	n := len(nodes)
	sim := make([][]float64, n)
	for i := range sim {
		sim[i] = make([]float64, n)
		sim[i][i] = 1.0
	}
	totalPairs := 0
	vectorPairs := 0
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			totalPairs++
			var s float64
			if len(nodes[i].vector) > 0 && len(nodes[i].vector) == len(nodes[j].vector) {
				s = clampedCosine(nodes[i].vector, nodes[j].vector)
				vectorPairs++
			} else {
				s = jaccardSimilarity(nodes[i].tokenSet, nodes[j].tokenSet)
			}
			sim[i][j] = s
			sim[j][i] = s
		}
	}
	if totalPairs > 0 {
		rep.VectorPairFraction = float64(vectorPairs) / float64(totalPairs)
	}
	switch {
	case vectorPairs > 0 && vectorPairs == totalPairs:
		rep.SimilarityMode = "vector"
	case vectorPairs > 0:
		rep.SimilarityMode = "hybrid_vector_lexical"
	default:
		rep.SimilarityMode = "lexical_jaccard"
	}

	// Compute static parent-group weights w_p = max propWeight in group p.
	parentWeight := make(map[string]float64)
	for _, nd := range nodes {
		if nd.parentKey == "" {
			continue
		}
		if nd.propWeight > parentWeight[nd.parentKey] {
			parentWeight[nd.parentKey] = nd.propWeight
		}
	}

	// 4. Solve knapsack-constrained submodular maximization via CELF:
	//    run both unit-cost greedy and cost-benefit (density) greedy and pick
	//    the higher-objective feasible set (Leskovec et al. 2007, Theorem 1).
	//    Optionally reserve the top-M highest-scoring base hits first so the
	//    selector cannot drop the strongest evidence in favour of diversity.
	var forced []int
	forcedTokens := 0
	if cfg.PreserveTopM > 0 {
		order := make([]int, 0, n)
		for i := range nodes {
			if !nodes[i].isCrossRef && nodes[i].tokens <= cfg.TokenBudget {
				order = append(order, i)
			}
		}
		sort.SliceStable(order, func(i, j int) bool {
			if nodes[order[i]].baseWeight != nodes[order[j]].baseWeight {
				return nodes[order[i]].baseWeight > nodes[order[j]].baseWeight
			}
			return order[i] < order[j]
		})
		for _, idx := range order {
			if len(forced) >= cfg.PreserveTopM {
				break
			}
			if forcedTokens+nodes[idx].tokens > cfg.TokenBudget {
				continue
			}
			forced = append(forced, idx)
			forcedTokens += nodes[idx].tokens
		}
	}
	unitSet, unitVal, unitTokens := runCELFKnapsack(nodes, sim, parentWeight, cfg, forced, forcedTokens, false)
	densSet, densVal, densTokens := runCELFKnapsack(nodes, sim, parentWeight, cfg, forced, forcedTokens, true)

	chosen := densSet
	chosenVal := densVal
	chosenTokens := densTokens
	rep.ChosenBranch = "density"
	if unitVal > densVal {
		chosen = unitSet
		chosenVal = unitVal
		chosenTokens = unitTokens
		rep.ChosenBranch = "unit"
	}

	// 5. Post-selection anti-"lost in the middle" ordering:
	//    highest relevance primary hits first, with each hit's selected
	//    CrossRef targets placed immediately adjacent at i+1.
	ordered := orderSelectedNodes(chosen, nodes)

	out := make([]SearchResult, 0, len(ordered))
	for _, idx := range ordered {
		r := nodes[idx].result
		metaCopy := make(map[string]any, len(r.Metadata)+2)
		for k, v := range r.Metadata {
			metaCopy[k] = v
		}
		metaCopy["budget_tokens"] = nodes[idx].tokens
		metaCopy["similarity_mode"] = rep.SimilarityMode
		r.Metadata = metaCopy
		out = append(out, r)
	}

	rep.CandidateCount = n
	rep.SelectedCount = len(out)
	rep.TokensUsed = chosenTokens
	rep.ObjectiveValue = chosenVal
	rep.Elapsed = time.Since(start)
	return out, rep
}

// EvaluateSubmodularObjective computes f(S | q) directly for a given index
// subset S. Exported for unit-testing strict submodularity (diminishing returns).
func evaluateSubmodularObjective(sel []int, nodes []budgetNode, sim [][]float64, parentWeight map[string]float64, cfg BudgetedSelectConfig) float64 {
	if len(sel) == 0 {
		return 0
	}
	var fl float64
	if cfg.Alpha > 0 {
		for u := range nodes {
			best := 0.0
			for _, v := range sel {
				if sim[u][v] > best {
					best = sim[u][v]
				}
			}
			fl += nodes[u].propWeight * best
		}
	}
	var hier float64
	if cfg.Gamma > 0 {
		counts := make(map[string]int)
		for _, v := range sel {
			if pk := nodes[v].parentKey; pk != "" {
				counts[pk]++
			}
		}
		for pk, cnt := range counts {
			hier += parentWeight[pk] * math.Log1p(float64(cnt))
		}
	}
	return cfg.Alpha*fl + cfg.Gamma*hier
}

type celfItem struct {
	idx   int
	score float64 // marginal gain (unit) or marginal gain / tokens (density)
	round int     // last iteration when score was evaluated
}

type celfHeap []celfItem

func (h celfHeap) Len() int           { return len(h) }
func (h celfHeap) Less(i, j int) bool { return h[i].score > h[j].score } // max-heap
func (h celfHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *celfHeap) Push(x any)        { *h = append(*h, x.(celfItem)) }
func (h *celfHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func runCELFKnapsack(nodes []budgetNode, sim [][]float64, parentWeight map[string]float64, cfg BudgetedSelectConfig, initial []int, initialTokens int, byDensity bool) ([]int, float64, int) {
	n := len(nodes)
	maxSim := make([]float64, n)
	parentCnt := make(map[string]int)
	selected := append([]int(nil), initial...)
	inInitial := make(map[int]bool, len(initial))
	for _, idx := range initial {
		inInitial[idx] = true
		for u := 0; u < n; u++ {
			if sim[u][idx] > maxSim[u] {
				maxSim[u] = sim[u][idx]
			}
		}
		if pk := nodes[idx].parentKey; pk != "" {
			parentCnt[pk]++
		}
	}
	usedTokens := initialTokens
	if usedTokens > cfg.TokenBudget {
		usedTokens = cfg.TokenBudget
	}

	marginalGain := func(v int) float64 {
		var dFL float64
		if cfg.Alpha > 0 {
			for u := 0; u < n; u++ {
				if sim[u][v] > maxSim[u] {
					dFL += nodes[u].propWeight * (sim[u][v] - maxSim[u])
				}
			}
		}
		var dHier float64
		if cfg.Gamma > 0 {
			if pk := nodes[v].parentKey; pk != "" {
				c := parentCnt[pk]
				dHier = parentWeight[pk] * (math.Log1p(float64(c+1)) - math.Log1p(float64(c)))
			}
		}
		return cfg.Alpha*dFL + cfg.Gamma*dHier
	}

	pq := &celfHeap{}
	heap.Init(pq)
	for i := 0; i < n; i++ {
		if inInitial[i] || nodes[i].tokens > cfg.TokenBudget {
			continue
		}
		g := marginalGain(i)
		sc := g
		if byDensity {
			sc = g / float64(nodes[i].tokens)
		}
		heap.Push(pq, celfItem{idx: i, score: sc, round: 0})
	}

	round := 0

	for pq.Len() > 0 {
		top := heap.Pop(pq).(celfItem)
		if usedTokens+nodes[top.idx].tokens > cfg.TokenBudget {
			continue
		}
		if top.round == round {
			// Freshly evaluated and still at the top of the heap -> select!
			gain := marginalGain(top.idx)
			if gain <= 0 {
				break
			}
			selected = append(selected, top.idx)
			usedTokens += nodes[top.idx].tokens
			for u := 0; u < n; u++ {
				if sim[u][top.idx] > maxSim[u] {
					maxSim[u] = sim[u][top.idx]
				}
			}
			if pk := nodes[top.idx].parentKey; pk != "" {
				parentCnt[pk]++
			}
			round++
			continue
		}

		// Re-evaluate stale upper bound lazily.
		gain := marginalGain(top.idx)
		if gain <= 0 {
			continue
		}
		sc := gain
		if byDensity {
			sc = gain / float64(nodes[top.idx].tokens)
		}
		heap.Push(pq, celfItem{idx: top.idx, score: sc, round: round})
	}

	return selected, evaluateSubmodularObjective(selected, nodes, sim, parentWeight, cfg), usedTokens
}

// orderSelectedNodes orders the selected set to mitigate "lost in the middle":
// primary hits in descending relevance order, with any selected CrossRef target
// placed immediately after its highest-ranked referring node.
func orderSelectedNodes(selected []int, nodes []budgetNode) []int {
	if len(selected) <= 1 {
		return selected
	}
	inSet := make(map[int]bool, len(selected))
	for _, idx := range selected {
		inSet[idx] = true
	}
	sorted := append([]int(nil), selected...)
	sort.Slice(sorted, func(i, j int) bool {
		a, b := nodes[sorted[i]], nodes[sorted[j]]
		if a.isCrossRef != b.isCrossRef {
			return !a.isCrossRef
		}
		if a.propWeight != b.propWeight {
			return a.propWeight > b.propWeight
		}
		return sorted[i] < sorted[j]
	})

	placed := make(map[int]bool, len(selected))
	out := make([]int, 0, len(selected))
	for _, idx := range sorted {
		if placed[idx] {
			continue
		}
		placed[idx] = true
		out = append(out, idx)
		for _, target := range nodes[idx].xrefOut {
			if inSet[target] && !placed[target] {
				placed[target] = true
				out = append(out, target)
			}
		}
	}
	return out
}

func parentBucketKey(src, secID string) string {
	if src == "" {
		return ""
	}
	if secID == "" {
		return src
	}
	// Group subsections under their top-level section prefix (e.g. "s0.1.2" -> "s0.1"),
	// while keeping distinct top-level sections ("s0.1", "s0.2") in separate buckets.
	if first := strings.IndexByte(secID, '.'); first > 0 {
		if second := strings.IndexByte(secID[first+1:], '.'); second >= 0 {
			return src + ":" + secID[:first+1+second]
		}
	}
	return src + ":" + secID
}

// estimateTokensCalibrated estimates LLM BPE token count (~1.3 tokens per word
// or ~chars/3.8, taking the max so dense code/numbers aren't undercounted).
func estimateTokensCalibrated(text string) int {
	words := len(strings.Fields(text))
	byWords := int(math.Ceil(float64(words) * 1.3))
	byChars := (len(text) + 3) / 4
	if byWords > byChars {
		return byWords
	}
	return byChars
}

func lexicalTokenSet(text string) map[string]struct{} {
	set := make(map[string]struct{})
	var cur strings.Builder
	flush := func() {
		if cur.Len() >= 2 {
			set[cur.String()] = struct{}{}
		}
		cur.Reset()
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return set
}

func jaccardSimilarity(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	small, large := a, b
	if len(a) > len(b) {
		small, large = b, a
	}
	inter := 0
	for k := range small {
		if _, ok := large[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func clampedCosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	c := dot / math.Sqrt(na*nb)
	if c < 0 {
		return 0
	}
	if c > 1 {
		return 1
	}
	return c
}
