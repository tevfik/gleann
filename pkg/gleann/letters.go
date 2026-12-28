package gleann

import (
	"context"
	"log"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/textlang"
)

// withTurkishLetters gives a query to a Turkish index the letters it was typed
// without: "sağlık sigortası" for "saglik sigortasi". The words are found either
// way, but the embedding model and the reranker read the two differently. A query
// with any letter outside ASCII was typed on a keyboard that has them, and one in
// English has none to give back.
func (s *LeannSearcher) withTurkishLetters(ctx context.Context, query string) string {
	f, ok := s.scorer.(*FTSScorer)
	if !ok || f.analyzer.Language != textlang.Turkish ||
		strings.ContainsFunc(query, func(r rune) bool { return r >= utf8.RuneSelf && unicode.IsLetter(r) }) {
		return query
	}
	switch at := queryLanguage(query); {
	case at >= 0 && textLanguages[at].code == textlang.English,
		at < 0 && slices.ContainsFunc(strings.Fields(strings.ToLower(query)), textlang.IsEnglishWord):
		return query
	}
	var out strings.Builder
	afterApostrophe := false
	for rest := query; rest != ""; {
		n := strings.IndexFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`'"’,;?!()`, r) })
		if n == 0 {
			r, size := utf8.DecodeRuneInString(rest)
			afterApostrophe = r == '\'' || r == '’'
			out.WriteRune(r)
			rest = rest[size:]
			continue
		}
		if n < 0 {
			n = len(rest)
		}
		word := rest[:n]
		rest = rest[n:]
		if !afterApostrophe && !codeShaped(strings.TrimRight(word, ".:")) {
			bare := strings.TrimRight(word, ".:")
			written, err := f.store.TurkishLetters(ctx, bare)
			if err != nil {
				log.Printf("Turkish letters of %q not looked up: %v", bare, err)
				return query
			}
			word = written + word[len(bare):]
		}
		out.WriteString(word)
	}
	return out.String()
}
