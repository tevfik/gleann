package analysis

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The base word handling below is copied from modules/bm25/bm25.go
// (tokenize, splitCamelWords, stopWords) so the analyzer output stays
// byte-identical to today's tokenizer for English and code text (RFC 003
// section 4.1 item 2). It is a copy, not an import: modules/bm25 keeps its
// own tokenizer until the lexical leg is wired (RFC 003 section 8, step 2).

// splitCamelWords splits camelCase, PascalCase, or letter-digit compound words into sub-words.
func splitCamelWords(s string) []string {
	var words []string
	runes := []rune(s)
	n := len(runes)
	if n == 0 {
		return nil
	}

	start := 0
	for i := 1; i < n; i++ {
		prev := runes[i-1]
		curr := runes[i]

		// Lowercase -> Uppercase (e.g. "openStore" -> "open", "Store")
		if unicode.IsLower(prev) && unicode.IsUpper(curr) {
			words = append(words, string(runes[start:i]))
			start = i
			continue
		}

		// Upper -> Upper followed by Lower (e.g. "ASTChunker" -> "AST", "Chunker")
		if i+1 < n && unicode.IsUpper(prev) && unicode.IsUpper(curr) && unicode.IsLower(runes[i+1]) {
			words = append(words, string(runes[start:i]))
			start = i
			continue
		}

		// Letter <-> Digit transition (e.g. "sha256" -> "sha", "256", "256bit" -> "256", "bit")
		if (unicode.IsLetter(prev) && unicode.IsDigit(curr)) || (unicode.IsDigit(prev) && unicode.IsLetter(curr)) {
			words = append(words, string(runes[start:i]))
			start = i
			continue
		}
	}
	if start < n {
		words = append(words, string(runes[start:]))
	}
	return words
}

// maxStopWordLen is the length in bytes of the longest stop word ("should").
// TokenString skips the stop-word test for longer tokens: raise it when a
// longer word joins the list in isStopWord.
const maxStopWordLen = 6

// isStopWord reports whether word is in the stop list copied from
// modules/bm25 (stopWords). A switch keeps the list immutable: the analyzer
// must have no package-level mutable state (AGENTS.md section 4).
func isStopWord(word string) bool {
	switch word {
	case "the", "is", "at", "which", "on",
		"a", "an", "and", "or", "but",
		"in", "to", "for", "of", "with",
		"by", "from", "as", "it", "that",
		"this", "be", "are", "was", "were",
		"been", "being", "have", "has", "had",
		"do", "does", "did", "will", "would",
		"could", "should", "may", "might",
		"not", "no", "so", "if", "then":
		return true
	}
	return false
}

// appendDocWord appends the document tokens of one non-CJK word: the whole
// word lowercased, then the camelCase/letter-digit sub-words, each kept only
// if it is longer than one byte and not a stop word. This is the tokenize
// loop of modules/bm25; with turkish set, lowercasing uses the Turkish dot
// rules and every emitted token containing Turkish-specific letters also
// gets its ASCII-folded variant (RFC 003 section 4.1 item 3).
//
// The length check is on bytes, as in modules/bm25, so the base rules stay
// identical to it (a single Cyrillic or accented letter survives, as today).
// Turkish prose counts characters instead (longEnough): otherwise "I", which
// becomes the two-byte "ı", would survive while "i" is dropped. CJK unigrams
// never reach this function; they are emitted directly.
func appendDocWord(out []string, w string, turkish bool) []string {
	lower := strings.ToLower(w)
	if turkish {
		lower = turkishLower(w)
	}
	if longEnough(lower, turkish) && !isStopWord(lower) {
		out = appendDocToken(out, lower, turkish)
	}

	// If the word contains camelCase/PascalCase or letter-digit transitions, add sub-tokens.
	parts := splitCamelWords(w)
	if len(parts) > 1 {
		for _, part := range parts {
			partLower := strings.ToLower(part)
			if turkish {
				partLower = turkishLower(part)
			}
			if longEnough(partLower, turkish) && !isStopWord(partLower) && partLower != lower {
				out = appendDocToken(out, partLower, turkish)
			}
		}
	}
	return out
}

// appendDocToken appends one token and, for Turkish prose, its ASCII-folded
// variant when the token carries Turkish-specific letters ("ışıkları" also
// yields "isiklari"), so ASCII-only queries match Turkish prose.
func appendDocToken(out []string, tok string, turkish bool) []string {
	out = append(out, tok)
	if turkish {
		if folded := asciiFold(tok); folded != tok {
			out = append(out, folded)
		}
	}
	return out
}

// appendQueryWord appends the query groups of one non-CJK word. It mirrors
// appendDocWord's emission sites (whole word, then sub-words). The Turkish
// form must start from the original case: "IŞIK" is "ışık" only when I becomes
// ı before the rest is lowercased.
func appendQueryWord(groups [][]string, w string, turkish bool) [][]string {
	lower := strings.ToLower(w)
	parts := splitCamelWords(w)
	groups = appendQueryGroup(groups, w, turkish, len(parts) <= 1)
	if len(parts) > 1 {
		for _, part := range parts {
			if strings.ToLower(part) != lower {
				groups = appendQueryGroup(groups, part, turkish, false)
			}
		}
	}
	return groups
}

// stemLen is how many letters of a Turkish word stand for all its forms:
// "okulda", "okulun" and "okullar" are found by "okul*". Cutting words to about
// five letters is the usual cheap stemmer for Turkish, whose endings follow a
// stem that hardly changes. minStem is the shortest word that is widened.
const (
	stemLen = 5
	minStem = 4
)

// appendQueryGroup adds one query term as a group of forms. The first is the
// word as code and other base-rule passages hold it. For Turkish these follow:
// the word without its Turkish letters ("ışık" is "isik"), if that differs,
// and, for a word that is no identifier, its beginning as a prefix ("isik*").
// Every prose passage holds the word without Turkish letters next to the word
// itself; asking for that one also finds text that lost the letters, in scans
// ("tarafindan") or because the author typed without them. Each form passes
// the length and stop-word filter of the document side, so the query "IS"
// still asks for the "ıs" of prose while the base "is" is a stop word. A group
// with no surviving form is skipped.
func appendQueryGroup(groups [][]string, w string, turkish, stem bool) [][]string {
	var group []string
	if base := strings.ToLower(w); len(base) > 1 && !isStopWord(base) {
		group = append(group, base)
	}
	if turkish {
		if tok := turkishLower(w); longEnough(tok, true) && !isStopWord(tok) {
			plain := asciiFold(tok)
			if len(group) == 0 || plain != group[0] {
				group = append(group, plain)
			}
			if r := []rune(plain); stem && len(r) >= minStem {
				group = append(group, string(r[:min(stemLen, len(r))])+PrefixMark)
			}
		}
	}
	if len(group) > 0 {
		groups = append(groups, group)
	}
	return groups
}

// longEnough applies the one-character drop rule: bytes for the base rules
// (as modules/bm25 does), characters for Turkish prose.
func longEnough(tok string, turkish bool) bool {
	if turkish {
		return utf8.RuneCountInString(tok) > 1
	}
	return len(tok) > 1
}
