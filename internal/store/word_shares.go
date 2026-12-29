package store

import (
	"context"
	"math"
	"strings"

	"github.com/tevfik/gleann/internal/analysis"
)

// WordShare is what a query word is worth in an index, taken apart so that it can
// be weighed again over several indexes.
type WordShare struct {
	Word     string
	Passages int64 // passages of the index that hold the word
	// Share is the word's BM25 score in a passage (by lex rowid) without the weight
	// for how rare the word is in this index: 0 to 2.2, more when the passage has
	// the word often or is short.
	Share map[int64]float64
}

// FTS5's bm25() has k1 = 1.2, so a share is below k1+1. minShare is that of a word
// that stands once in a passage about ten times as long as the others. The limits
// keep a share sensible when the counters of FTS5 are off (Worn).
const minShare, maxShare = 0.2, 2.2

// WordShares returns the number of passages in the lexical index and the share of
// each word of the query in the passages ids. Words that no passage holds are left out.
func (s *Store) WordShares(ctx context.Context, q LexQuery, ids []int64) (rows int64, words []WordShare, err error) {
	if rows, err = s.lexRowCount(ctx); err != nil {
		return 0, nil, err
	}
	for _, group := range q.groups() {
		w := WordShare{Share: make(map[int64]float64)}
		for _, form := range group {
			if form == "" {
				continue
			}
			if w.Word == "" {
				w.Word = strings.TrimSuffix(form, analysis.PrefixMark)
			}
			n, err := s.docFreq(ctx, form)
			if err != nil {
				return 0, nil, err
			}
			if n == 0 {
				continue
			}
			w.Passages = max(w.Passages, min(n, rows))
			scores := make(map[int64]float32)
			if err := s.scoreExpr(ctx, analysis.MatchExpr([][]string{{form}}), ids, scores); err != nil {
				return 0, nil, err
			}
			// The weight as FTS5 has it: next to nothing for a word in half of the passages.
			weight := math.Log((float64(rows-min(n, rows)) + 0.5) / (float64(n) + 0.5))
			if weight <= 0 {
				weight = 1e-6
			}
			for id, score := range scores {
				w.Share[id] = max(w.Share[id], min(max(float64(score)/weight, minShare), maxShare))
			}
		}
		if w.Passages > 0 {
			words = append(words, w)
		}
	}
	return rows, words, nil
}
