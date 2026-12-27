package gleann

import "strings"

// maxAlsoIn is how many files with a copy of a result are named.
const maxAlsoIn = 10

// mergeCopies keeps the best of several results with the same text, such as
// the passages of backup copies of a file, and names the files of the others
// in it. results are ordered best first. Without copies they come back as
// they are, and so do all with WithSeparateCopies. Versions of a document that
// are nearly the same are merged as well (mergeSimilar).
func mergeCopies(query string, results []SearchResult, opts SearchConfig) []SearchResult {
	if opts.SeparateCopies {
		return results
	}
	return mergeSimilar(query, mergeCopiesOf(results, func(r *SearchResult) (*SearchResult, string) {
		if name := resultIndex(*r); name != "" {
			return r, name + ": " + resultFile(*r)
		}
		return r, resultFile(*r)
	}))
}

// MergeMultiSearchCopies is the merging of copies for the results of several
// indexes, ordered best first: a text that is in two of them is one result.
func MergeMultiSearchCopies(results []MultiSearchResult) []MultiSearchResult {
	return mergeCopiesOf(results, func(r *MultiSearchResult) (*SearchResult, string) {
		return &r.SearchResult, r.Index + ": " + resultFile(r.SearchResult)
	})
}

// mergeCopiesOf is mergeCopies for any type with a search result in it. of
// returns that result and the name of its file.
func mergeCopiesOf[T any](items []T, of func(*T) (*SearchResult, string)) []T {
	kept := make(map[string]int, len(items))
	out := items[:0:0]
	for i := range items {
		r, file := of(&items[i])
		text, _ := unnumberPassage(r.Text)
		text = strings.TrimSpace(text)
		at, copied := kept[text]
		if !copied || text == "" {
			kept[text] = len(out)
			out = append(out, items[i])
			continue
		}
		best, bestFile := of(&out[at])
		best.Copies += 1 + r.Copies
		if file != "" && file != bestFile && len(best.AlsoIn) < maxAlsoIn {
			best.AlsoIn = append(best.AlsoIn[:len(best.AlsoIn):len(best.AlsoIn)], file)
		}
	}
	return out
}

// resultFile is the file a result comes from, or "".
func resultFile(r SearchResult) string {
	if f, _ := r.Metadata["file"].(string); f != "" {
		return f
	}
	f, _ := r.Metadata["source"].(string)
	return f
}

// CopiesNote is a line that names the files with the same text and those with
// another version of it, or "".
func (r SearchResult) CopiesNote() string {
	var notes []string
	if len(r.AlsoIn) > 0 {
		note := "Also in: " + strings.Join(r.AlsoIn, ", ")
		if r.Copies > len(r.AlsoIn) {
			note += ", ..."
		}
		notes = append(notes, note)
	}
	if len(r.SimilarIn) > 0 {
		notes = append(notes, "Other versions (not the same text) in: "+strings.Join(r.SimilarIn, ", "))
	}
	return strings.Join(notes, "; ")
}
