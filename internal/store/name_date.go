package store

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// NamedDate is the date in the name of a document, as in "Bills/2023/May/electricity.pdf",
// "minutes 14.05.2023.docx" or "scan20230514.pdf". Year, Month and Day are 0 when the
// name does not say them.
type NamedDate struct{ Year, Month, Day int }

var (
	nameYear    = regexp.MustCompile(`(?:^|\D)((?:19|20)\d\d)(?:\D|$)`)
	nameVersion = regexp.MustCompile(`(?:^|[^\pL\d])(?:v|ver|rev|version|sürüm|revizyon)[. -]{0,2}\d{1,3}(?:\.\d{1,3}){0,2}(?:[^\pL\d]|$)`)
	nameNumber  = regexp.MustCompile(`\d+`)
)

// ReadName finds the date in the path of a document. ok is false for a name without
// a year, and for one with nothing but its date and numbers.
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
	name = nameVersion.ReplaceAllString(name, " ") // "v3" is no word
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	other := false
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
		other = other || nameNumber.ReplaceAllString(w, "") != ""
	}
	return d, other && d.Year > 0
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
