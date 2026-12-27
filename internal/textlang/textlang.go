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
var turkishWords = wordSet("bir", "ve", "veya", "bu", "ile", "icin", "için", "nedir", "nasil", "nasıl", "neden", "nerede",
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
// Turkish "ve". Everything else: Other. A German question with two umlauts is taken for Turkish: ü and ö alone
// cannot tell them apart.
func Detect(text string) string {
	var diacritic, soft int
	var words []string
	asciiOnly := true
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
	if diacritic > 0 || soft >= 2 {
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
