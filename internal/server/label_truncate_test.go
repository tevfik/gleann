package server

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A label is cut between letters, not inside one.
func TestTruncateKeepsLettersWhole(t *testing.T) {
	in := "a" + strings.Repeat("ğ", 60)
	got := truncate(in, 50)
	if !utf8.ValidString(got) || got != "a"+strings.Repeat("ğ", 49)+"..." {
		t.Errorf("truncate = %q", got)
	}
	if s := strings.Repeat("ğ", 50); truncate(s, 50) != s {
		t.Errorf("a text of exactly 50 letters was cut: %q", truncate(s, 50))
	}
}
