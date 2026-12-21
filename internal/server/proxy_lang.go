package server

import (
	"regexp"
	"strings"
	"unicode"
)

// Language of the pass-through intro. Without proxy_context_intro the sentence that opens the context follows the
// language of the user's question: Turkish and English are recognised, anything else keeps the generic English
// sentence and the language-neutral rule.

const (
	langOther   = ""
	langTurkish = "tr"
	langEnglish = "en"
)

const (
	// passthroughContextTR is the whole Turkish default text before the passages: sentence, rule and label.
	passthroughContextTR = "Kullanıcının belgelerinden alınan aşağıdaki bağlamı kullanarak yanıt ver. " +
		"Bağlam yanıtı içermiyorsa bunu belirt. Kullanıcının sorusunun dilinde (Türkçe) yanıt ver.\n\nBağlam:\n"
	passthroughLanguageRuleEN      = "Answer in English, the language of the user's question."
	passthroughLanguageRuleGeneric = "Answer in the language of the user's question."
)

// languageRuleFor ends an English or generic intro, and a configured one whatever its language: English names the
// language, everything else (Turkish included, since the configured text may be in any language) keeps the neutral
// rule.
func languageRuleFor(lang string) string {
	if lang == langEnglish {
		return passthroughLanguageRuleEN
	}
	return passthroughLanguageRuleGeneric
}

// attachmentPattern matches what clients put into a message besides the question: <document ...>...</document>
// blocks and whole lines that are one [bracketed] tag.
var attachmentPattern = regexp.MustCompile(`(?s)<document\b[^>]*>.*?</document>|(?m)^\[[^\n]*\]$`)

// retrievalQuery returns the user's question without attached <document> cards
// or bracketed tag lines so document card text does not drown out the actual
// query during retrieval. Falls back to the raw message if stripping leaves
// nothing behind.
func retrievalQuery(question string) string {
	cleaned := strings.Join(strings.Fields(attachmentPattern.ReplaceAllString(question, " ")), " ")
	if cleaned == "" {
		return question
	}
	return cleaned
}

// turkishWords are common Turkish words that are not words of another language this proxy meets often. Compared
// on the lower-cased word, with and without Turkish diacritics.
var turkishWords = wordSet("bir", "ve", "veya", "bu", "ile", "icin", "için", "nedir", "nasil", "nasıl", "neden", "nerede",
	"hangi", "kac", "kaç", "midir", "mıdır", "degil", "değil", "gibi", "kadar", "daha", "evet", "hayir", "hayır", "lutfen", "lütfen",
	"merhaba", "hakkinda", "hakkında", "olarak", "cok", "çok", "belge", "anlat", "acikla", "açıkla")

// englishWords are common English words that no other language the proxy meets often shares: not "is", "was",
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

// detectQuestionLanguage looks at question only (the caller passes the user's last message, never a system message
// the client attached), without its attachments (see attachmentPattern). Turkish: any of ğ ş ı İ, or at least two of
// ç ö ü, or a common Turkish word. English: letters of the Latin alphabet only and at least two common English
// words. Words are cut at every non-letter, and what follows an apostrophe is dropped, so "I've" is "i" and not a
// Turkish "ve". Everything else: langOther. A German question with two umlauts is taken for Turkish: ü and ö alone
// cannot tell them apart; the Turkish default is only used when no intro is configured.
func detectQuestionLanguage(question string) string {
	question = attachmentPattern.ReplaceAllString(question, " ")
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
	for _, r := range question {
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
		return langTurkish
	}
	var en int
	seen := map[string]bool{}
	for _, w := range words {
		if turkishWords[w] {
			return langTurkish
		}
		if englishWords[w] && !seen[w] {
			seen[w] = true
			en++
		}
	}
	if asciiOnly && en >= 2 {
		return langEnglish
	}
	return langOther
}
