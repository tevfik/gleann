package gleann

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func bill(file, title, date string) Item {
	return plainItem(file, title+"\nTüketilen miktar, okunan sayaç, abone numarası.\nKanun: 10.05.2004\nTarih: "+date+"\nTutar: 100 TL")
}

func TestPreferDated(t *testing.T) {
	bills := func() []SearchResult {
		var rs []SearchResult
		for i, text := range []string{"Fatura 12.10.2026", "Fatura, 3 Kasım 2026", "Fatura 12.12.2026", "// Kasım 2026", "Dekont"} {
			rs = append(rs, SearchResult{ID: int64(i), Score: 1 - float32(i)/5, Text: text, Metadata: map[string]any{"source": fmt.Sprintf("a%d%s", i, map[bool]string{true: ".go", false: ".txt"}[i == 3])}})
		}
		return rs
	}
	for query, want := range map[string]string{
		"Kasım 2026 faturası": "10234", "fatura": "01234", "3 Kasım 2026 fatura": "10234", "4 Kasım 2026 fatura": "01234",
		"October 2026, November 2026": "01234", "12.12.2026 (12 Aralık 2026)": "02134",
	} {
		rs, got := bills(), ""
		preferDated(query, rs)
		for i, r := range rs {
			got += fmt.Sprint(r.ID)
			if r.Score != 1-float32(i)/5 {
				t.Errorf("%q: score %v at place %d", query, r.Score, i)
			}
		}
		if got != want {
			t.Errorf("%q: %s, want %s", query, got, want)
		}
	}
	preferDated("Kasım 2026", nil)
}

// The text of an electronic invoice is a document although the name of its file ends in .xml, as that of settings does.
func TestInvoicesInXMLAreDocuments(t *testing.T) {
	for extractor, want := range map[string]string{"native": "invoice.xml", "": "water.txt"} {
		meta := map[string]any{"source": "invoice.xml"}
		if extractor != "" {
			meta["extractor"] = extractor
		}
		rs := []SearchResult{
			{Score: 1, Text: "Water bill, 12.10.2026", Metadata: map[string]any{"source": "water.txt"}},
			{Score: 0.9, Text: "Electricity, 14.11.2026", Metadata: meta},
			{Score: 0, Text: "Receipt", Metadata: map[string]any{"source": "receipt.txt"}},
		}
		preferDated("bill November 2026", rs)
		if got := resultFile(rs[0]); got != want {
			t.Errorf("read by %q: %s comes first, want %s", extractor, got, want)
		}
	}
}

func TestLatestForm(t *testing.T) {
	var items []Item
	for i := range 24 { // two bills a month, up to December 2026
		at := time.Date(2026, time.Month(12-i/2), 5, 0, 0, 0, 0, time.UTC)
		title, file := "ELEKTRİK FATURASI enerji bedeli dağıtım", "e"
		if i%2 == 1 {
			title, file = "SU FATURASI atıksu bedeli bakım çevre temizlik vergisi", "s"
		}
		items = append(items, bill(fmt.Sprintf("fatura %s (%c).txt", file, 'a'+(i*7)%24), title, at.Format("02.01.2006")))
	}
	items = append(items, plainItem("not.txt", "Elektrik faturası için bankaya sor."), plainItem("x.go", "// 01.01.2027 elektrik faturası enerji bedeli"))
	s := latestSearcher(t, items)
	s.now = func() time.Time { return time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC) }
	for query, want := range map[string]string{
		"en son elektrik faturası": "ELEKTRİK 05.12.2026 05.11.2026", "son su faturası ne kadar": "SU 05.12.2026 05.11.2026", "en eski elektrik faturası": "ELEKTRİK 05.01.2026 05.02.2026",
		"en son mayıs elektrik faturası": "ELEKTRİK 05.05.2026 05.12.2026",
	} {
		rs, err := s.Search(context.Background(), query, WithTopK(6), WithHybridAlpha(0))
		if err != nil {
			t.Fatal(err)
		}
		title, days, _ := strings.Cut(want, " ")
		var got []string
		told := false
		for _, r := range rs {
			told = told || r.asked && len(got) == 0
			if strings.HasPrefix(r.Text, title+" ") {
				_, day, _ := strings.Cut(r.Text, "Tarih: ")
				got = append(got, day[:10])
			}
		}
		if !told || len(got) < 2 || strings.Join(got[:2], " ") != days {
			t.Errorf("%q: %q, want %q", query, got, want)
		}
	}
	rs, err := s.Search(context.Background(), "elektrik faturası", WithTopK(4))
	if err != nil || slices.ContainsFunc(rs, func(r SearchResult) bool { return r.asked }) {
		t.Errorf("without an order: %v, %v", rs, err)
	}

	// Two indexes, ranked together.
	in := []MultiSearchResult{}
	for i, b := range []Item{bill("a.txt", "SU FATURASI atıksu bedeli", "05.03.2026"), bill("b.txt", "SU FATURASI atıksu bedeli", "05.04.2026"), plainItem("c.txt", "Su faturası")} {
		in = append(in, MultiSearchResult{Index: string(rune('x' + i%2)), SearchResult: SearchResult{ID: 1, Score: 0.9 - float32(i)/10, Text: b.Text, Metadata: b.Metadata}})
	}
	if got := RankMultiSearch("son su faturası", in, 2, 0.7); resultFile(got[0].SearchResult) != "b.txt" {
		t.Errorf("first is %q", got[0].Text)
	}
}

func TestFormWords(t *testing.T) {
	a := SearchResult{Text: bill("a", "SU FATURASI", "05.03.2026").Text, Metadata: map[string]any{"source": "a.pdf"}}
	for text, want := range map[string]bool{
		a.Text: true, strings.ReplaceAll(a.Text, "2026", "2025"): true, "Tarih: 05.03.2026": false, "": false,
		"Kira sözleşmesi, kiracı ile ev sahibi arasında 05.03.2026 tarihinde yapıldı": false,
	} {
		if got := alike(formWords(a), formWords(SearchResult{Text: text, Metadata: a.Metadata})); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
	if formWords(SearchResult{Text: a.Text, Metadata: map[string]any{"source": "a.go"}}) != nil {
		t.Error("source code is a form")
	}
}

// topResults searches on 28 December 2026 without vectors. It returns the start of the
// texts that hold the first word of want, or of all, and whether the first result is
// told to be the one asked for.
func topResults(t *testing.T, s *LeannSearcher, query string, opts ...SearchOption) (rs []SearchResult, asked bool) {
	t.Helper()
	s.now = func() time.Time { return time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC) }
	rs, err := s.Search(context.Background(), query, append([]SearchOption{WithTopK(5), WithHybridAlpha(0)}, opts...)...)
	if err != nil || len(rs) == 0 {
		t.Fatalf("%q: %v, %v", query, rs, err)
	}
	return rs, rs[0].asked
}

// TestLatestFormOfSomeone: the last payslip of someone is hers, also when others have
// later ones.
func TestLatestFormOfSomeone(t *testing.T) {
	var items []Item
	for i, name := range []string{"Ali Kaya", "Zeynep Demir", "Can Öz"} {
		for m := 1; m <= 12; m++ {
			if i != 1 || m <= 6 {
				items = append(items, plainItem(fmt.Sprintf("bordro %c (%d).pdf", 'a'+i, m), fmt.Sprintf("MAAŞ BORDROSU\nPersonel: %s\nBrüt ücret, kesintiler, gelir vergisi, damga vergisi.\nDönem sonu: 28.%02d.2026", name, m)))
			}
		}
	}
	for i, topic := range []string{"bütçe", "kiralama", "taşınma"} {
		items = append(items, plainItem(fmt.Sprintf("tutanak (%d).docx", i), fmt.Sprintf("TOPLANTI TUTANAĞI\nTarih: 03.%02d.2026\nKatılımcılar, gündem maddeleri, alınan kararlar, sorumlu kişi.\nKonu: %s görüşüldü.", 2+i, topic)))
	}
	s := latestSearcher(t, items)
	rs, asked := topResults(t, s, "Zeynep Demir'in son 2 maaş bordrosu")
	if !asked || !strings.Contains(rs[0].Text, "28.06.2026") || !strings.Contains(rs[4].Text, "Zeynep") {
		t.Errorf("%v %q", asked, rs[0].Text)
	}
	if rs, asked := topResults(t, s, "bütçe en son hangi toplantıda görüşüldü"); asked || !strings.Contains(rs[0].Text, "bütçe") {
		t.Errorf("%v %q", asked, rs[0].Text)
	}
}

// TestFormDays: which of the dates counts.
func TestFormDays(t *testing.T) {
	form := func(texts ...string) (rs []SearchResult) {
		for _, text := range texts {
			rs = append(rs, SearchResult{Text: text})
		}
		return rs
	}
	for name, c := range map[string]struct {
		in     []SearchResult
		oldest bool
		want   string
	}{
		"of the bill":   {form("Sözleşme tarihi: 01.03.2020\nFatura tarihi: 05.12.2026", "Sözleşme tarihi: 10.06.2023\nFatura tarihi: 05.08.2026"), false, "[{2026 12 5} {2026 8 5}]"},
		"not of birth":  {form("Doğum tarihi: 12.03.1985\nBaşlama: 01.02.2026", "Doğum tarihi: 01.07.1999\nBaşlama: 01.03.2021"), false, "[{2026 2 1} {2021 3 1}]"},
		"all agree":     {form("İlk okuma 01.10.2026\nSon okuma 01.11.2026", "İlk okuma 01.11.2026\nSon okuma 01.12.2026"), true, "[{2026 10 1} {2026 11 1}]"},
		"not clear":     {form("Başvuru 01.10.2026\nKarar 01.12.2026", "Başvuru 01.11.2026\nKarar 05.11.2026"), false, "[]"},
		"american":      {form("Bill date: 11/27/2026", "Bill date: 12/05/2026"), false, "[{2026 11 27} {2026 12 5}]"},
		"european":      {form("Bill date: 27/11/2026", "Bill date: 12/05/2026"), false, "[{2026 11 27} {2026 5 12}]"},
		"the same day":  {form("Kanun 10.05.2004", "Kanun 10.05.2004"), false, "[]"},
		"without words": {form("01.02.2026", "01.03.2026"), false, "[{2026 2 1} {2026 3 1}]"},
		"one":           {form("Tarih: 01.02.2026"), false, "[]"},
	} {
		if got := fmt.Sprint(formDays(c.in, seriesOrder{oldest: c.oldest})); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// TestLatestFormOptions: one result per file and no copies, as without "last".
func TestLatestFormOptions(t *testing.T) {
	var items []Item
	for m := 1; m <= 6; m++ {
		for _, dir := range []string{"a/", "copy/"} {
			items = append(items, bill(fmt.Sprintf("%sfatura (%c).txt", dir, 'a'+m), "SU FATURASI atıksu bedeli bakım", fmt.Sprintf("05.%02d.2026", m)))
		}
		items = append(items, plainItem("ekstre.pdf", fmt.Sprintf("HESAP EKSTRESİ banka şube müşteri numarası bakiye\nTarih: 05.%02d.2026", m)), plainItem(fmt.Sprintf("x%c.pdf", 'a'+m), fmt.Sprintf("HESAP EKSTRESİ banka şube müşteri numarası bakiye\nTarih: 05.%02d.2025", m)))
	}
	s := latestSearcher(t, items)
	for query, opt := range map[string]SearchOption{"en son su faturası": WithSeparateCopies(false), "son hesap ekstresi": WithOnePerFile(true)} {
		rs, asked := topResults(t, s, query, opt)
		files, texts := map[string]bool{}, map[string]bool{}
		for _, r := range rs {
			files[resultFile(r)], texts[r.Text] = true, true
		}
		if !asked || len(files) != len(rs) || len(texts) != len(rs) || !strings.Contains(rs[0].Text, "05.06.2026") {
			t.Errorf("%q: %d files, %d texts, %d results, %q", query, len(files), len(texts), len(rs), rs[0].Text)
		}
	}
}

func TestAsksForLatestNot(t *testing.T) {
	for query, want := range map[string]bool{
		"How long does the lease last?": false, "when is my son's next appointment": false, "my son is ill": false, "will it last for a year": false,
		"the last lease": true, "oğlumun son randevusu": true, "which one was the last": true, "son fatura": true, "When did we last meet?": true,
	} {
		if _, ok := asksForLatest(query); ok != want {
			t.Errorf("%q: %v", query, ok)
		}
	}
}

// TestAskedNoteOfSeveral: only the first of all indexes is told to be the last one.
func TestAskedNoteOfSeveral(t *testing.T) {
	var in []MultiSearchResult
	add := func(index, title, date string, id int64, asked bool) {
		b := bill(fmt.Sprintf("%s%d.pdf", index, id), title, date)
		in = append(in, MultiSearchResult{Index: index, SearchResult: SearchResult{ID: id, Score: 1 - float32(len(in))/10, Text: b.Text, Metadata: b.Metadata, asked: asked}})
	}
	add("a", "ELEKTRİK FATURASI enerji bedeli dağıtım trafo gece gündüz puant", "05.09.2026", 1, true)
	for i, m := range []int{12, 11, 10, 8} {
		add("b", "SU FATURASI atıksu bedeli bakım çevre temizlik vergisi kanalizasyon katı atık", fmt.Sprintf("05.%02d.2026", m), int64(i), i == 0)
	}
	got := RankMultiSearch("en son fatura", in, 2, 0.7)
	for i, r := range got {
		if r.asked != strings.Contains(r.Text, "05.12.2026") {
			t.Errorf("%d: %v %q", i, r.asked, r.Text)
		}
	}
	minutes := []MultiSearchResult{
		{Index: "a", SearchResult: SearchResult{ID: 1, Score: 0.9, Text: datedEvent("Team meeting", "2026-12-15 10:00").Text, Metadata: map[string]any{"source": "home.ics"}, entry: &entryOrder{head: 0.5}, asked: true}},
		{Index: "b", SearchResult: SearchResult{ID: 1, Score: 0.8, Text: "Minutes of the team meeting", Metadata: map[string]any{"source": "a.txt"}}},
	}
	if got := RankMultiSearch("minutes of the last team meeting", minutes, 2, 0.7); got[0].Index != "b" || got[0].asked || got[1].asked {
		t.Errorf("%+v", got)
	}
}
