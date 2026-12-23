// Package textcut shortens text for display. Lengths are characters, not
// bytes: a cut never splits a letter such as "ş" into bytes that print as "�".
package textcut

import "unicode/utf8"

// Clip returns s, or its first n characters followed by "..." when it is
// longer.
func Clip(s string, n int) string {
	if i := offset(s, n); i < len(s) {
		return s[:i] + "..."
	}
	return s
}

// Fit returns s, or as much of it as fits into max characters together with a
// final "...".
func Fit(s string, max int) string {
	if offset(s, max) == len(s) {
		return s
	}
	return s[:offset(s, max-3)] + "..."
}

// Bytes returns the longest prefix of s of at most n bytes that ends between
// two characters.
func Bytes(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n < 0 {
		return ""
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// offset is the byte offset of character n of s, or len(s).
func offset(s string, n int) int {
	if n <= 0 {
		return 0
	}
	if len(s) <= n {
		return len(s)
	}
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}
