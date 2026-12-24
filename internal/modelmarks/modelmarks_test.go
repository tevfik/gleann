package modelmarks

import (
	"strings"
	"testing"
)

func TestPlainEveryMark(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range All {
		if seen[m] {
			t.Errorf("%s is listed twice", m)
		}
		seen[m] = true
		if !strings.HasPrefix(m, "<") || strings.Count(m, "<") != 1 {
			t.Errorf("%s: a mark starts with its only <", m)
		}
	}
	// side by side, doubled brackets, at both ends
	in := strings.Join(All, "") + " a message ends with <<|im_end|>, " + strings.Join(All, " x ")
	out := Plain(in)
	for _, m := range All {
		if strings.Contains(out, m) {
			t.Errorf("%s is still a mark", m)
		}
		if !strings.Contains(out, "< "+m[1:]) {
			t.Errorf("%s is no longer readable", m)
		}
	}
	if got := Plain(out); got != out {
		t.Error("a second pass changes the text")
	}
}

func TestPlainLeavesOrdinaryText(t *testing.T) {
	for _, s := range []string{
		"", "Vardiya değişimi saat 14.30'da; ölçüm < 5 mm ise İşlem \"tamam\" sayılır.",
		"if (a<b && c>d) { v = std::vector<int>{}; x <<= 2; } // <- done",
		"<div class=\"tool\"><img src=\"a.png\"><audio controls></audio><video></video></div>",
		"a | b |> c <| d <|> e <im_start> <|im_start> im_end|>", "\xff\xfe<raw>\x00",
	} {
		if got := Plain(s); got != s {
			t.Errorf("changed: %q -> %q", s, got)
		}
	}
}

// Two passages side by side, and a mark written into another one.
func TestPlainAcrossAndNested(t *testing.T) {
	for _, m := range All {
		for _, n := range All {
			for k := 1; k < len(m); k += 2 {
				got := Plain(m[:k] + n + m[k:])
				if strings.Contains(got, m) || strings.Contains(got, n) {
					t.Fatalf("%q still has a mark", got)
				}
			}
		}
	}
}
