package gleann

import (
	"context"
	"fmt"
	"testing"
)

func TestSearchFindsNumbersInAnyForm(t *testing.T) {
	src := func(text, source string) Item {
		return Item{Text: text, Metadata: map[string]any{"source": source}}
	}
	items := []Item{
		src("Ödeme. Hesap GB29 NWBK 6016 1331 9268 19. Telefon 0531 737 54 45. Tutar 29.893,53 TL. Araç 34 ABC 123.", "a.txt"),
		src("Ödeme. Hesap DE89 3704 0044 0532 0130 00. Telefon 0 (532) 111-22-33. Tutar 1.250,00 TL. Araç 06 K 4567.", "b.txt"),
		src("Payment. Phone +44 7911 123456. Amount $1,250,000.00.", "c.txt"),
		src("Ödeme günü telefonla sorulur, tutar hesaptan alınır.", "d.txt"),
		src("const timeout = 86400 // 1.250", "e.go"),
	}
	for i := range 120 { // a number is rare only among many passages
		items = append(items, src(fmt.Sprintf("Toplantı notu %d: ödeme ve araç konuşuldu, telefon yok.", i), fmt.Sprintf("n%d.txt", i)))
	}
	s := latestSearcher(t, items)
	for q, want := range map[string]string{
		"GB29NWBK60161331926819":      "a.txt",
		"de89370400440532013000":      "b.txt",
		"05317375445":                 "a.txt",
		"+90 531 737 54 45":           "a.txt",
		"telefon 5321112233 kimin":    "b.txt",
		"07911 123456":                "c.txt",
		"29893 TL ödeme":              "a.txt",
		"29,893.53":                   "a.txt",
		"1250000":                     "c.txt",
		"34abc123":                    "a.txt",
		"06 k 4567 plakalı araç":      "b.txt",
		"where is 86400 set":          "e.go",
		"numarası 4567 ile biten var": "b.txt",
	} {
		rs, err := s.Search(context.Background(), q, WithTopK(3))
		if err != nil || len(rs) == 0 || resultFile(rs[0]) != want {
			t.Errorf("%q: %v, %v, want %s", q, resultFiles(rs), err, want)
		}
	}
	terms := s.scorer.(*FTSScorer).ExplainTerms("05317375445", s.mustID(t, "a.txt"))
	if len(terms) != 1 || terms[0].TF == 0 || terms[0].Score <= 0 {
		t.Errorf("explained by %+v", terms)
	}
}

func (s *LeannSearcher) mustID(t *testing.T, file string) int64 {
	t.Helper()
	rs, err := s.Search(context.Background(), "hesap 05317375445", WithTopK(5))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if resultFile(r) == file {
			return r.ID
		}
	}
	t.Fatalf("%s not found", file)
	return 0
}

// TestNumberInDataFile: only documents hold the one form of a number. A data file
// with the number as it was typed is found too.
func TestNumberInDataFile(t *testing.T) {
	src := func(text, source string) Item {
		return Item{Text: text, Metadata: map[string]any{"source": source}}
	}
	s := latestSearcher(t, []Item{
		src(`{"name": "Ali", "phone": "05317375445"}`, "customers.json"),
		src("Telefon 0531 737 54 45", "note.md"),
		src("Toplantı notu", "other.md"),
	})
	for _, q := range []string{"05317375445", "0531 737 54 45"} {
		if ids, _ := s.scorer.(*FTSScorer).TopK(q, 5); len(ids) != 2 {
			t.Errorf("%q finds the passages %v, want two", q, ids)
		}
	}
	top := map[int64]bool{}
	for _, q := range []string{"phone 05317375445", "telefonu 05317375445"} { // in the words of each
		if ids, _ := s.scorer.(*FTSScorer).TopK(q, 1); len(ids) == 1 {
			top[ids[0]] = true
		}
	}
	if len(top) != 2 {
		t.Errorf("found first: %v", top)
	}
}
