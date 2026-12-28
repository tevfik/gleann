package store

import (
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/tevfik/gleann/internal/analysis"
)

// maxNameRunes bounds what PassageName keeps of a path: its end.
const maxNameRunes = 160

// PassageName is the path of a document as words, put before its passages for
// the word search, the vectors and the reranker. The text of a bill rarely says
// that it is one; the file is called "Bills/2023-05 electricity.pdf". Source code
// gets none ("" for every kind but prose): the chunks of code name their file.
//
// source is the path in the index, relative to the indexed directory. A year and
// month in it is also written with the name of the month, in the languages with
// word rules of their own.
func PassageName(source string, kind analysis.Kind) string {
	if kind != analysis.KindProse || source == "" {
		return ""
	}
	name := []rune(pathWords(source))
	if len(name) > maxNameRunes {
		name = name[len(name)-maxNameRunes:]
	}
	return string(name) + monthNames(string(name))
}

// pathWords is a path without its extension, with spaces between its parts.
func pathWords(source string) string {
	return strings.Join(strings.FieldsFunc(strings.TrimSuffix(source, path.Ext(source)), func(r rune) bool {
		return r == '_' || r == '/' || r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// word finds something a person may have written in a name, unlike in
// "f_001" or "en/s0042", which only blur a vector.
var word = regexp.MustCompile(`\pL{3}`)

// WithName puts the name of the document before a passage of it, for the vectors
// and the reranker, when the name has words.
func WithName(source string, kind analysis.Kind, text string) string {
	if name := PassageName(source, kind); word.MatchString(name) {
		return name + "\n" + text
	}
	return text
}

// yearMonth finds 2023-05, 2023.05.14, 20230514, 14.05.2023 and 05.2023 in a name.
var yearMonth = regexp.MustCompile(`(?:^|\D)(?:((?:19|20)\d\d)[-. ]?(0[1-9]|1[0-2])(?:[-. ]?([0-3]\d))?|([0-3]?\d)[-. ](0?[1-9]|1[0-2])[-. ]((?:19|20)\d\d)|(0[1-9]|1[0-2])[-.]((?:19|20)\d\d))(?:\D|$)`)

var months = [12]string{
	"January Ocak", "February Şubat", "March Mart", "April Nisan", "May Mayıs", "June Haziran", "July Temmuz",
	"August Ağustos", "September Eylül", "October Ekim", "November Kasım", "December Aralık",
}

// monthNames is " (May Mayıs 2023)" for a name with a year and a month in digits.
func monthNames(name string) string {
	m := yearMonth.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	month, _ := strconv.Atoi(m[2] + m[5] + m[7])
	return " (" + months[month-1] + " " + m[1] + m[6] + m[8] + ")"
}

// textDate finds 14.05.2023, 14/5/2023, 2023-05-14 and 05/2023 in a text.
var textDate = regexp.MustCompile(`\b(?:(\d{1,2})[./-](\d{1,2})[./-](?:19|20)\d\d|(?:19|20)\d\d[./-](\d{1,2})[./-]\d{1,2}|(\d{1,2})[./](?:19|20)\d\d)\b`)

// dateParts are the day, the month and the year of a match of textDate; the day is
// 0 when it has none, the month is 0 when it is no date.
func dateParts(m []string) (day, month int, year string) {
	switch {
	case m[1] != "":
		day, _ = strconv.Atoi(m[1])
		month, _ = strconv.Atoi(m[2])
		if month > 12 { // 05/14/2023
			day, month = month, day
		}
		year = m[0][len(m[0])-4:]
	case m[3] != "":
		month, _ = strconv.Atoi(m[3])
		day, _ = strconv.Atoi(m[0][strings.LastIndexAny(m[0], "./-")+1:])
		year = m[0][:4]
	default:
		month, _ = strconv.Atoi(m[4])
		year = m[0][len(m[0])-4:]
	}
	if month > 12 {
		month = 0
	}
	return day, month, year
}

// queryWord finds the words that can name a month.
var queryWord = regexp.MustCompile(`\pL{3,}`)

// SpellDates writes the dates of a passage that are in a month the query names in
// the words of the query: "14.05.2023 (14 mayıs 2023)" for "mayıs 2023 faturası". A
// reranker does not take 05 for mayıs. Other queries leave the text as it is.
func SpellDates(query, text string) string {
	var named [13]string
	any := false
	for _, w := range queryWord.FindAllString(query, -1) {
		if m := MonthOf(w); m > 0 {
			named[m], any = w, true
		}
	}
	if !any {
		return text
	}
	return textDate.ReplaceAllStringFunc(text, func(date string) string {
		day, month, year := dateParts(textDate.FindStringSubmatch(date))
		if named[month] == "" {
			return date
		}
		words := named[month] + " " + year
		if day > 0 {
			words = strconv.Itoa(day) + " " + words
		}
		return date + " (" + words + ")"
	})
}

// SpellQueryDates writes the name of the month next to a date in digits in a
// query: "13.08.2023 (13 Ağustos 2023) fişi".
func SpellQueryDates(query string, turkish bool) string {
	return textDate.ReplaceAllStringFunc(query, func(date string) string {
		day, month, year := dateParts(textDate.FindStringSubmatch(date))
		if month == 0 {
			return date
		}
		name, tr, _ := strings.Cut(months[month-1], " ")
		if turkish {
			name = tr
		}
		words := name + " " + year
		if day > 0 {
			words = strconv.Itoa(day) + " " + words
		}
		return date + " (" + words + ")"
	})
}

// textMonths names the months of the dates that a document writes in digits, so
// that they are found by the word search. The day comes first when it can.
func textMonths(text string, kind analysis.Kind) string {
	if kind != analysis.KindProse {
		return ""
	}
	var names strings.Builder
	var seen [13]bool
	for _, m := range textDate.FindAllStringSubmatch(text, -1) {
		if _, month, _ := dateParts(m); month > 0 && !seen[month] {
			seen[month] = true
			names.WriteString(" " + months[month-1])
		}
	}
	return names.String()
}

// LexTokens is what the lexical index stores of a passage: the words of its text,
// and for documents those of its name, the months in its dates and its numbers in
// one form (numberForms).
func LexTokens(an analysis.Analyzer, source, text string, kind analysis.Kind) string {
	return an.TokenString(PassageName(source, kind)+"\n"+text+textMonths(text, kind)+textNumbers(text, kind), kind)
}

// LexIdentity is what the lexical rows were made with: the analyzer, and that
// they hold the names of documents and months. It is kept in meta.analyzer; rows of
// another identity are written again from the stored passages.
func LexIdentity(an analysis.Analyzer) string { return an.Identity() + "+names" }
