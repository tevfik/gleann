package store

import (
	"context"
	"fmt"
	"unicode/utf8"
)

// NearestWord returns the word of the lexical index that a word with one typing
// error most likely stands for, or "": a word that starts with the same letter
// and becomes it by one letter more, less or different or two letters swapped.
// Of several, the one in most passages.
func (s *Store) NearestWord(ctx context.Context, word string) (string, error) {
	typed := []rune(word)
	if len(typed) < 2 {
		return "", nil
	}
	first := string(typed[:1])
	rows, err := s.reader.QueryContext(ctx, `SELECT term, doc FROM lex_vocab WHERE term >= ? AND term < ?`, first, string(typed[0]+1))
	if err != nil {
		return "", fmt.Errorf("reading words like %q: %w", word, err)
	}
	defer rows.Close()
	best, most := "", int64(0)
	for rows.Next() {
		var term string
		var doc int64
		if err := rows.Scan(&term, &doc); err != nil {
			return "", fmt.Errorf("reading words like %q: %w", word, err)
		}
		if n := utf8.RuneCountInString(term) - len(typed); doc > most && n >= -1 && n <= 1 && oneTypo(typed, []rune(term)) {
			best, most = term, doc
		}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("reading words like %q: %w", word, err)
	}
	return best, nil
}

// oneTypo reports whether a and b, which differ in length by at most one, differ
// by one inserted, missing or other letter or by two neighbours swapped.
func oneTypo(a, b []rune) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) < len(b) {
		return equalRunes(a[i:], b[i+1:])
	}
	if i == len(a) {
		return false // the same word
	}
	return equalRunes(a[i+1:], b[i+1:]) ||
		i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && equalRunes(a[i+2:], b[i+2:])
}

func equalRunes(a, b []rune) bool { return string(a) == string(b) }

// HasWord reports whether a passage of the lexical index holds one of the forms
// of a query word (analysis.Analyzer.QueryTokens).
func (s *Store) HasWord(ctx context.Context, forms []string) (bool, error) {
	for _, form := range forms {
		if n, err := s.docFreq(ctx, form); err != nil || n > 0 {
			return n > 0, err
		}
	}
	return false, nil
}
