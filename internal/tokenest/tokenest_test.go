package tokenest

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// want is what the multilingual-e5 tokenizer makes of the text (without the
// start and end tokens).
func TestCountIsCloseToTheRealTokenizer(t *testing.T) {
	for _, c := range []struct {
		text string
		want int
	}{
		{"The incremental update removes the old passages of a changed file before it adds the new ones, so a reader never sees both versions.", 32},
		{"Belgelerin parçalanması sırasında uzun paragraflar cümle sınırlarından bölünür; böylece gömme modelinin göremediği kısım kalmaz.", 27},
		{"| Year | Revenue | Net income | Margin |\n|------|---------|------------|--------|\n| 2021 | $38,655 | $9,771 | 25.3% |\n| 2022 | $43,004 | $9,542 | 22.2% |", 73},
		{"Item 3. Legal Proceedings . . . . . . . . . . . . . . . . . . . . . . . . 33", 55},
		{"Die Zerlegung langer Dokumente erfolgt an Absatz- und Satzgrenzen, damit das Einbettungsmodell den gesamten Inhalt berücksichtigen kann.", 27},
		{"Документ разбивается на части по границам абзацев, чтобы модель могла прочитать весь текст целиком.", 22},
		{"文書は段落ごとに分割され、モデルが全文を読めるようになります。", 17},
		{"يتم تقسيم المستند إلى أجزاء حسب الفقرات حتى يتمكن النموذج من قراءة النص بالكامل.", 22},
	} {
		// A chunk limit of 440 of 512 leaves room for an estimate that is somewhat too low. Too high only makes chunks
		// smaller: CJK counts a token per character, as the Chinese BERT models do.
		if got := Count(c.text); got*5 < c.want*4 || got > c.want*2 {
			t.Errorf("Count = %d, the tokenizer gives %d: %q", got, c.want, c.text)
		}
	}
}

func TestCountEdges(t *testing.T) {
	for text, want := range map[string]int{
		"":                       0,
		" \n\t\u00a0":            0,
		"a":                      1,
		"the cat sat":            3,
		"世界":                     2,
		strings.Repeat("a", 116): 44, // 1 + 12*0.2 + 100*0.4
	} {
		if got := Count(text); got != want {
			t.Errorf("Count(%q) = %d, want %d", text, got, want)
		}
	}
}

func FuzzPrefix(f *testing.F) {
	f.Add("héllo wörld 表格 | 12345 | ......", 3)
	f.Add("\xff\xfe broken", 1)
	f.Fuzz(func(t *testing.T, text string, limit int) {
		limit = max(limit%600, 0)
		n := Prefix(text, limit)
		if got := Count(text[:n]); got > limit {
			t.Fatalf("prefix of %d tokens for limit %d", got, limit)
		}
		if n == len(text) {
			return
		}
		if !utf8.RuneStart(text[n]) && utf8.ValidString(text) {
			t.Fatalf("cut inside a rune at %d", n)
		}
		_, w := utf8.DecodeRuneInString(text[n:])
		if Count(text[:n+w]) <= limit {
			t.Fatalf("prefix is not the longest at %d", n)
		}
	})
}
