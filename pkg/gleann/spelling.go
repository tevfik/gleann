package gleann

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/textlang"
)

// minTypoRunes is the shortest word that is corrected: shorter ones have too many
// neighbours that are other words.
const minTypoRunes = 5

// questionWords are Turkish words of questions, which documents often do not hold:
// "nedir" is no typing error for "nadir".
var questionWords = regexp.MustCompile(`^(?:ne(?:dir|ydi|ymis|ler\p{L}*|den\p{L}*|re\p{L}*)|kim(?:dir|di|ler\p{L}*|den|in|e|i)|hangi\p{L}*|nasil\p{L}*|kac\p{L}*|m[iu]d[iu]r|m[iu]yd[iu]|lutfen|soyle|goster|anlat|bul|listele)$`)

func isQuestionWord(word string) bool {
	return questionWords.MatchString(foldWord(word)) || textlang.IsEnglishWord(strings.ToLower(word))
}

// correctSpelling replaces the words of a query that the index does not hold by
// the word of the index they are one typing error away from. A query is left alone
// when more than one word in three is unknown and not all of these look like typing
// errors: it is in another language or about something else (foreignQuery). So are
// identifiers and words with digits.
func (s *LeannSearcher) correctSpelling(ctx context.Context, query string, opts SearchConfig) string {
	f, ok := s.scorer.(*FTSScorer)
	if !ok || len(strings.Fields(query)) == 1 && codeShaped(query) {
		return query
	}
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }
	var out strings.Builder
	var changes []string
	words, unknown := 0, 0
	foreign := 1 + len(strings.FieldsFunc(query, func(r rune) bool { return !inWord(r) }))/3
	for rest := query; rest != ""; {
		n := strings.IndexFunc(rest, inWord)
		if n < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:n])
		rest = rest[n:]
		if n = strings.IndexFunc(rest, func(r rune) bool { return !inWord(r) }); n < 0 {
			n = len(rest)
		}
		word := rest[:n]
		rest = rest[n:]
		groups := f.analyzer.QueryTokens(word)
		words += min(len(groups), 1)
		if len(groups) == 1 && !codeShaped(word) && !isQuestionWord(word) && !strings.ContainsFunc(word, unicode.IsDigit) {
			known, err := f.store.HasWord(ctx, groups[0])
			if err == nil && !known {
				unknown++
				if utf8.RuneCountInString(word) >= minTypoRunes {
					var near string
					if near, err = f.store.NearestWord(ctx, groups[0][0]); near != "" {
						changes = append(changes, fmt.Sprintf("%q for %q", near, word))
						word = near
					}
				}
				// Looking for a word like it takes long. A question with many
				// unknown words is in another language.
				if len(changes) < unknown && unknown >= foreign {
					return query
				}
			}
			if err != nil {
				log.Printf("spelling of %q not checked: %v", word, err)
				return query
			}
		}
		out.WriteString(word)
	}
	if len(changes) == 0 || len(changes) < unknown && 3*unknown > words {
		return query
	}
	opts.Status.markCorrected(changes)
	return out.String()
}
