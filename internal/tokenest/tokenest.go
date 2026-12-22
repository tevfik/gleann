// Package tokenest estimates how many tokens an embedding model makes of a
// text, without its tokenizer.
//
// The rule is fitted to the XLM-RoBERTa tokenizer of multilingual-e5: a word
// costs one token plus a share for every letter beyond the fourth, which
// follows English and agglutinative languages (Turkish) alike; digits and
// punctuation cost more than their length in words suggests. It errs on the
// high side for plain English, and for CJK, where it counts every character as
// the Chinese BERT models do.
package tokenest

import (
	"unicode"
	"unicode/utf8"
)

// Costs are in 1/scale token, so sums stay exact.
const (
	scale = 20

	freeLetters  = 4  // letters covered by a word's first token
	letterCost   = 4  // each further letter
	longWord     = 16 // beyond this length a run is rarely a word (hashes, base64, text without spaces)
	longCost     = 8
	freeDigits   = 2
	digitCost    = 9
	repeatedCost = 4 // repeated punctuation ("-----") is merged by the tokenizer
)

type class uint8

const (
	space class = iota
	letter
	digit
	ideograph
	mark // punctuation and symbols
)

func classOf(r rune) class {
	switch {
	case r < utf8.RuneSelf:
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			return letter
		case r >= '0' && r <= '9':
			return digit
		case r == ' ', r >= '\t' && r <= '\r':
			return space
		}
		return mark
	case unicode.IsSpace(r):
		return space
	case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul):
		return ideograph
	case unicode.IsLetter(r), unicode.IsMark(r):
		return letter
	case unicode.IsDigit(r):
		return digit
	}
	return mark
}

// counter adds up the cost of a text rune by rune.
type counter struct {
	units int
	prev  class
	last  rune
	run   int // length of the current run of prev
}

func (c *counter) add(r rune) {
	k := classOf(r)
	if k == c.prev {
		c.run++
	} else {
		c.run = 1
	}
	switch {
	case k == space:
	case k == mark && c.prev == space && (r == '.' || r == ',' || r == '|'):
		c.units += 2 * scale // the space is a token of its own (dot leaders, table cells)
	case k == ideograph, c.run == 1:
		c.units += scale
	case k == letter && c.run > longWord:
		c.units += longCost
	case k == letter && c.run > freeLetters:
		c.units += letterCost
	case k == digit && c.run > freeDigits:
		c.units += digitCost
	case k == mark && r == c.last:
		c.units += repeatedCost
	case k == mark:
		c.units += scale
	}
	c.prev, c.last = k, r
}

// Count estimates the number of tokens of text, without the start and end
// tokens a model adds.
func Count(text string) int {
	var c counter
	for _, r := range text {
		c.add(r)
	}
	return (c.units + scale - 1) / scale
}

// Prefix returns the length in bytes of the longest prefix of text estimated
// at no more than limit tokens. It never splits a UTF-8 sequence.
func Prefix(text string, limit int) int {
	var c counter
	for i, r := range text {
		if c.add(r); c.units > limit*scale {
			return i
		}
	}
	return len(text)
}
