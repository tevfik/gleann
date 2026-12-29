package gleann

import (
	"regexp"
	"strings"
)

// queryParts are the words and the numbers of a query.
var queryParts = regexp.MustCompile(`\pL+|\d+`)

// foldLetters writes the Turkish letters that keyboards without them leave out.
var foldLetters = strings.NewReplacer("ç", "c", "ğ", "g", "ı", "i", "i̇", "i", "ö", "o", "ş", "s", "ü", "u")

// foldWord is a word in small letters, without the Turkish ones.
func foldWord(w string) string { return foldLetters.Replace(strings.ToLower(w)) }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
