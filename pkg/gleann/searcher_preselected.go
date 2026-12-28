package gleann

import (
	"context"
	"math"
	"sort"
)

// cosineSimilarity computes cosine similarity between two vectors.
func cosineSimilarity(a, b []float32) float32 {
	var dot, normA, normB float32
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	denominator := float32(math.Sqrt(float64(normA)) * math.Sqrt(float64(normB)))
	if denominator == 0 {
		return 0
	}
	return dot / denominator
}

// searchPreselected is the exact format-2 fallback (WP-2.5) for a highly
// selective filter whose matches rank too deep for the widen-until-k loop: it
// pre-selects the matching IDs in SQL (preselectFilterIDs, capped at
// filterPreselectCap, never reading passage text) and scores ONLY those. It
// returns ok=false when pre-selection cannot run (format 1, an inexpressible
// filter, or a non-selective filter over the cap), leaving the loop's result.
//
// Scoring tiers: vector distance for the allowed slots when the backend
// implements VectorIDScorer and a query vector is available (hybrid-fused with
// lexical scores when alpha < 1); else lexical BM25 over the allowed rowids
// (FTSScorer.ScoreRowIDs); else ok=false. queryEmb is nil on the lexical leg.
// normDist is the widen loop's fixed score normalizer (the max distance among
// the first retrieveK candidates), so a pre-selected passage scores exactly as
// it would in the loop; it is 0 on the lexical leg, which never uses tier 1.
// Both tiers rank through buildBoostedResults, so MinScore, Kind, the
// symbol/graph boosts, test/vendor demotion and the pid tiebreak apply
// identically on every path.
//
// exact reports whether the result scores the pre-selected set the way the
// caller's leg scores passages: tier 1, or tier 2 on the lexical leg. Tier 2
// on a vector or hybrid leg (a backend without VectorIDScorer) is a lexical
// stand-in: the caller keeps its own results and only fills up with it
// (mergeLexicalFill), never replacing vector-scored results by BM25 ones.
func (s *LeannSearcher) searchPreselected(ctx context.Context, query, rq string, queryEmb []float32, searchOpts SearchConfig, topK int, engine *MetadataFilterEngine, normDist float32) (results []SearchResult, exact, ok bool) {
	return s.searchPreselectedLimit(ctx, query, rq, queryEmb, searchOpts, topK, engine, normDist, filterPreselectCap, false, true)
}

// searchPreselectedLimit is searchPreselected reading at most limit matching
// rows. With vectorOnly it reports ok only when the matches were scored by
// vector distance (tier 1): the few-matches path replaces k results the loop
// already holds, which a lexical-only ranking must not do. tablePass allows
// the pre-selection a pass over the passages table (preselectFilterIDsLimit).
type vectorNormState struct {
	set     bool
	isRange bool
	minDist float32
	maxDist float32
}

func (ns *vectorNormState) init(distances []float32, metric DistanceMetric) {
	if ns.set || len(distances) == 0 {
		return
	}
	minD, maxD := distances[0], distances[0]
	hasNeg := distances[0] < 0
	for _, d := range distances[1:] {
		if d < minD {
			minD = d
		}
		if d > maxD {
			maxD = d
		}
		if d < 0 {
			hasNeg = true
		}
	}
	ns.set = true
	if metric == DistanceIP || hasNeg {
		ns.isRange = true
		ns.minDist = minD
		ns.maxDist = maxD
		return
	}
	ns.maxDist = maxD
}

func (ns vectorNormState) score(d float32) float32 {
	if ns.isRange {
		span := ns.maxDist - ns.minDist
		if span > 0 {
			return (ns.maxDist - d) / span
		}
		return 1.0
	}
	if ns.maxDist > 0 {
		return 1.0 - d/ns.maxDist
	}
	return 1.0
}

func (s *LeannSearcher) distanceMetric() DistanceMetric {
	if s.config.Backend == "diskann" {
		return DistanceMetric(s.config.DiskANNConfig.DistanceMetric)
	}
	return s.config.HNSWConfig.DistanceMetric
}

func (s *LeannSearcher) searchPreselectedLimit(ctx context.Context, query, rq string, queryEmb []float32, searchOpts SearchConfig, topK int, engine *MetadataFilterEngine, normDist float32, limit int, vectorOnly, tablePass bool) (results []SearchResult, exact, ok bool) {
	return s.searchPreselectedLimitNorm(ctx, query, rq, queryEmb, searchOpts, topK, engine, vectorNormState{set: true, maxDist: normDist}, limit, vectorOnly, tablePass)
}

func (s *LeannSearcher) searchPreselectedLimitNorm(ctx context.Context, query, rq string, queryEmb []float32, searchOpts SearchConfig, topK int, engine *MetadataFilterEngine, norm vectorNormState, limit int, vectorOnly, tablePass bool) (results []SearchResult, exact, ok bool) {
	allowed, ran := s.preselectFilterIDsLimit(ctx, engine, limit, tablePass)
	if !ran {
		return nil, false, false
	}
	if len(allowed) == 0 {
		return []SearchResult{}, true, true // no passage matches the filter
	}

	// Tier 1: vector distance for the allowed slots, when the backend can score
	// explicit IDs and a query vector is available.
	if queryEmb != nil && searchOpts.HybridAlpha > 0 {
		if vd, ok := s.backend.(VectorIDScorer); ok {
			if dst := s.dstate.Load(); dst != nil && dst.delta.Len() > 0 {
				vd = deltaScorer{main: vd, delta: dst.delta}
			}
			slots := make([]int64, 0, len(allowed))
			for id := range allowed {
				if id >= 0 {
					slots = append(slots, id)
				}
			}
			sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
			if len(slots) > 0 {
				dists, err := vd.VectorDistances(ctx, queryEmb, slots)
				if err == nil && len(dists) == len(slots) {
					hasNeg := false
					for _, d := range dists {
						if d < 0 {
							hasNeg = true
							break
						}
					}
					if !norm.set || (!norm.isRange && (s.distanceMetric() == DistanceIP || hasNeg)) {
						norm.set = false
						norm.init(dists, s.distanceMetric())
					}
					rawDistances := make(map[int64]float32, len(slots))
					vectorScores := make(map[int64]float32, len(slots))
					for i, id := range slots {
						rawDistances[id] = dists[i]
						vectorScores[id] = norm.score(dists[i])
					}
					finalScores := vectorScores
					bm25Raw := map[int64]float32{}
					alpha, fusion, _ := s.queryFusion(query, rq, searchOpts)
					if alpha < 1.0 {
						if fts, ok := s.scorer.(*FTSScorer); ok {
							// As in the main loop, fusion runs only when the
							// lexical leg matched something; otherwise the
							// vector scores stand (fusing with an empty
							// lexical ranking would cap every score at alpha).
							rowids := make([]int64, 0, len(allowed))
							for _, rid := range allowed {
								rowids = append(rowids, rid)
							}
							rowScores := fts.ScoreRowIDs(rq, rowids)
							for id, rid := range allowed {
								if sc, ok := rowScores[rid]; ok {
									bm25Raw[id] = sc
								}
							}
						}
						if len(bm25Raw) > 0 {
							vOrder := append([]int64(nil), slots...)
							sort.Slice(vOrder, func(i, j int) bool {
								if rawDistances[vOrder[i]] != rawDistances[vOrder[j]] {
									return rawDistances[vOrder[i]] < rawDistances[vOrder[j]]
								}
								return vOrder[i] < vOrder[j]
							})
							bOrder := make([]int64, 0, len(bm25Raw))
							for id := range bm25Raw {
								bOrder = append(bOrder, id)
							}
							sort.Slice(bOrder, func(i, j int) bool {
								if bm25Raw[bOrder[i]] != bm25Raw[bOrder[j]] {
									return bm25Raw[bOrder[i]] > bm25Raw[bOrder[j]]
								}
								return bOrder[i] < bOrder[j]
							})
							finalScores = fuseHybridScores(fusion, alpha, vOrder, rawDistances, bOrder, bm25Raw, vectorScores)
						}
					}
					// Like the unfiltered path, which builds results for its
					// retrieveK best candidates only, keep the best scored
					// matches: building a result reads the passage from the
					// store, and a filter can match thousands.
					finalScores = topScores(finalScores, max(4*topK, 50))
					results := s.buildBoostedResults(query, rq, searchOpts, finalScores, rawDistances, bm25Raw)
					results = mergeCopies(query, applyDocPrior(query, results, searchOpts), searchOpts)
					if searchOpts.OnePerFile {
						results = onePerFile(results)
					}
					return results, true, true
				}
			}
		}
	}

	if vectorOnly {
		return nil, false, false
	}

	// Tier 2: lexical BM25 over the allowed rowids (no vector path): only
	// passages the query matches, raw BM25 kept. The scores go through the
	// same buildBoostedResults tail as every other path, so MinScore, Kind,
	// the symbol/graph boosts, test/vendor demotion and the pid tiebreak
	// apply here too.
	if fts, ok := s.scorer.(*FTSScorer); ok {
		rowids := make([]int64, 0, len(allowed))
		for _, rid := range allowed {
			rowids = append(rowids, rid)
		}
		rowScores := fts.ScoreRowIDs(rq, rowids)
		finalScores := make(map[int64]float32, len(rowScores))
		bm25Raw := make(map[int64]float32, len(rowScores))
		for id, rid := range allowed {
			if sc, ok := rowScores[rid]; ok {
				finalScores[id] = sc
				bm25Raw[id] = sc
			}
		}
		results := mergeCopies(query, s.buildBoostedResults(query, rq, searchOpts, finalScores, map[int64]float32{}, bm25Raw), searchOpts)
		if searchOpts.OnePerFile {
			results = onePerFile(results)
		}
		return results, queryEmb == nil || searchOpts.HybridAlpha <= 0, true
	}

	// Tier 3: no way to score the pre-selected set; keep the loop's result.
	return nil, false, false
}
