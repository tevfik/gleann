package gleann

import (
	"maps"
	"math"
	"slices"
	"sort"
)

// FuseAcrossIndexes ranks the results of several indexes together and returns them sorted, best first.
//
// Each index's Score is a fusion of that index's own vector and BM25 ranks, normalized so that its best passage
// scores about 1 however relevant it is: comparing Scores of different indexes puts every index's best passages on
// top, and in a conversation with many documents the one that answers the question can lose its place to the others'
// best guesses. When the results come from two or more indexes and carry their raw vector distances (the indexes
// share one embedding model, so distances compare) or BM25 scores, this ranks them by reciprocal rank fusion (k = 60) over the
// global orders of the raw values: distance ascending, and BM25 score descending for the results that have one, weighted
// by alpha as in a single index (0 = BM25 only, 1 = vector only). Score becomes that fusion, scaled so a passage first
// in both orders scores 1. Otherwise the results are sorted by Score as before. Reranked results keep their
// cross-encoder scores, which already compare across indexes.
//
// The BM25 scores are those of the indexes taken as one (scoresTogether) when all results come with what that needs,
// and the best passage with a word that is rare in all of them together is among the first three (seatRare).
// Otherwise each index's own are used.
//
// Limits: each index's own BM25 scores use its own term statistics, and distances compare only between indexes embedded
// the same way (same model and the same passage/query prefixes), so mixing an index built with E5 prefixes and one
// built without makes the vector order approximate.
func FuseAcrossIndexes(results []SearchResult, indexes int, alpha float32) []SearchResult {
	if scores, ok := CrossIndexScores(results, indexes, alpha); ok {
		for i := range results {
			results[i].Score = scores[i]
		}
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if indexes > 1 { // one index has placed its own
		placeTables(results)
	}
	return results
}

// CrossIndexScores returns the scores FuseAcrossIndexes ranks by, in the order of results, or false when the results
// cannot be ranked together that way (one index, or a result without its raw values): then their Scores stay.
func CrossIndexScores(results []SearchResult, indexes int, alpha float32) ([]float32, bool) {
	if indexes < 2 || len(results) < 2 {
		return nil, false
	}
	haveDistance := false
	for _, r := range results {
		if r.Reranked {
			return nil, false // cross-encoder scores already compare across indexes
		}
		if r.VectorDistance == nil && r.BM25Score == nil {
			return nil, false
		}
		haveDistance = haveDistance || r.VectorDistance != nil
	}
	if alpha > 0 && !haveDistance {
		return nil, false
	}
	rare := -1
	bm25 := make([]*float32, len(results))
	for i, r := range results {
		bm25[i] = r.BM25Score
	}
	if alpha < 1 {
		if together, best, ok := scoresTogether(results); ok {
			rare = best
			for i := range results {
				bm25[i] = nil
				if together[i] > 0 {
					bm25[i] = &together[i]
				}
			}
		}
	}
	if alpha > 0 && alpha < 1 && slices.ContainsFunc(results, func(r SearchResult) bool { return r.keywords }) {
		return crossKeywordScores(results, bm25, min(alpha, togetherAlpha)), true
	}
	const kRRF = 60.0
	fused := make([]float32, len(results))
	order := make([]int, len(results))
	for i := range order {
		order[i] = i
	}
	if alpha > 0 {
		// A result only the lexical search found may have no distance (an index
		// without stored vectors): it takes part with its BM25 rank alone.
		vec := slices.DeleteFunc(slices.Clone(order), func(i int) bool { return results[i].VectorDistance == nil })
		sort.SliceStable(vec, func(a, b int) bool { return *results[vec[a]].VectorDistance < *results[vec[b]].VectorDistance })
		for rank, i := range vec {
			fused[i] += alpha / (kRRF + float32(rank+1))
		}
	}
	if alpha < 1 {
		var lex []int
		for _, i := range order {
			if bm25[i] != nil {
				lex = append(lex, i)
			}
		}
		sort.SliceStable(lex, func(a, b int) bool { return *bm25[lex[a]] > *bm25[lex[b]] })
		for rank, i := range lex {
			fused[i] += (1 - alpha) / (kRRF + float32(rank+1))
		}
	}
	best := float32(1 / (kRRF + 1))
	for i := range fused {
		fused[i] /= best
	}
	if rare >= 0 {
		seatRare(fused, rare)
	}
	return fused, true
}

// crossKeywordScores is CrossIndexScores for a query for keywords: by the raw
// values instead of ranks, as in the search of one index (queryFusion). bm25 holds
// the BM25 score of each result, nil without one.
func crossKeywordScores(results []SearchResult, bm25 []*float32, alpha float32) []float32 {
	lo, hi, top := float32(math.Inf(1)), float32(math.Inf(-1)), float32(0)
	for i, r := range results {
		if r.VectorDistance != nil {
			lo, hi = min(lo, *r.VectorDistance), max(hi, *r.VectorDistance)
		}
		if bm25[i] != nil {
			top = max(top, *bm25[i])
		}
	}
	scores := make([]float32, len(results))
	for i, r := range results {
		if r.VectorDistance != nil {
			near := float32(1)
			if hi > lo {
				near = 0.05 + 0.95*(hi-*r.VectorDistance)/(hi-lo) // as fuseHybridScores
			}
			scores[i] = alpha * near
		}
		if bm25[i] != nil && top > 0 {
			scores[i] += (1 - alpha) * max(0, *bm25[i]) / top
		}
	}
	return scores
}

// RankAcrossIndexes ranks the results of a search from several indexes together, best
// first (FuseAcrossIndexes), or by date when the search has an order
// (OrderAcrossIndexes). items hold a result each, which result returns, and index is
// the name of the index it is from.
func RankAcrossIndexes[T any](order string, items []T, result func(*T) *SearchResult, index func(T) string, indexes int, alpha float32) []T {
	results := make([]SearchResult, len(items))
	for i := range items {
		r := *result(&items[i])
		meta := make(map[string]any, len(r.Metadata)+1)
		maps.Copy(meta, r.Metadata)
		meta[indexMetaKey] = index(items[i])
		r.Metadata, r.place = meta, i
		results[i] = r
	}
	out := make([]T, 0, len(items))
	for _, r := range OrderAcrossIndexes(order, FuseAcrossIndexes(results, indexes, alpha)) {
		item := items[r.place]
		to := result(&item)
		to.Score, to.Reranked = r.Score, r.Reranked
		out = append(out, item)
	}
	return out
}
