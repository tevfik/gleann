package gleann

import (
	"context"
	"log"
	"slices"
	"sync"
)

// tableRowWeight is how much the best row of a table counts against the place that
// the search or the reranker gave the table (0 to 1).
const tableRowWeight = 8

func isTable(r SearchResult) bool {
	t, _ := r.Metadata["is_table"].(bool)
	return t
}

// maxTableParts is how many further passages with words of the query are looked at
// for the row, when parts of a long table are among the results.
const maxTableParts = 500

// rankTables puts the tables in results in the order of their best rows: how much
// of the query one row holds. All parts of a long table are about the same and hold
// the same words; the one asked for has them in one row. It need not be among the
// results, so the other parts of such a table are looked at too.
func (s *LeannSearcher) rankTables(ctx context.Context, query string, results []SearchResult, keep func([]SearchResult) []SearchResult) []SearchResult {
	f, ok := s.scorer.(*FTSScorer)
	if !ok || !slices.ContainsFunc(results, isTable) {
		return results
	}
	rows, err := f.store.NewRowScorer(ctx, f.lexQuery(query))
	if err != nil {
		log.Printf("rows of tables not compared: %v", err)
		return results
	}
	n := len(results)
	results = append(results, s.moreParts(ctx, query, results, keep)...)
	var wg sync.WaitGroup
	for part := range slices.Chunk(results, 32) {
		wg.Go(func() {
			for i, r := range part {
				if isTable(r) {
					part[i].tableRow = float32(rows.Share(resultFile(r), r.Text))
				}
			}
		})
	}
	wg.Wait()
	placeTables(results)
	return results[:n]
}

// moreParts returns the passages with words of the query, by their BM25 score, that
// are parts of a table of which results has two parts or more, and not in results.
func (s *LeannSearcher) moreParts(ctx context.Context, query string, results []SearchResult, keep func([]SearchResult) []SearchResult) []SearchResult {
	parts, have := map[string]int{}, map[int64]bool{}
	long := false
	for _, r := range results {
		have[r.ID] = true
		if isTable(r) {
			parts[resultFile(r)]++
			long = long || parts[resultFile(r)] > 1
		}
	}
	if !long {
		return nil
	}
	found, err := s.SearchBM25(ctx, query, maxTableParts)
	if err != nil {
		log.Printf("other parts of a table not looked at: %v", err)
		return nil
	}
	found = keep(slices.DeleteFunc(found, func(r SearchResult) bool {
		return have[r.ID] || !isTable(r) || parts[resultFile(r)] < 2
	}))
	for i := range found {
		found[i].Score = 0 // the last places, but for their rows
	}
	return found
}

// placeTables lets the tables in results trade places, so that those with the best
// row come first (rankTables). Everything else keeps its place, and so do the
// scores of the places.
func placeTables(results []SearchResult) {
	var places []int
	var tables []SearchResult
	for i, r := range results {
		if isTable(r) {
			places, tables = append(places, i), append(tables, r)
		}
	}
	if len(tables) < 2 {
		return
	}
	scores := make([]float32, len(tables))
	for i, r := range tables {
		scores[i] = r.Score
	}
	low, high, row := slices.Min(scores), slices.Max(scores), float32(1e-9)
	for _, r := range tables {
		row = max(row, r.tableRow)
	}
	value := func(r SearchResult) float32 {
		return (r.Score-low)/max(high-low, 1e-9) + tableRowWeight*r.tableRow/row
	}
	slices.SortStableFunc(tables, func(a, b SearchResult) int {
		switch va, vb := value(a), value(b); {
		case va > vb:
			return -1
		case va < vb:
			return 1
		}
		return 0
	})
	for i, at := range places {
		tables[i].Score = scores[i]
		results[at] = tables[i]
	}
}
