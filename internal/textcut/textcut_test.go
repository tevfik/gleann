package textcut

import (
	"testing"
	"unicode/utf8"
)

func TestCuts(t *testing.T) {
	const word = "şığöüç" // six letters, twelve bytes
	for _, c := range []struct{ name, got, want string }{
		{"clip long", Clip(word, 4), "şığö..."},
		{"clip exact", Clip(word, 6), word},
		{"clip empty", Clip("", 3), ""},
		{"clip zero", Clip("ab", 0), "..."},
		{"fit exact", Fit(word, 6), word},
		{"fit long", Fit(word, 5), "şı..."},
		{"fit narrow", Fit(word, 2), "..."},
		{"bytes inside a letter", Bytes(word, 3), "ş"},
		{"bytes between letters", Bytes(word, 4), "şı"},
		{"bytes all", Bytes(word, 99), word},
		{"bytes negative", Bytes(word, -1), ""},
	} {
		if c.got != c.want || !utf8.ValidString(c.got) {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
}
