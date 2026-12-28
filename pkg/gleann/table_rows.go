package gleann

import (
	"context"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// tableRowWeight is how much the best row of a table counts against the place that
// the search or the reranker gave the table (0 to 1).
const tableRowWeight = 8

func isTable(r SearchResult) bool {
	t, _ := r.Metadata["is_table"].(bool)
	return t
}

// isEntry reports whether a result is a message of a mailbox, an event or a contact.
// These are like the rows of a table: all have the same fields.
func isEntry(r SearchResult) bool {
	switch strings.ToLower(filepath.Ext(resultFile(r))) {
	case ".mbox", ".ics", ".vcf":
		return true
	}
	return false
}

func isContact(r SearchResult) bool { return strings.EqualFold(filepath.Ext(resultFile(r)), ".vcf") }

func isRow(r SearchResult) bool { return isTable(r) || isEntry(r) }

// contactNamedIn finds the contacts whose whole name is in a query: "Barış Aslan
// telefon numarası" asks for Barış Aslan and not for Barış Öztürk of Aslan Ltd.
func contactNamedIn(query string) func(SearchResult) bool {
	var words []string
	for _, w := range queryParts.FindAllString(query, -1) {
		words = append(words, foldWord(w))
	}
	const maxEnding = 5 // Aslanın, Aslanlardan
	return func(r SearchResult) bool {
		if !isContact(r) {
			return false
		}
		title, _, _ := strings.Cut(r.Text, "\n")
		_, title, _ = strings.Cut(title, "> ")
		name := queryParts.FindAllString(title, -1)
		return len(name) > 0 && !slices.ContainsFunc(name, func(part string) bool {
			part = foldWord(part)
			return !slices.ContainsFunc(words, func(w string) bool {
				rest, ok := strings.CutPrefix(w, part)
				return ok && (rest == "" || len(part) > 2 && len(rest) <= maxEnding)
			})
		})
	}
}

// minEntryShare is how much of a query one entry has to hold before the entries are
// put in the order of these shares. A question in other words is left to the vectors.
const minEntryShare = 0.6

// maxTableParts is how many further passages with words of the query are looked at
// for the row, when parts of a long table are among the results.
const maxTableParts = 500

// rankTables puts the tables in results in the order of their best rows: how much
// of the query one row holds. All parts of a long table are about the same and hold
// the same words; the one asked for has them in one row. It need not be among the
// results, so the other parts of such a table are looked at too.
func (s *LeannSearcher) rankTables(ctx context.Context, query string, results []SearchResult, keep func([]SearchResult) []SearchResult) []SearchResult {
	f, ok := s.scorer.(*FTSScorer)
	if !ok || !slices.ContainsFunc(results, isRow) {
		return results
	}
	rows, err := f.store.NewRowScorer(ctx, f.lexQuery(query))
	if err != nil {
		log.Printf("rows of tables not compared: %v", err)
		return results
	}
	named := contactNamedIn(query)
	n := len(results)
	results = append(results, s.moreParts(ctx, query, results, keep)...)
	var wg sync.WaitGroup
	for part := range slices.Chunk(results, 32) {
		wg.Go(func() {
			for i, r := range part {
				if isRow(r) {
					part[i].tableRow = float32(rows.Share(resultFile(r), r.Text))
					part[i].wholeName = named(r)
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
		if isRow(r) {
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
		return have[r.ID] || !isRow(r) || parts[resultFile(r)] < 2
	}))
	for i := range found {
		found[i].Score = 0 // the last places, but for their rows
	}
	return found
}

// placeTables lets the tables in results trade places, so that those with the best
// row come first (rankTables), and likewise messages, events and contacts. Everything
// else keeps its place, and so do the scores of the places.
func placeTables(results []SearchResult) {
	share := func(r SearchResult) float32 { return r.tableRow + float32(b2i(r.entry != nil)) }
	placeRows(results, isTable, share)
	if slices.ContainsFunc(results, func(r SearchResult) bool { return isEntry(r) && r.tableRow >= minEntryShare }) {
		placeRows(results, isEntry, share)
	}
	if slices.ContainsFunc(results, func(r SearchResult) bool { return r.wholeName }) {
		placeRows(results, isContact, func(r SearchResult) float32 { return share(r) + float32(b2i(r.wholeName)) })
	}
}

// placeRows lets the results that are of a kind trade places by their share.
func placeRows(results []SearchResult, is func(SearchResult) bool, share func(SearchResult) float32) {
	var places []int
	var tables []SearchResult
	for i, r := range results {
		if is(r) {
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
		row = max(row, share(r))
	}
	value := func(r SearchResult) float32 {
		return (r.Score-low)/max(high-low, 1e-9) + tableRowWeight*share(r)/row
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
