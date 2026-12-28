package gleann

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/store"
)

const (
	// similarShare is the share of the word triples of the shorter passage
	// that the other one must have to be a version of it.
	similarShare = 0.8
	// similarMinWords: shorter passages have too little text to tell a
	// version of a document from another entry of the same form.
	similarMinWords = 25
)

// mergeSimilar keeps the best of several passages that are versions of each
// other, such as the same section in "offer.docx", "offer_v2.docx" and the PDF
// made from it, and names the files of the others in SimilarIn. Without it a
// few versions of one document take most of the places. results are ordered
// best first.
//
// Only passages of different documents are compared, never code. Documents
// made from one template (contracts, invoices) are alike too, so two passages
// stay apart when a word of the query is in only one of them, or when each of
// them has a number or a date the other one lacks.
func mergeSimilar(query string, results []SearchResult) []SearchResult {
	type entry struct {
		at   int // place in out
		file string
		p    passageWords
	}
	var (
		kept []entry
		asks []string
		out  = results[:0:0]
	)
next:
	for i, r := range results {
		file := resultFile(r)
		if file == "" || !isDocumentPassage(r.Metadata) {
			out = append(out, r)
			continue
		}
		p := wordsOf(r.Text)
		if p.n >= similarMinWords {
			for _, k := range kept {
				if k.file == file && resultIndex(out[k.at]) == resultIndex(r) || !p.similar(k.p) {
					continue
				}
				if asks == nil {
					asks = queryWords(query)
				}
				if p.differs(k.p, asks) {
					continue
				}
				best := &out[k.at]
				best.addSimilar(file)
				for _, f := range r.AlsoIn {
					best.addSimilar(f)
				}
				continue next
			}
			kept = append(kept, entry{at: len(out), file: file, p: p})
		}
		out = append(out, results[i])
	}
	return out
}

// addSimilar names file as one with a version of the passage.
func (r *SearchResult) addSimilar(file string) {
	if len(r.SimilarIn) < maxAlsoIn && file != resultFile(*r) &&
		!slices.Contains(r.SimilarIn, file) && !slices.Contains(r.AlsoIn, file) {
		r.SimilarIn = append(r.SimilarIn[:len(r.SimilarIn):len(r.SimilarIn)], file)
	}
}

// passageWords is a passage prepared for comparing: the hashes of every three
// words in a row, sorted and without repeats.
type passageWords struct {
	text    string
	n       int // words
	triples []uint64
}

func wordsOf(text string) passageWords {
	const offset, prime = 14695981039346656037, 1099511628211 // FNV-1a
	p := passageWords{text: text, triples: make([]uint64, 0, len(text)/6)}
	var before, last, h uint64 // the two words before, the word being read
	h = offset
	in := false
	end := func() {
		if p.n++; p.n >= 3 {
			// The factors keep the order of the words.
			p.triples = append(p.triples, (before*prime+last)*prime+h)
		}
		before, last, h, in = last, h, offset, false
	}
	for _, r := range text {
		switch {
		case isWordRune(r):
			h = (h ^ uint64(unicode.ToLower(r))) * prime
			in = true
		case in:
			end()
		}
	}
	if in {
		end()
	}
	slices.Sort(p.triples)
	p.triples = slices.Compact(p.triples)
	return p
}

func isWordRune(r rune) bool {
	if r < utf8.RuneSelf {
		return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func splitWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !isWordRune(r) })
}

// queryWords are the words of the query that can tell two passages apart.
func queryWords(query string) []string {
	return slices.DeleteFunc(splitWords(query), func(w string) bool { return utf8.RuneCountInString(w) < 3 })
}

// similar reports whether p and q share similarShare of the shorter one.
func (p passageWords) similar(q passageWords) bool {
	a, b := p.triples, q.triples
	need := int(similarShare*float64(min(len(a), len(b))) + 0.999)
	if need == 0 {
		return false
	}
	spare := min(len(a), len(b)) - need // how many of the shorter one may be missing
	if len(a) > len(b) {
		a, b = b, a
	}
	same, j := 0, 0
	for i, x := range a {
		for j < len(b) && b[j] < x {
			j++
		}
		if j < len(b) && b[j] == x {
			if same++; same == need {
				return true
			}
		} else if i+1-same > spare {
			return false
		}
	}
	return false
}

// differs reports whether two similar passages still say different things for
// this query (see mergeSimilar).
func (p passageWords) differs(q passageWords, asks []string) bool {
	wordsP, wordsQ := splitWords(p.text), splitWords(q.text)
	onlyP, onlyQ := missingFrom(wordsP, wordsQ), missingFrom(wordsQ, wordsP)
	for _, w := range slices.Concat(onlyP, onlyQ) {
		for _, a := range asks {
			// "Kaya" and "Kaya'nın", "contract" and "contracts"
			if utf8.RuneCountInString(w) >= 3 && (strings.HasPrefix(w, a) || strings.HasPrefix(a, w)) {
				return true
			}
		}
	}
	number := func(w string) bool { return strings.ContainsFunc(w, unicode.IsDigit) }
	if slices.ContainsFunc(onlyP, number) && slices.ContainsFunc(onlyQ, number) {
		return true
	}
	// 05.05.2026 has no number that 05.11.2026 lacks, but it is another day.
	daysP, daysQ := store.Days(p.text), store.Days(q.text)
	lacks := func(a, b []store.Day) bool {
		return slices.ContainsFunc(a, func(d store.Day) bool { return !slices.Contains(b, d) })
	}
	return lacks(daysP, daysQ) && lacks(daysQ, daysP)
}

// missingFrom returns the words of a that are not in b.
func missingFrom(a, b []string) []string {
	have := make(map[string]struct{}, len(b))
	for _, w := range b {
		have[w] = struct{}{}
	}
	var out []string
	for _, w := range a {
		if _, ok := have[w]; !ok {
			out = append(out, w)
		}
	}
	return out
}
