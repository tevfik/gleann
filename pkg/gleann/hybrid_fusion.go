package gleann

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/tevfik/gleann/internal/store"
)

const (
	// FusionRRF selects normalized Reciprocal Rank Fusion (default).
	FusionRRF = "rrf"
	// FusionConvex selects convex combination of min-max normalized dense and
	// max-normalized BM25 scores.
	FusionConvex = "convex"

	rrfK float32 = 60.0

	adaptiveAlphaIdentifierCap float32 = 0.45
	adaptiveAlphaStructuredCap float32 = 0.55

	// A query word that at most rareTermPassages passages hold, and no more than
	// one in rareTermShare, names them: the vector weight drops to rareTermAlpha.
	rareTermPassages         = 3
	rareTermShare            = 100
	rareTermAlpha    float32 = 0.4

	// When some passages hold all words of a query, but no more than one in
	// togetherShare, the words describe them: the vector weight drops to
	// togetherAlpha and the fusion is by score (queryFusion).
	togetherShare         = 4
	togetherAlpha float32 = 0.2

	// foreignMinWords is the shortest query that can count as written in another
	// language than the index (foreignQuery): fewer words say too little.
	// foreignAlpha is the least vector weight of such a query.
	foreignMinWords         = 3
	foreignAlpha    float32 = 0.85

	// minLexicalSeatSize is the smallest result list in which the best lexical
	// hit gets a place of its own (seatLexical).
	minLexicalSeatSize = 5
)

var (
	reItemOrNote = regexp.MustCompile(`(?i)\b(?:item|note|section)\s+\d+[a-z]?\b`)
	reQuotedSpan = regexp.MustCompile(`"[^"]{2,}"`)
)

// NormalizeFusionMode canonicalizes a fusion mode name ("", "rrf" -> "rrf";
// "convex", "cc" -> "convex"; other values are returned trimmed and lowercased).
func NormalizeFusionMode(mode string) string {
	switch m := strings.ToLower(strings.TrimSpace(mode)); m {
	case "", FusionRRF:
		return FusionRRF
	case FusionConvex, "cc":
		return FusionConvex
	default:
		return m
	}
}

// IsValidFusionMode reports whether mode is an accepted fusion mode value.
func IsValidFusionMode(mode string) bool {
	switch NormalizeFusionMode(mode) {
	case FusionRRF, FusionConvex:
		return true
	default:
		return false
	}
}

func isAllCapsAcronym(tok string) bool {
	if len(tok) < 2 || len(tok) > 6 {
		return false
	}
	for _, r := range tok {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	switch tok {
	case "THE", "AND", "FOR", "ARE", "WAS", "NOT", "HOW", "WHY", "WHO", "HAS", "DID", "PER":
		return false
	default:
		return true
	}
}

func hasStructuredQueryCues(query string) bool {
	qLower := strings.ToLower(query)
	if strings.ContainsAny(query, "$€£¥%") ||
		strings.Contains(qLower, "percent") ||
		strings.Contains(qLower, "basis points") ||
		strings.Contains(qLower, "bps") ||
		reItemOrNote.MatchString(query) ||
		reQuotedSpan.MatchString(query) {
		return true
	}

	numOrAcronym := 0
	var cur []rune
	flush := func() bool {
		if len(cur) == 0 {
			return false
		}
		tok := string(cur)
		cur = cur[:0]
		tokLower := strings.ToLower(tok)
		if _, ok := extractYearToken(tokLower); ok {
			return true
		}
		switch tokLower {
		case "usd", "eur", "gbp":
			return true
		}
		hasDigit := false
		for _, r := range tok {
			if unicode.IsDigit(r) {
				hasDigit = true
				break
			}
		}
		if hasDigit || isAllCapsAcronym(tok) {
			numOrAcronym++
		}
		return false
	}
	for _, r := range query {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else if flush() {
			return true
		}
	}
	if flush() {
		return true
	}
	return numOrAcronym >= 2
}

// effectiveHybridAlpha lowers the vector weight alpha for queries that need
// lexical precision. By rank fusion alone a passage that only the lexical leg
// finds can never pass the vector leg's list at the default weight (its first
// place counts 0.3/61, the vector leg's fiftieth 0.7/110), so a single word or
// an identifier was not found although the index holds it. With adaptive, years,
// currency, percentages, Item/Note references, quoted phrases and several numeric
// or acronym tokens lower it too. A pure lexical (<=0) or pure vector (>=1) weight
// stays.
func effectiveHybridAlpha(query string, alpha float32, adaptive bool) float32 {
	if alpha <= 0 || alpha >= 1 {
		return alpha
	}
	if IsIdentifierQuery(query) {
		return min(alpha, adaptiveAlphaIdentifierCap)
	}
	if !adaptive {
		return alpha
	}
	if hasStructuredQueryCues(query) {
		if alpha > adaptiveAlphaStructuredCap {
			return adaptiveAlphaStructuredCap
		}
		return alpha
	}
	return alpha
}

// fuseHybridScores combines dense vector candidates and lexical BM25 candidates
// using either normalized RRF (default) or convex combination (opt-in).
// When bm25IDs is empty or alpha >= 1.0, fallbackVecScores is returned unchanged.
func fuseHybridScores(
	mode string,
	alpha float32,
	vecIDs []int64,
	rawDistances map[int64]float32,
	bm25IDs []int64,
	bm25Raw map[int64]float32,
	fallbackVecScores map[int64]float32,
) map[int64]float32 {
	if len(bm25IDs) == 0 || alpha >= 1.0 {
		return fallbackVecScores
	}

	if NormalizeFusionMode(mode) == FusionConvex {
		out := make(map[int64]float32, len(vecIDs)+len(bm25IDs))
		if len(vecIDs) > 0 && alpha > 0 {
			minD := rawDistances[vecIDs[0]]
			maxD := minD
			for _, id := range vecIDs[1:] {
				d := rawDistances[id]
				if d < minD {
					minD = d
				}
				if d > maxD {
					maxD = d
				}
			}
			span := maxD - minD
			for _, id := range vecIDs {
				var normVec float32 = 1.0
				if span > 0 {
					normVec = 0.05 + 0.95*(maxD-rawDistances[id])/span
				}
				out[id] += alpha * normVec
			}
		}
		if len(bm25IDs) > 0 && alpha < 1.0 {
			var maxB float32
			for _, id := range bm25IDs {
				if sc := bm25Raw[id]; sc > maxB {
					maxB = sc
				}
			}
			if maxB > 0 {
				lexW := 1.0 - alpha
				for _, id := range bm25IDs {
					sc := bm25Raw[id]
					if sc > 0 {
						out[id] += lexW * (sc / maxB)
					}
				}
			}
		}
		return out
	}

	// Default: normalized Reciprocal Rank Fusion (k = 60), preserving exact parity.
	rrfScores := make(map[int64]float32, len(vecIDs)+len(bm25IDs))
	for i, id := range vecIDs {
		rank := float32(i + 1)
		rrfScores[id] += alpha * (1.0 / (rrfK + rank))
	}
	for i, id := range bm25IDs {
		rank := float32(i + 1)
		rrfScores[id] += (1.0 - alpha) * (1.0 / (rrfK + rank))
	}

	maxRRFPossible := alpha*(1.0/(rrfK+1.0)) + (1.0-alpha)*(1.0/(rrfK+1.0))
	if maxRRFPossible <= 0 {
		maxRRFPossible = 1.0 / (rrfK + 1.0)
	}
	finalScores := make(map[int64]float32, len(rrfScores))
	for id, rrf := range rrfScores {
		normScore := rrf / maxRRFPossible
		if normScore > 1.0 {
			normScore = 1.0
		}
		finalScores[id] = normScore
	}
	return finalScores
}

// queryFusion is the vector weight and the fusion mode of a query on this index:
// effectiveHybridAlpha and the configured mode; a lower weight when the query has
// a word that is rare in the index; a lower one on scores instead of ranks when
// there are passages with all of its words; and a high weight on scores when the
// index does not know the language of the query (foreignQuery). A long number that a
// few passages hold is the same in every language and decides by its score. rq is the query
// with its expansion, if any: that has words of the index.
//
// Passages with all words are what someone who types a few keywords looks for. By
// ranks they could not get past passages that are second in both lists; by scores
// the best of them stay on top, and the vectors still order the others. A question
// in whole sentences has hardly ever all of its words in one passage. keywords
// tells that this was the case, for the reranker and for merging indexes.
func (s *LeannSearcher) queryFusion(query, rq string, opts SearchConfig) (alpha float32, mode string, keywords bool) {
	alpha, mode = effectiveHybridAlpha(query, opts.HybridAlpha, opts.AdaptiveAlpha), opts.Fusion
	if alpha <= 0 || alpha >= 1 || IsIdentifierQuery(query) {
		return alpha, mode, false
	}
	f, ok := s.scorer.(*FTSScorer)
	if !ok {
		return alpha, mode, false
	}
	w, err := f.queryWords(query)
	rare := func(n int64) bool {
		return alpha > rareTermAlpha && n > 0 && n <= rareTermPassages && n*rareTermShare <= w.Rows
	}
	switch {
	case err != nil:
		return alpha, mode, false
	case rare(w.Number) && w.Together == 0:
		return rareTermAlpha, FusionConvex, false
	case rq == query && f.foreign(query, w):
		if opts.Status != nil {
			opts.Status.markForeign(f.wordsOnly(query))
		}
		return max(alpha, foreignAlpha), FusionConvex, false
	case w.Together > 0 && w.Together <= store.MaxTogether && w.Together*togetherShare <= w.Rows:
		return min(alpha, togetherAlpha), FusionConvex, true
	case rare(w.Rarest):
		return rareTermAlpha, mode, false
	}
	return alpha, mode, false
}

// foreignQuery reports whether a query is most likely written in a language
// that the index does not hold, for example a Turkish question about English
// documents or code: fewer than two thirds of its words occur there. Those that
// do are names, and words that got into some passage by chance. By rank fusion
// the passages of the latter pushed down what the vector search found, and as
// rare words they even got more weight. Scores keep the names useful.
func foreignQuery(w store.QueryWords) bool {
	return w.Words >= foreignMinWords && !mostFound(w)
}

func mostFound(w store.QueryWords) bool { return 3*w.Found >= 2*w.Words }

// foreign is foreignQuery for a query with the words w. That a folder of invoices does
// not hold the words "en son" (latest) says nothing about its language: latestFirst
// answers them, and the rest of the query decides.
func (f *FTSScorer) foreign(query string, w store.QueryWords) bool {
	if !foreignQuery(w) {
		return false
	}
	if _, ok := asksForLatest(query); !ok {
		return true
	}
	rest, err := f.queryWords(orderWords.ReplaceAllString(query, "$1$2"))
	return err != nil || !mostFound(rest)
}

// markKeywords marks the results of a search that queryFusion found to be one for
// keywords.
func markKeywords(results []SearchResult) {
	for i := range results {
		results[i].keywords = true
	}
}

// seatLexical makes sure that the best lexical hit is among the first size
// results, the ones that are returned or reranked: when it is not, it takes the
// last place. Hits in tests and vendored code, which rank lower on purpose, get
// no place this way.
func seatLexical(results []SearchResult, size int) []SearchResult {
	if size < minLexicalSeatSize || len(results) <= size {
		return results
	}
	best := -1
	for i, r := range results {
		if r.BM25Score != nil && !r.demoted && (best < 0 || *r.BM25Score > *results[best].BM25Score) {
			best = i
		}
	}
	if best < size {
		return results
	}
	hit := results[best]
	copy(results[size:best+1], results[size-1:best])
	results[size-1] = hit
	return results
}
