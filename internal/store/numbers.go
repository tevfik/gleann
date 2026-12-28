package store

import (
	"cmp"
	"context"
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tevfik/gleann/internal/analysis"
)

// The numbers that documents and people write in several ways. Each has one form
// that the word index holds next to the words as written.
var (
	ibanForm = regexp.MustCompile(`(?i)[a-z]{2}\d{2}(?: ?[a-z0-9]{4}){2,7}(?: ?[a-z0-9]{1,3})?`)
	// 0531 737 54 45, +90 (531) 737-54-45, (555) 737-5445; 06 12 34 56 78;
	// 0170 1234567, 07911 123456, +49 170 1234567.
	phoneForm = regexp.MustCompile(`(?:(?:\+\d{1,3}|\b00\d{1,3}|\b90|\b0)[ .-]?)?\(?\d{3}\)?[ .-]?\d{3}[ .-]?\d{2}[ .-]?\d{2}\b` +
		`|(?:\+\d{2} ?|\b0)\d(?:[ .-]?\d{2}){4}\b|(?:\+\d{2} ?|\b0)\d{2,4}[ /-]\d{6,8}\b`)
	amountForm = regexp.MustCompile(`\b\d{1,3}(?:(?:\.\d{3})+(?:,\d{1,2})?|(?:,\d{3})+(?:\.\d{1,2})?)\b`)
	plateForm  = regexp.MustCompile(`\b\d{2}[ -]?[A-Z]{1,3}[ -]?\d{2,4}\b`)
)

// phoneDigits is how many digits of a phone number are compared, from its end:
// what is left without the country and the 0 before the area.
const phoneDigits = 9

// numberForm is a number at text[start:end] and the form that stands for it.
type numberForm struct {
	start, end int
	form       string
}

// numberForms finds such numbers in text, in their order.
func numberForms(text string) (found []numberForm) {
	for start, end := range digitRuns(text) {
		found = append(found, formsBetween(text, start, end)...)
	}
	return found
}

// digitRuns yields the parts of text that may hold such a number: words with
// digits, with a single space and short words of letters between them. The
// expressions are slow, and most text has no digits.
func digitRuns(text string) iter.Seq2[int, int] {
	return func(yield func(start, end int) bool) {
		start, end, digits := -1, 0, 0 // the run so far: from its first word to the last with a digit
		flush := func() bool {
			from, n := start, digits
			start, digits = -1, 0
			return from < 0 || n < 4 || yield(from, end)
		}
		for i := 0; i < len(text); {
			wordStart, d, other := i, 0, 0
			for i < len(text) && text[i] != ' ' && text[i] != '\n' && text[i] != '\t' {
				if text[i] >= '0' && text[i] <= '9' {
					d++
				} else {
					other++
				}
				i++
			}
			switch {
			case d > 0:
				if start < 0 {
					start = wordStart
				}
				end, digits = i, digits+d
			case other == 0 || other > 4:
				if !flush() {
					return
				}
			case start < 0 && other <= 3:
				start = wordStart // the TR of "TR 43", the + of "+ 90"
				end = i
			}
			if i < len(text) {
				if text[i] != ' ' && !flush() {
					return
				}
				i++
			}
		}
		flush()
	}
}

// formsBetween finds the numbers in text[from:to].
func formsBetween(text string, from, to int) (found []numberForm) {
	each := func(re *regexp.Regexp, form func(m string) string) {
		for _, m := range re.FindAllStringIndex(text[from:to], -1) {
			start, end := from+m[0], from+m[1]
			if joinedToNumber(text, start, end) {
				continue
			}
			if f := form(text[start:end]); f != "" {
				found = append(found, numberForm{start, end, f})
			}
		}
	}
	each(ibanForm, ibanOf)
	each(phoneForm, func(m string) string {
		if d := onlyDigits(m); len(d) >= phoneDigits {
			return d[len(d)-phoneDigits:]
		}
		return ""
	})
	each(amountForm, func(m string) string {
		// The decimals follow the other separator, which comes once.
		decimal := ","
		if m[strings.IndexAny(m, ".,")] == ',' {
			decimal = "."
		}
		whole, decimals, _ := strings.Cut(m, decimal)
		return strings.TrimSpace(onlyDigits(whole) + " " + decimals)
	})
	each(plateForm, func(m string) string {
		if n, _ := strconv.Atoi(m[:2]); n < 1 || n > 81 {
			return "" // the provinces of Turkey
		}
		return strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(m))
	})
	slices.SortStableFunc(found, func(a, b numberForm) int { return cmp.Compare(a.start, b.start) })
	return found
}

// joinedToNumber reports whether text[start:end] is a part of a longer number or
// word: 1.250.300 of 1.250.300.7.
func joinedToNumber(text string, start, end int) bool {
	alnum := func(i int) bool {
		return i >= 0 && i < len(text) && (text[i] >= '0' && text[i] <= '9' || text[i]|0x20 >= 'a' && text[i]|0x20 <= 'z')
	}
	digit := func(i int) bool { return alnum(i) && text[i] <= '9' }
	separator := func(i int) bool { return i >= 0 && i < len(text) && strings.IndexByte(".,-/", text[i]) >= 0 }
	return alnum(start-1) || alnum(end) || separator(start-1) && digit(start-2) || separator(end) && digit(end+1)
}

// longNumber reports whether a word of the index is a number of four digits or
// more that is no year.
func longNumber(word string) bool {
	if onlyDigits(word) != word || len(word) < 4 {
		return false
	}
	return len(word) > 4 || word < "1000" || word > "2100"
}

func onlyDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

// ibanOf is the account number that m starts with, without spaces, or "". What
// follows it may look like a part of it, so its check digits decide.
func ibanOf(m string) string {
	for m != "" {
		iban := strings.ToLower(strings.ReplaceAll(m, " ", ""))
		if len(iban) < 15 {
			return ""
		}
		rest := 0
		for _, r := range iban[4:] + iban[:4] {
			if r >= 'a' {
				rest = (rest*100 + int(r-'a') + 10) % 97
			} else {
				rest = (rest*10 + int(r-'0')) % 97
			}
		}
		if rest == 1 {
			return iban
		}
		m = m[:max(strings.LastIndexByte(m, ' '), 0)]
	}
	return ""
}

// textNumbers are the forms of the numbers in a document, for the word index.
func textNumbers(text string, kind analysis.Kind) string {
	if kind != analysis.KindProse {
		return ""
	}
	var forms strings.Builder
	for _, n := range numberForms(text) {
		forms.WriteString(" " + n.form)
	}
	return forms.String()
}

// NewQuery is the query that text makes for the lexical index. A number or a day in
// it that the index holds in its one form is searched as that and not by its parts:
// 05317375445 finds "0531 737 54 45", and "14 Mayıs 2023" finds 2023-05-14.
func (s *Store) NewQuery(ctx context.Context, an analysis.Analyzer, text string, opts LexQueryOptions) LexQuery {
	q := LexQuery{Analyzer: an, Options: opts}
	text = strings.ToValidUTF8(text, " ") // the places in upper are those in text
	seen := map[string]bool{}
	for _, d := range textDays(text) {
		forms := []string{codeDay + d.word, d.word} // as in code, then as in documents
		if known, err := s.HasWord(ctx, forms); err != nil || !known {
			continue
		}
		if !seen[d.word] {
			seen[d.word] = true
			q.Numbers = append(q.Numbers, forms)
		}
		if len(d.word) == len("2023_05") {
			continue // the words too: a month and its year can be written apart
		}
		text = text[:d.start] + strings.Repeat(" ", d.end-d.start) + text[d.end:]
	}
	upper := strings.Map(func(r rune) rune { // the letters of a plate
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}, text)
	var rest strings.Builder
	at := 0
	for _, n := range numberForms(upper) {
		if n.start < at {
			continue // a part of the last one
		}
		number, decimals, _ := strings.Cut(n.form, " ")
		if known, err := s.HasWord(ctx, []string{number}); err != nil || !known {
			continue
		}
		// Source code and data files hold a number as it was typed. Their form comes
		// first (analysis.Readings).
		forms := []string{number}
		if typed := compactNumber(text[n.start:n.end]); typed != number && decimals == "" {
			forms = []string{typed, number}
		}
		q.Numbers = append(q.Numbers, forms)
		rest.WriteString(text[at:n.start] + " " + decimals)
		at = n.end
	}
	q.Text = rest.String() + text[at:]
	return q
}

// groups are the words to look for, with their forms.
func (q LexQuery) groups() [][]string {
	groups := q.Analyzer.QueryTokens(q.Text)
	return append(groups, q.Numbers...)
}

// compactNumber is a number without the spaces and signs in it, in small letters.
func compactNumber(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || unicode.IsLetter(r) {
			return r
		}
		return -1
	}, s))
}
