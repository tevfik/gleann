package gleann

import (
	"regexp"
	"strings"
	"unicode"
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

// effectiveHybridAlpha optionally lowers vector weight alpha for queries that
// benefit from stronger lexical precision (identifiers, years, currency,
// percentages, Item/Note references, quoted phrases, or multiple numeric/acronym tokens).
// It is a strict no-op when !adaptive or when alpha is pure lexical (<=0) or pure vector (>=1).
func effectiveHybridAlpha(query string, alpha float32, adaptive bool) float32 {
	if !adaptive || alpha <= 0 || alpha >= 1 {
		return alpha
	}
	if IsIdentifierQuery(query) {
		if alpha > adaptiveAlphaIdentifierCap {
			return adaptiveAlphaIdentifierCap
		}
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
