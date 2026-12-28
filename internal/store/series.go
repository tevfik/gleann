package store

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// NamedDate is what the name of a document says about its place in a series, as
// in "Bills/2023/electricity 05.pdf" or "offer v3.docx".
type NamedDate struct {
	// Series is the name without its date and numbers: the same for every
	// document of the series.
	Series string
	// Year, Month and Day are 0 when the name does not say them.
	Year, Month, Day int
	// Version is the number after "v" or "rev" with three places for each of its
	// parts, 1010000 for v1.10, and 0 without one.
	Version int
	numbers []string
}

var (
	nameYear    = regexp.MustCompile(`(?:^|\D)((?:19|20)\d\d)(?:\D|$)`)
	nameVersion = regexp.MustCompile(`(?:^|[^\pL\d])(?:v|ver|rev|version|sürüm|revizyon)[. -]{0,2}(\d{1,3})(?:\.(\d{1,3}))?(?:\.(\d{1,3}))?(?:[^\pL\d]|$)`)
	nameNumber  = regexp.MustCompile(`\d+`)
)

// ReadName finds the date or the version in the path of a document. ok is false
// for a name with neither, or with nothing else.
func ReadName(source string) (d NamedDate, ok bool) {
	name := lowerWords(pathWords(source))
	if all := yearMonth.FindAllStringSubmatchIndex(name, -1); all != nil {
		m := all[len(all)-1] // the name of the file says it better than its folder
		part := func(i int) int {
			if m[2*i] < 0 {
				return 0
			}
			n, _ := strconv.Atoi(name[m[2*i]:m[2*i+1]])
			return n
		}
		d.Year, d.Month, d.Day = part(1)+part(6)+part(8), part(2)+part(5)+part(7), part(3)+part(4)
		start, end := len(name), 0
		for i := 2; i < len(m); i += 2 {
			if m[i] >= 0 {
				start, end = min(start, m[i]), max(end, m[i+1])
			}
		}
		name = name[:start] + " " + name[end:]
	} else if all := nameYear.FindAllStringSubmatch(name, -1); all != nil {
		d.Year, _ = strconv.Atoi(all[len(all)-1][1])
	}
	if all := nameVersion.FindAllStringSubmatchIndex(name, -1); all != nil {
		m := all[len(all)-1]
		for i := 2; i < len(m); i += 2 {
			d.Version *= 1000
			if m[i] >= 0 {
				n, _ := strconv.Atoi(name[m[i]:m[i+1]])
				d.Version += n
			}
		}
		name = nameVersion.ReplaceAllString(name, " ")
	}
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var series []string
	for i, w := range words {
		if month := MonthOf(w); month > 0 && d.Year > 0 {
			if d.Month == 0 {
				d.Month = month
				if i > 0 && len(words[i-1]) <= 2 {
					d.Day, _ = strconv.Atoi(words[i-1]) // 14 May 2023
				}
			}
			continue
		}
		for _, n := range nameNumber.FindAllString(w, -1) {
			d.numbers = append(d.numbers, strings.TrimLeft(n, "0"))
		}
		if w = nameNumber.ReplaceAllString(w, ""); w != "" {
			series = append(series, w)
		}
	}
	d.Series = strings.Join(series, " ")
	return d, d.Series != "" && (d.Year > 0 || d.Version > 0)
}

// Compare orders names by date and then by version, the oldest first.
func (d NamedDate) Compare(e NamedDate) int {
	return cmp.Or(cmp.Compare(d.Year, e.Year), cmp.Compare(d.Month, e.Month), cmp.Compare(d.Day, e.Day), cmp.Compare(d.Version, e.Version))
}

// HasNumber reports whether the name holds n, its date and version apart.
func (d NamedDate) HasNumber(n int) bool {
	for _, have := range d.numbers {
		if have == strconv.Itoa(n) {
			return true
		}
	}
	return false
}

// MonthOf is the number of the month that word names, or 0.
func MonthOf(word string) int {
	word = lowerWords(word)
	for i, m := range months {
		en, tr, _ := strings.Cut(lowerWords(m), " ")
		if word == en || word == tr || word == en[:3] {
			return i + 1
		}
	}
	return 0
}

// lowerWords lowers English and Turkish words alike: both "I" and "İ" become "i",
// and so does "ı".
func lowerWords(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 'İ' || r == 'ı' {
			return 'i'
		}
		return unicode.ToLower(r)
	}, s)
}
