package gleann

import (
	"context"
	"math"
	"slices"
)

// resultWords is what the words of the query are worth in one result, for ranking
// it together with those of other indexes (scoresTogether).
type resultWords struct {
	in    *indexWords
	share map[string]float64 // store.WordShare.Share of this result, by word
}

// indexWords is how often one index holds the words of the query.
type indexWords struct {
	index    string
	rows     int64
	passages map[string]int64
}

// fillWords notes on the results what the words of the query are worth in them.
// An index without a persisted word index leaves it out.
func (s *LeannSearcher) fillWords(ctx context.Context, query string, results []SearchResult) {
	f, ok := s.scorer.(*FTSScorer)
	if !ok || len(results) == 0 {
		return
	}
	ids := make([]int64, len(results))
	for i, r := range results {
		ids[i] = r.ID
	}
	rowids, err := f.rowIDs(ctx, ids)
	if err != nil {
		return
	}
	rows, words, err := f.store.WordShares(ctx, f.lexQuery(query), rowids)
	if err != nil {
		return
	}
	in := &indexWords{index: s.meta.Name, rows: rows, passages: make(map[string]int64, len(words))}
	for _, w := range words {
		in.passages[w.Word] = max(in.passages[w.Word], w.Passages)
	}
	for i := range results {
		share := make(map[string]float64, len(words))
		for _, w := range words {
			if v, ok := w.Share[rowids[i]]; ok {
				share[w.Word] = max(share[w.Word], v)
			}
		}
		results[i].words = &resultWords{in: in, share: share}
	}
}

// scoresTogether returns BM25 scores of results of several indexes as if the
// indexes were one: how rare a word is counts over all of them. In an index of two
// passages no word is rare, so by its own count a name that only it holds is worth
// less there than "the" is in a large one. A result without words of the query
// gets 0. rare is the best of the results that hold a word which is rare in all of
// the indexes together (as in queryFusion), -1 without one. ok is false when a result does not say what its words
// are worth, or when all are from one index (mergeTwoQueries).
func scoresTogether(results []SearchResult) (scores []float32, rare int, ok bool) {
	// An index searched in two languages (searchBoth) comes with the counts of two queries.
	counts := make(map[*indexWords]bool)
	rowsOf := make(map[string]int64)
	for _, r := range results {
		if r.words == nil {
			return nil, -1, false
		}
		counts[r.words.in] = true
		rowsOf[r.words.in.index] = r.words.in.rows
	}
	if len(rowsOf) < 2 {
		return nil, -1, false
	}
	var rows int64
	for _, n := range rowsOf {
		rows += n
	}
	type indexWord struct{ index, word string }
	held := make(map[indexWord]int64)
	for in := range counts {
		for word, n := range in.passages {
			at := indexWord{in.index, word}
			held[at] = max(held[at], n)
		}
	}
	passages := make(map[string]int64)
	for at, n := range held {
		passages[at.word] += n
	}
	scores, rare = make([]float32, len(results)), -1
	for i, r := range results {
		var sum float64
		holds := false
		for word, share := range r.words.share {
			n := passages[word]
			sum += share * math.Log(1+(float64(rows-n)+0.5)/(float64(n)+0.5))
			holds = holds || n <= rareTermPassages && n*rareTermShare <= rows
		}
		scores[i] = float32(sum)
		if holds && (rare < 0 || scores[i] > scores[rare]) {
			rare = i
		}
	}
	return scores, rare, true
}

// rareSeat is the last place that the best passage with a rare word can get.
const rareSeat = 3

// seatRare raises the score of result i, if it is behind place rareSeat, to just
// above the one there. By ranks alone a passage that is far away by its vector can
// drop out of the results although only it holds the name that was asked for. It
// gets a place and not the lead: the rare word can be from the question before.
func seatRare(scores []float32, i int) {
	sorted := slices.Clone(scores)
	slices.Sort(sorted)
	slices.Reverse(sorted)
	if len(sorted) >= rareSeat && scores[i] < sorted[rareSeat-1] {
		scores[i] = math.Nextafter32(sorted[rareSeat-1], 2)
	}
}
