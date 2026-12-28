package store

import (
	"path"
	"regexp"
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
	p := strings.TrimSuffix(source, path.Ext(source))
	name := []rune(strings.Join(strings.FieldsFunc(p, func(r rune) bool {
		return r == '_' || r == '/' || r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r)
	}), " "))
	if len(name) > maxNameRunes {
		name = name[len(name)-maxNameRunes:]
	}
	return string(name) + monthNames(string(name))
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

// yearMonth finds 2023-05, 2023.05.14, 20230514 and 14.05.2023 in a name.
var yearMonth = regexp.MustCompile(`(?:^|\D)(?:((?:19|20)\d\d)[-. ]?(0[1-9]|1[0-2])(?:[-. ]?[0-3]\d)?|[0-3]?\d[-. ](0?[1-9]|1[0-2])[-. ]((?:19|20)\d\d))(?:\D|$)`)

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
	year, month := m[1]+m[4], strings.TrimPrefix(m[2]+m[3], "0")
	i := int(month[0] - '1')
	if len(month) == 2 {
		i = 9 + int(month[1]-'0')
	}
	return " (" + months[i] + " " + year + ")"
}

// LexTokens is what the lexical index stores of a passage.
func LexTokens(an analysis.Analyzer, source, text string, kind analysis.Kind) string {
	return an.TokenString(PassageName(source, kind)+"\n"+text, kind)
}

// LexIdentity is what the lexical rows were made with: the analyzer, and that
// they hold the names of the documents. It is kept in meta.analyzer; rows of
// another identity are written again from the stored passages.
func LexIdentity(an analysis.Analyzer) string { return an.Identity() + "+names" }
