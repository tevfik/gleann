package store

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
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

// MonthName is the name of a month, from 1, in Turkish or in English.
func MonthName(month int, turkish bool) string {
	en, tr, _ := strings.Cut(months[month-1], " ")
	if turkish {
		return tr
	}
	return en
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

// textDate finds 14.05.2023, 14/5/2023, 2023-05-14 and 05/2023 in a text, and
// 2023-05-14T of a time stamp.
var textDate = regexp.MustCompile(`\b(?:(\d{1,2})[./-](\d{1,2})[./-](?:19|20)\d\d\b|(?:19|20)\d\d[./-](\d{1,2})[./-]\d{1,2}(?:T|\b)|(\d{1,2})[./](?:19|20)\d\d\b)`)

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
		day, _ = strconv.Atoi(strings.TrimSuffix(m[0][strings.LastIndexAny(m[0], "./-")+1:], "T"))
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
		return withWords(date, day, named[month], year)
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
		return withWords(date, day, MonthName(month, turkish), year)
	})
}

// withWords is "14.05.2023 (14 mayıs 2023)" for a match of textDate.
func withWords(date string, day int, month, year string) string {
	words := month + " " + year
	if day > 0 {
		words = strconv.Itoa(day) + " " + words
	}
	if d, ok := strings.CutSuffix(date, "T"); ok {
		return d + " (" + words + ") T"
	}
	return date + " (" + words + ")"
}

// textMonths names the months of the dates that a document writes in digits, so
// that they are found by the word search. The day comes first when it can.
func textMonths(text string, kind analysis.Kind) string {
	if kind != analysis.KindProse || !hasYear(text) {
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
// and for documents those of its name, the months in its dates, its numbers in one
// form (numberForms) and its days and months in one (textDays).
func LexTokens(an analysis.Analyzer, source, text string, kind analysis.Kind) string {
	var words strings.Builder
	words.WriteString(an.TokenString(PassageName(source, kind)+"\n"+text+textMonths(text, kind)+textNumbers(text, kind), kind))
	mark := " "
	if kind != analysis.KindProse {
		mark += codeDay
	}
	seen := map[string]bool{}
	add := func(w string) {
		if !seen[w] {
			seen[w] = true
			words.WriteString(mark + w)
		}
	}
	for _, d := range textDays(PassageName(source, kind) + "\n" + text) {
		add(d.word)
		add(d.word[:7])
	}
	if d, ok := ReadName(source); ok && d.Month > 0 && d.Year > 0 {
		add(fmt.Sprintf("%d_%02d", d.Year, d.Month))
		if d.Day > 0 && d.Day < 32 {
			add(fmt.Sprintf("%d_%02d_%02d", d.Year, d.Month, d.Day))
		}
	}
	return words.String()
}

// LexIdentity is what the lexical rows were made with: the analyzer, and that
// they hold the names of documents, days and months. It is kept in meta.analyzer;
// rows of another identity are written again from the stored passages.
func LexIdentity(an analysis.Analyzer) string { return an.Identity() + "+names+days" }

// wordDate finds 14 May 2023, 14. Mayıs 2023, 14th of May, 2023, May 14, 2023 and
// May 2023, also with the spaces of Word and PDF files that do not break a line.
var wordDate = regexp.MustCompile(strings.ReplaceAll(
	`(?:\b(\d{1,2})(?:\.|st|nd|rd|th)?_+(?:of_+)?)?(\pL{3,})[.,]?_+(?:(\d{1,2})(?:st|nd|rd|th)?,?_+)?((?:19|20)\d\d)`,
	"_", `[\s\x{00A0}\x{202F}]`))

// textDay is a day or a month in a text.
type textDay struct {
	start, end int
	word       string // 2023_05_14 or 2023_05, one word of the index for every way to write it
}

// hasYear reports whether a text can hold a date. Most source code does not, and the
// patterns are slow.
func hasYear(text string) bool {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for i := 3; i < len(text); i++ {
		if digit(text[i]) && digit(text[i-1]) && (text[i-3] == '2' && text[i-2] == '0' || text[i-3] == '1' && text[i-2] == '9') {
			return true
		}
	}
	return false
}

// codeDay is before a day in source code, so that HoldsDay tells it from one in a
// document.
const codeDay = "code_"

// textDays finds the days and months in a text, however they are written.
func textDays(text string) (days []textDay) {
	if !hasYear(text) {
		return nil
	}
	add := func(at []int, day, month int, year string) {
		switch {
		case month == 0:
		case day > 0 && day < 32:
			days = append(days, textDay{at[0], at[1], fmt.Sprintf("%s_%02d_%02d", year, month, day)})
		case day == 0:
			days = append(days, textDay{at[0], at[1], fmt.Sprintf("%s_%02d", year, month)})
		}
	}
	part := func(at []int, i int) string {
		if at[2*i] < 0 {
			return ""
		}
		return text[at[2*i]:at[2*i+1]]
	}
	for _, at := range textDate.FindAllStringSubmatchIndex(text, -1) {
		day, month, year := dateParts([]string{part(at, 0), part(at, 1), part(at, 2), part(at, 3), part(at, 4)})
		add(at, day, month, year)
	}
	for _, at := range wordDate.FindAllStringSubmatchIndex(text, -1) {
		day, _ := strconv.Atoi(cmp.Or(part(at, 1), part(at, 3)))
		add(at, day, MonthOf(part(at, 2)), part(at, 4))
	}
	slices.SortStableFunc(days, func(a, b textDay) int { return cmp.Compare(a.start, b.start) })
	return days
}

// HoldsDay reports whether a document, not source code, holds a day.
func (s *Store) HoldsDay(ctx context.Context, year, month, day int) (bool, error) {
	return s.HasWord(ctx, []string{fmt.Sprintf("%d_%02d_%02d", year, month, day)})
}

// maxDatePassages is how many passages with the words of a month are read to see
// whether they hold it.
const maxDatePassages = 200

// HoldsMonth reports whether a document, not source code, holds a month, or a year
// when month is 0. q are its words.
func (s *Store) HoldsMonth(ctx context.Context, q LexQuery, year, month int) (bool, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT p.source, p.text FROM lex JOIN passages p ON p.id = lex.rowid
		WHERE lex MATCH ? AND p.kind = ? LIMIT ?`, analysis.MatchExprAND(q.groups()), analysis.KindProse, maxDatePassages)
	if err != nil {
		return false, fmt.Errorf("looking for %q in the documents: %w", q.Text, err)
	}
	defer rows.Close()
	wanted := Day{Year: year, Month: month}
	for rows.Next() {
		var source, text string
		if err := rows.Scan(&source, &text); err != nil {
			return false, fmt.Errorf("looking for %q in the documents: %w", q.Text, err)
		}
		if d, ok := ReadName(source); month == 0 || ok && d.Month == month && d.Year == year {
			return true, nil
		}
		if slices.ContainsFunc(Days(PassageName(source, analysis.KindProse)+"\n"+text), wanted.Holds) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Day is a day, or a month when Day is 0.
type Day struct{ Year, Month, Day int }

// FoundDay is a day in a text and where it stands.
type FoundDay struct {
	Start, End int
	Day
}

// FindDays finds the days and months that a text names, each with its year, in their
// order.
func FindDays(text string) (days []FoundDay) {
	for _, d := range textDays(text) {
		parts := strings.Split(d.word, "_")
		found := FoundDay{Start: d.start, End: d.end}
		found.Year, _ = strconv.Atoi(parts[0])
		found.Month, _ = strconv.Atoi(parts[1])
		if len(parts) > 2 {
			found.Day.Day, _ = strconv.Atoi(parts[2])
		}
		days = append(days, found)
	}
	return days
}

// Days are the days that FindDays finds.
func Days(text string) []Day {
	var days []Day
	for _, d := range FindDays(text) {
		days = append(days, d.Day)
	}
	return days
}

// Holds reports whether other is this day, or in this month.
func (d Day) Holds(other Day) bool {
	return d.Year == other.Year && d.Month == other.Month && (d.Day == 0 || d.Day == other.Day)
}
