package community

import (
	"math"
	"slices"
	"sort"
)

// PageRank computes PageRank scores for all nodes in the graph.
// dampingFactor is typically 0.85. iterations controls convergence (20-50 typical).
// Returns a map from node ID to PageRank score (sums to ~1.0).
func PageRank(nodes []Node, edges []Edge, dampingFactor float64, iterations int) map[string]float64 {
	if len(nodes) == 0 {
		return nil
	}

	n := float64(len(nodes))
	ranks := make(map[string]float64, len(nodes))
	outDeg := make(map[string]int, len(nodes))

	// Build adjacency: outgoing edges per node.
	outgoing := make(map[string][]string)
	incoming := make(map[string][]string)

	for _, node := range nodes {
		ranks[node.ID] = 1.0 / n
	}

	for _, e := range edges {
		outgoing[e.From] = append(outgoing[e.From], e.To)
		incoming[e.To] = append(incoming[e.To], e.From)
		outDeg[e.From]++
	}

	// Iterative PageRank.
	for iter := 0; iter < iterations; iter++ {
		newRanks := make(map[string]float64, len(nodes))
		sinkRank := 0.0

		// Accumulate sink node rank (nodes with no outgoing edges).
		for _, node := range nodes {
			if outDeg[node.ID] == 0 {
				sinkRank += ranks[node.ID]
			}
		}

		for _, node := range nodes {
			rank := (1.0 - dampingFactor) / n
			rank += dampingFactor * sinkRank / n

			for _, fromID := range incoming[node.ID] {
				if outDeg[fromID] > 0 {
					rank += dampingFactor * ranks[fromID] / float64(outDeg[fromID])
				}
			}
			newRanks[node.ID] = rank
		}
		ranks = newRanks
	}

	return ranks
}

// TopRanked returns the top-k nodes by PageRank score.
func TopRanked(ranks map[string]float64, k int) []RankedNode {
	if k <= 0 || len(ranks) == 0 {
		return nil
	}

	result := make([]RankedNode, 0, len(ranks))
	for id, score := range ranks {
		result = append(result, RankedNode{ID: id, Score: score})
	}

	// Score descending; equal scores by ID so the cut-off is reproducible.
	sort.Slice(result, func(i, j int) bool {
		if result[i].Score != result[j].Score {
			return result[i].Score > result[j].Score
		}
		return result[i].ID < result[j].ID
	})

	if k > len(result) {
		k = len(result)
	}
	return result[:k]
}

// RankedNode holds a node ID and its PageRank score.
type RankedNode struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
}

// BlastRadius computes the symbols a change of startID can affect: its callers,
// their callers and so on, up to maxDepth hops, along with an impact score based
// on PageRank. Returns them and the "blast" score, their share of all ranks.
func BlastRadius(startID string, edges []Edge, ranks map[string]float64, maxDepth int) ([]string, float64) {
	b := newBlastIndex(edges, ranks)
	start, ok := b.index[startID]
	if !ok {
		return []string{}, 0
	}
	reached, score := b.radius(start, maxDepth)
	affected := make([]string, len(reached))
	for i, n := range reached {
		affected[i] = b.ids[n]
	}
	return affected, score
}

// blastIndex answers the blast radius of one symbol after the other: building
// the caller lists anew for each took minutes on a graph of 20,000 symbols.
type blastIndex struct {
	ids     []string // sorted, so that sums are reproducible
	index   map[string]int
	callers [][]int
	ranks   []float64
	total   float64
	seen    []int // the search that reached the node last
	search  int
}

func newBlastIndex(edges []Edge, ranks map[string]float64) *blastIndex {
	b := &blastIndex{index: make(map[string]int, len(ranks))}
	add := func(id string) {
		if _, ok := b.index[id]; !ok {
			b.index[id] = 0
			b.ids = append(b.ids, id)
		}
	}
	for id := range ranks {
		add(id)
	}
	for _, e := range edges {
		add(e.From)
		add(e.To)
	}
	sort.Strings(b.ids)
	b.ranks = make([]float64, len(b.ids))
	for i, id := range b.ids {
		b.index[id] = i
		b.ranks[i] = ranks[id]
		b.total += ranks[id]
	}
	b.callers = make([][]int, len(b.ids))
	for _, e := range edges {
		to := b.index[e.To]
		b.callers[to] = append(b.callers[to], b.index[e.From])
	}
	b.seen = make([]int, len(b.ids))
	return b
}

// radius returns the nodes that reach start by at most maxDepth calls, in
// order, and their share of all ranks.
func (b *blastIndex) radius(start, maxDepth int) ([]int, float64) {
	if maxDepth <= 0 {
		maxDepth = 3
	}
	b.search++
	b.seen[start] = b.search
	var reached []int
	frontier := []int{start}
	for depth := 0; depth < maxDepth && len(frontier) > 0; depth++ {
		from := len(reached)
		for _, n := range frontier {
			for _, c := range b.callers[n] {
				if b.seen[c] != b.search {
					b.seen[c] = b.search
					reached = append(reached, c)
				}
			}
		}
		frontier = slices.Clone(reached[from:])
	}
	slices.Sort(reached)
	score := 0.0
	for _, n := range reached {
		score += b.ranks[n]
	}
	if b.total > 0 {
		score /= b.total
	}
	return reached, math.Min(1.0, score)
}
