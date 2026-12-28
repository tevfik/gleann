package store

import (
	"context"
	"math"
	"strings"

	"github.com/tevfik/gleann/internal/analysis"
)

// RowScorer tells how much of a query a table passage holds in one row.
type RowScorer struct {
	an      analysis.Analyzer
	words   [][]string // the words of the query that the index knows, with their forms
	weights []float64  // rare words count more
	total   float64
	unknown float64 // the weight of the words that it does not know
}

// NewRowScorer prepares q for RowScorer.Share.
func (s *Store) NewRowScorer(ctx context.Context, q LexQuery) (*RowScorer, error) {
	rows, err := s.lexRowCount(ctx)
	if err != nil {
		return nil, err
	}
	r := &RowScorer{an: q.Analyzer}
	unknown := 0
	for _, forms := range q.groups() {
		var most int64
		for _, form := range forms {
			n, err := s.docFreq(ctx, form)
			if err != nil {
				return nil, err
			}
			most = max(most, n)
		}
		if most > 0 {
			w := math.Log(1 + float64(rows)/float64(most))
			r.words, r.weights, r.total = append(r.words, forms), append(r.weights, w), r.total+w
		} else {
			unknown++
		}
	}
	// For Holds a word that no passage holds counts like the others: who is not in the index is
	// not somebody else with the same surname.
	if len(r.words) > 0 {
		r.unknown = r.total / float64(len(r.words)) * float64(unknown)
	}
	return r, nil
}

// Share is the part of the words of the query, by their weight, that the best row
// of a Markdown table holds together with the header of the table, the text above
// it and the name of the file.
func (r *RowScorer) Share(source, text string) float64 {
	if r.total == 0 {
		return 0
	}
	above := make([]bool, len(r.words))
	r.find(source, "", above)
	best, header := 0.0, true
	row := make([]bool, len(r.words))
	for line := range strings.Lines(text) {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			r.find("", line, above)
			continue
		}
		if header {
			r.find("", line, above)
			header = false
			continue
		}
		copy(row, above)
		r.find("", line, row)
		best = max(best, r.weigh(row))
	}
	return max(best, r.weigh(above)) / r.total
}

// Any reports whether the index knows a word of the query.
func (r *RowScorer) Any() bool { return r.total > 0 }

// Holds is the part of the words of the query, by their weight, that text holds.
func (r *RowScorer) Holds(text string) float64 {
	if r.total == 0 {
		return 0
	}
	found := make([]bool, len(r.words))
	r.find("", text, found)
	return r.weigh(found) / (r.total + r.unknown)
}

func (r *RowScorer) weigh(found []bool) (sum float64) {
	for i, ok := range found {
		if ok {
			sum += r.weights[i]
		}
	}
	return sum
}

// find marks in found the words that text or the name of source holds.
func (r *RowScorer) find(source, text string, found []bool) {
	tokens := strings.Fields(LexTokens(r.an, source, text, analysis.KindProse))
	for i, forms := range r.words {
		for _, form := range forms {
			if found[i] {
				break
			}
			start, prefix := strings.CutSuffix(form, analysis.PrefixMark)
			for _, tok := range tokens {
				if tok == form || prefix && strings.HasPrefix(tok, start) {
					found[i] = true
					break
				}
			}
		}
	}
}
