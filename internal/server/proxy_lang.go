package server

import (
	"regexp"
	"strings"

	"github.com/tevfik/gleann/internal/textlang"
)

// Language of the pass-through intro. Without proxy_context_intro the sentence that opens the context follows the
// language of the user's question: Turkish and English are recognised, anything else keeps the generic English
// sentence and the language-neutral rule.

const (
	langOther   = textlang.Other
	langTurkish = textlang.Turkish
	langEnglish = textlang.English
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

// detectQuestionLanguage looks at question only (the caller passes the user's last message, never a system message
// the client attached), without its attachments (see attachmentPattern).
func detectQuestionLanguage(question string) string {
	return textlang.Detect(attachmentPattern.ReplaceAllString(question, " "))
}
