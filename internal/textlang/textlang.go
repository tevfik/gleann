// Package textlang tells Turkish and English questions apart.
package textlang

import (
	"strings"
	"unicode"
)

// What Detect answers.
const (
	Turkish = "tr"
	English = "en"
	Other   = ""
)

// turkishWords are common Turkish words that are not words of another language gleann meets often. Compared
// on the lower-cased word, with and without Turkish diacritics.
var turkishWords = wordSet("bir", "ve", "veya", "bu", "ile", "icin", "için", "nedir", "nasil", "nasıl", "neden", "nerede", "nerededir", "neydi", "neler", "kimdir", "kimler",
	"hangi", "kac", "kaç", "midir", "mıdır", "degil", "değil", "gibi", "kadar", "daha", "evet", "hayir", "hayır", "lutfen", "lütfen",
	"merhaba", "hakkinda", "hakkında", "olarak", "cok", "çok", "belge", "anlat", "acikla", "açıkla")

// englishWords are common English words that no other language gleann meets often shares: not "is", "was",
// "will", "of", "can", "has", "it", "to", "for", "in" (words of German, Dutch, Turkish, Danish, Italian ...).
var englishWords = wordSet("the", "what", "which", "where", "when", "why", "how", "does", "are", "were", "with", "this",
	"that", "these", "those", "from", "about", "would", "could", "should", "have", "you", "your", "please", "there",
	"their", "they", "tell", "explain", "between", "into", "and", "who",
	// Imperative and quantity questions about documents ("Summarize the report", "List the risks", "How many ...",
	// "According to the document, ..."): with the neutral rule some small models answered them in another language.
	"according", "summarize", "summarise", "many", "much", "its", "our", "above", "below", "list", "show", "shows")

// IsEnglishWord reports whether a lower-case word is a common English one that is
// not a word of Turkish or another language gleann meets often.
func IsEnglishWord(word string) bool { return englishWords[word] }

// foreignWords are common words of other languages with ç, ö or ü: German, French, Portuguese, Swedish, Hungarian.
// None is a Turkish word ("der", "en" and "az" are).
var foreignWords = wordSet("die", "das", "und", "ist", "nicht", "wie", "für", "über", "können", "müssen", "welche", "warum",
	"wann", "eine", "einen", "mit", "sind", "wird", "werden", "kann", "les", "des", "est", "une", "que", "qui", "dans",
	"pour", "avec", "uma", "para", "com", "och", "att", "hur", "för", "inte", "som", "hogy", "egy", "nem")

func wordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// Detect tells the language of a short text such as a question. Turkish: any of ğ ş ı İ, or at least two of
// ç ö ü, or a common Turkish word. English: letters of the Latin alphabet only and at least two common English
// words. Words are cut at every non-letter, and what follows an apostrophe is dropped, so "I've" is "i" and not a
// Turkish "ve". Everything else: Other. The letters ç ö ü alone do not count for Turkish beside a letter Turkish does
// not have (ä, ß, é ...) or a common word of a language that has them too (foreignWords).
func Detect(text string) string {
	var diacritic, soft int
	var words []string
	asciiOnly, foreign := true, false
	var cur strings.Builder
	skipping := false
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, r := range text {
		switch r {
		case 'ğ', 'Ğ', 'ş', 'Ş', 'ı', 'İ':
			diacritic++
		case 'ç', 'Ç', 'ö', 'Ö', 'ü', 'Ü':
			soft++
		}
		if r > unicode.MaxASCII && unicode.IsLetter(r) {
			asciiOnly = false
			foreign = foreign || !strings.ContainsRune("ğĞşŞıİçÇöÖüÜâÂîÎûÛ", r)
		}
		switch {
		case r == '\'' || r == '’':
			flush()
			skipping = true
		case unicode.IsLetter(r):
			if !skipping {
				cur.WriteRune(unicode.ToLower(r))
			}
		default:
			flush()
			skipping = false
		}
	}
	flush()
	for _, w := range words {
		foreign = foreign || foreignWords[w]
	}
	if diacritic > 0 || soft >= 2 && !foreign {
		return Turkish
	}
	var en int
	seen := map[string]bool{}
	for _, w := range words {
		if turkishWords[w] {
			return Turkish
		}
		if englishWords[w] && !seen[w] {
			seen[w] = true
			en++
		}
	}
	if asciiOnly && en >= 2 {
		return English
	}
	return Other
}
