package gleann

import (
	"math"
	"path/filepath"
	"sort"
	"strings"
)

// buildBoostedResults turns a score map into ranked results, applying the
// symbol/FQN boosts, kind filter, test/vendor demotion and MinScore gate, then
// sorting by score (stable pid tiebreak). It is shared by the widen-until-k
// loop and the exact pre-selection fallback so both rank identically.
func (s *LeannSearcher) buildBoostedResults(query, rq string, searchOpts SearchConfig, finalScores, rawDistances, bm25Raw map[int64]float32) []SearchResult {
	// Build results and apply boosts/penalties:
	// 1. Symbol / FQN exact match boost (+0.35 to +0.5)
	// 2. Kind filtering ("code" vs "docs")
	// 3. Test / vendor demotion (unless searchOpts.IncludeTests is true or query mentions test)
	qClean := strings.TrimSpace(query)
	qLower := strings.ToLower(qClean)
	queryMentionsTest := strings.Contains(qLower, "test") || strings.Contains(qLower, "benchmark")
	// The "contains symbol name" boost also sees the expansion: symbols
	// named in the hypothetical code are the bridge HyDE provides (without
	// it the offline gain of MRR +0.19 vanished end to end).
	containsLower := qLower
	if rq != query {
		containsLower = strings.ToLower(rq)
	}

	passages := make(map[int64]Passage, len(finalScores))
	var fqns []string
	for id := range finalScores {
		passage, err := s.passages.Get(id)
		if err != nil {
			continue
		}
		passages[id] = passage
		if fqn, ok := passage.Metadata["fqn"].(string); ok && fqn != "" {
			fqns = append(fqns, fqn)
		}
	}
	callers := s.callerCounts(fqns)

	results := make([]SearchResult, 0, len(passages))
	for id, passage := range passages {
		score := finalScores[id]

		// Kind filter: "code" vs "docs"
		if searchOpts.Kind != "" && searchOpts.Kind != "all" {
			isDoc := isDocumentPassage(passage.Metadata)
			if searchOpts.Kind == "code" && isDoc {
				continue
			}
			if searchOpts.Kind == "docs" && !isDoc {
				continue
			}
		}

		// Symbol and FQN boost
		if name, ok := passage.Metadata["name"].(string); ok && name != "" {
			if strings.EqualFold(qClean, name) {
				score += 0.5 // Exact symbol match
			} else if strings.Contains(containsLower, strings.ToLower(name)) && len(name) >= 3 {
				score += 0.2 // Query contains symbol name
			}
		}
		if fqn, ok := passage.Metadata["fqn"].(string); ok && fqn != "" {
			if strings.EqualFold(qClean, fqn) || strings.HasSuffix(strings.ToLower(fqn), "."+qLower) {
				score += 0.5 // Exact FQN match
			}
			// Graph-assisted ranking (T13): boost symbols with verified AST callers/centrality
			if n := callers[fqn]; n > 0 {
				boost := float32(math.Log(1.0+float64(n))) * 0.05
				if boost > 0.15 {
					boost = 0.15
				}
				score += boost
			}
		}

		// Test demotion
		isTest := false
		if it, ok := passage.Metadata["is_test"].(bool); ok && it {
			isTest = true
		} else {
			for _, key := range []string{"source", "file"} {
				if path, ok := passage.Metadata[key].(string); ok && path != "" {
					base := filepath.Base(path)
					if strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "test_") ||
						strings.HasSuffix(base, ".spec.ts") || strings.Contains(path, "/test/") ||
						strings.Contains(path, "/tests/") {
						isTest = true
						break
					}
				}
			}
		}
		demoted := isTest && !searchOpts.IncludeTests && !queryMentionsTest
		if demoted {
			score *= 0.5
		}

		// Vendor demotion
		isVendor := false
		if iv, ok := passage.Metadata["is_vendor"].(bool); ok && iv {
			isVendor = true
		} else {
			for _, key := range []string{"source", "file"} {
				if path, ok := passage.Metadata[key].(string); ok && path != "" {
					if strings.Contains(path, "vendor/") || strings.Contains(path, "third_party/") || strings.Contains(path, "node_modules/") {
						isVendor = true
						break
					}
				}
			}
		}
		if isVendor {
			score *= 0.3
		}

		// MinScore gate. With no threshold (MinScore <= 0) every candidate
		// is kept, including negative scores: under the fixed normalizer a
		// candidate deeper than the first retrieveK can score below 0, and
		// an unfiltered search of a larger topK would keep it (its wider
		// pool normalizes it to a small positive score). Dropping it here
		// would silently lose filtered matches.
		if score >= searchOpts.MinScore || searchOpts.MinScore <= 0 {
			r := SearchResult{
				ID:       id,
				Text:     passage.Text,
				Score:    score,
				Metadata: passage.Metadata,
				pid:      passage.PID,
				demoted:  demoted || isVendor,
			}
			if d, ok := rawDistances[id]; ok {
				r.VectorDistance = &d
			}
			if b, ok := bm25Raw[id]; ok {
				r.BM25Score = &b
			}
			results = append(results, r)
		}
	}

	// Sort by score descending; equal scores are ordered by the stable
	// passage ID (pid) so results are deterministic across rebuilds (RFC 003
	// section 3.4, IDX-06). Format-1 passages have no pid and keep the
	// previous order.
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if results[i].pid != "" && results[j].pid != "" {
			return results[i].pid < results[j].pid
		}
		return false
	})
	return results
}

// callerCounts returns how many callers the code graph knows for each of fqns.
func (s *LeannSearcher) callerCounts(fqns []string) map[string]int {
	if s.graphDB == nil || len(fqns) == 0 {
		return nil
	}
	if many, ok := s.graphDB.(interface {
		CallerCounts([]string) (map[string]int, error)
	}); ok {
		if counts, err := many.CallerCounts(fqns); err == nil {
			return counts
		}
		return nil
	}
	counts := make(map[string]int, len(fqns))
	for _, fqn := range fqns {
		if callers, err := s.graphDB.Callers(fqn); err == nil {
			counts[fqn] = len(callers)
		}
	}
	return counts
}
