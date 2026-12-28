package store

import (
	"context"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

func TestTextNumbers(t *testing.T) {
	for text, want := range map[string]string{
		"Tel. 0531 737 54 45":                  " 317375445",
		"Tel. 0 (531) 737-54-45.":              " 317375445",
		"+90 531 737 54 45, 05317375445":       " 317375445 317375445",
		"905317375445 or 5317375445":           " 317375445 317375445",
		"call (555) 123-4567":                  " 551234567",
		"06 12 34 56 78 / +33 6 12 34 56 78":   " 612345678 612345678",
		"0170 1234567 und +49 170 1234567":     " 701234567 701234567",
		"IBAN GB29 NWBK 6016 1331 9268 19 GBP": " gb29nwbk60161331926819",
		"IBAN: gb29nwbk60161331926819.":        " gb29nwbk60161331926819",
		"GB28 NWBK 6016 1331 9268 19":          "", // a wrong check digit
		"BE68 5390 0754 7034 EUR":              " be68539007547034",
		"Toplam 29.893,53 TL":                  " 29893 53",
		"due: $1,250,000.00":                   " 1250000 00",
		"1.250 adet":                           " 1250",
		"34 AB 123 plakalı":                    " 34ab123",
		"99 AB 123":                            "",
		"host 203.0.113.200, part 1.250.300.7": "",
		"on 14.05.2023 at 10:30, v1.2.3":       "",
		"id 12345678901":                       "", // eleven digits that are no phone number
		"2.5 kg, 3,5 m, 12 34":                 "",
		"no number":                            "",
		"":                                     "",
	} {
		if got := textNumbers(text, analysis.KindProse); got != want {
			t.Errorf("textNumbers(%q) = %q, want %q", text, got, want)
		}
	}
	if got := textNumbers("0531 737 54 45", analysis.KindCode); got != "" {
		t.Errorf("code: %q", got)
	}
}

func BenchmarkTextNumbers(b *testing.B) {
	text := strings.Repeat("Ödeme malların tesliminden sonra on dört gün içinde yapılır, 0531 737 54 45. Section 12 of 2023. ", 20)
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		textNumbers(text, analysis.KindProse)
	}
}

// TestNewQueryBrokenText: a query in another encoding has bytes that are no UTF-8.
func TestNewQueryBrokenText(t *testing.T) {
	s, an := openTestStore(t), analysis.New("tr")
	applyTexts(t, s, "a.txt", []string{LexTokens(an, "a.txt", "Telefon 0531 737 54 45", analysis.KindProse)})
	q := s.NewQuery(context.Background(), an, "m\xfc\xfeteri tel 05317375445", LexQueryOptions{})
	if len(q.Numbers) != 1 || strings.Contains(q.Text, "0531") {
		t.Errorf("NewQuery = %q %v", q.Text, q.Numbers)
	}
}
