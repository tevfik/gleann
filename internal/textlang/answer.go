package textlang

import "strings"

// AnswerLanguage says in which language a question is to be answered, for a
// prompt: "Turkish, the language of the question", or without a name when it is
// not clear. A model that is only told to follow the question often answers in
// the language of the passages it is given.
//
// Text from a file or a log can come before or after the words of the user, so
// the first and the last paragraph are looked at, and a language is named only
// when they do not disagree.
func AnswerLanguage(question string) string {
	const neutral = "the language of the question"
	question = strings.TrimSpace(strings.ReplaceAll(question, "\r\n", "\n"))
	first, _, _ := strings.Cut(question, "\n\n")
	last := question[strings.LastIndex(question, "\n\n")+1:]
	a, b := Detect(first), Detect(last)
	if a == Other {
		a = b
	}
	if b != Other && a != b {
		return neutral
	}
	switch a {
	case Turkish:
		return "Turkish, " + neutral
	case English:
		return "English, " + neutral
	}
	return neutral
}
