package gleann

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFindRelativeDates(t *testing.T) {
	monday := time.Date(2026, 12, 28, 23, 30, 0, 0, time.FixedZone("+03", 3*3600))
	for query, want := range map[string]string{
		"geçen ayki elektrik faturası":           "2026-11-01..2026-11-30 geçen ayki",
		"GEÇEN AY su faturası":                   "2026-11-01..2026-11-30 GEÇEN AY",
		"gecen yilki vergi beyannamesi":          "2025-01-01..2025-12-31 gecen yilki",
		"gelecek ay ne ödenecek":                 "2027-01-01..2027-01-31 gelecek ay",
		"dünkü toplantı notları":                 "2026-12-27..2026-12-27 dünkü",
		"yarın saat kaçta randevum var":          "2026-12-29..2026-12-29 yarın",
		"önceki gün gelen mail":                  "2026-12-26..2026-12-26 önceki gün",
		"bu haftaki randevularım":                "2026-12-28..2027-01-03 bu haftaki",
		"geçen salı günü kim aradı":              "2026-12-22..2026-12-22 geçen salı günü",
		"bu cuma günkü randevu":                  "2027-01-01..2027-01-01 bu cuma günkü",
		"geçen pazartesi":                        "2026-12-21..2026-12-21 geçen pazartesi",
		"önümüzdeki pazartesi":                   "2027-01-04..2027-01-04 önümüzdeki pazartesi",
		"geçen martta alınan kombi":              "2026-03-01..2026-03-31 geçen martta",
		"geçen şubat ayının ekstresi":            "2026-02-01..2026-02-28 geçen şubat ayının",
		"geçen aralık":                           "2025-12-01..2025-12-31 geçen aralık",
		"3 ay önceki kira makbuzu":               "2026-09-01..2026-09-30 3 ay önceki",
		"iki yıl önce aldığım araba":             "2024-01-01..2024-12-31 iki yıl önce",
		"last month's invoice":                   "2026-11-01..2026-11-30 last month's",
		"what did I spend last year?":            "2025-01-01..2025-12-31 last year",
		"mail from last Tuesday":                 "2026-12-22..2026-12-22 last Tuesday",
		"appointments next week":                 "2027-01-04..2027-01-10 next week",
		"notes of the day before yesterday":      "2026-12-26..2026-12-26 day before yesterday",
		"receipt from two months ago":            "2026-10-01..2026-10-31 two months ago",
		"receipt from last May":                  "2026-05-01..2026-05-31 last May",
		"dün ve bugün gelenler":                  "2026-12-27..2026-12-27 dün|2026-12-28..2026-12-28 bugün",
		"sözleşme bitiminden 3 ay önce bildirim": "",
		"en az 2 gün önce iptal":                 "",
		"sona ermeden önceki ay bildirim":        "",
		"toplantıdan önceki gün gelen mail":      "",
		"imzadan 3 ay sonraki ödeme":             "",
		"bitiminden bir ay önceki bildirim":      "",
		"notice in the last month of the lease":  "",
		"the last Friday of each month":          "",
		"last week before launch":                "",
		"bu pazarda rakip var mı":                "",
		"bu pazarın büyüklüğü":                   "",
		"bu ocak kaç watt":                       "",
		"bu ocak ayında ödenen":                  "2026-01-01..2026-01-31 bu ocak ayında",
		"geçen ocakta ödenen":                    "2026-01-01..2026-01-31 geçen ocakta",
		"bu pazarki nöbet":                       "2027-01-03..2027-01-03 bu pazarki",
		"geçen pazar günü kim aradı":             "2026-12-27..2026-12-27 geçen pazar günü",
		"why this may fail":                      "",
		"last name of the customer":              "",
		"bu ayşe kim":                            "",
		"in 14 days":                             "",
		"":                                       "",
	} {
		var got []string
		for _, d := range findRelativeDates(query, monday) {
			got = append(got, fmt.Sprintf("%s..%s %s", d.from.Format(time.DateOnly), d.to.Format(time.DateOnly), query[d.start:d.end]))
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%q: %q, want %q", query, strings.Join(got, "|"), want)
		}
	}
}

func TestSearchRelativeDates(t *testing.T) {
	src := func(text, source string) Item {
		return Item{Text: text, Metadata: map[string]any{"source": source}}
	}
	s := latestSearcher(t, []Item{
		src("Elektrik faturası, tarih 14.11.2026, tutar 850 TL", "a.txt"),
		src("Elektrik faturası, tarih 14.10.2026, tutar 790 TL", "b.txt"),
		src("- Date: 2026-12-30 14:30 dentist", "c.txt"),
		src("- Date: 2027-01-02 10:00 car service", "d.txt"),
		src("Meeting of 5 October 2026", "e.txt"),
		src("// Copyright 2025. today := 27 December 2026", "f.go"),
	})
	s.now = func() time.Time { return time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC) }
	for query, want := range map[string]string{
		"geçen ayki elektrik faturası": "Kasım 2026 elektrik faturası",
		"appointments this week":       "appointments 30 December 2026, 2 January 2027",
		"iki ay önceki toplantı":       "Ekim 2026 toplantı",
		"how is yesterday computed":    "how is yesterday computed", // only source code has it
		"last year's copyright":        "last year's copyright",
		"gelecek ayki fatura":          "Ocak 2027 fatura",
		"3 ay önceki fatura":           "3 ay önceki fatura", // nothing of September
	} {
		var st SearchStatus
		if got := s.withDates(context.Background(), query, SearchConfig{Status: &st}); got != want || (st.DateNotice() != "") != (got != query) {
			t.Errorf("%q: %q (%s), want %q", query, got, st.DateNotice(), want)
		}
	}
	var st SearchStatus
	rs, err := s.Search(context.Background(), "geçen ayki elektrik faturası", WithTopK(1), WithSearchStatus(&st))
	if err != nil || len(rs) != 1 || resultFile(rs[0]) != "a.txt" {
		t.Errorf("last month's bill: %v, %v", resultFiles(rs), err)
	}
	if n := st.Notices(); len(n) != 1 || n[0] != `searched "Kasım 2026" for "geçen ayki"` {
		t.Errorf("notices %q", n)
	}
}

func TestDateNote(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	for question, want := range map[string]string{
		"geçen ay ne kadar ödedim?":                "\n(geçen ay: Kasım 2026)",
		"what happened yesterday and in this week": "\n(yesterday: 27 December 2026; this week: 28 December 2026 - 3 January 2027)",
		"bu yıl hangi vergiler ödendi":             "\n(bu yıl: 2026)",
		"kira ne kadar?":                           "",
		"bir sonraki randevum ne zaman?":           "\n(today: 28 December 2026 09:00)",
		"how is the next token chosen":             "",
	} {
		if got := dateNote(question, nil, now); got != want {
			t.Errorf("%q: %q, want %q", question, got, want)
		}
	}
	const sorted = "\n(today: 28 December 2026 09:00; the passages are sorted by date: passage [1] is the "
	const asked = " one and answers the question, the others are for comparison)"
	for question, want := range map[string]string{
		"bir sonraki randevum ne zaman?": sorted + "next" + asked, "Ali'nin son maili": sorted + "last" + asked, "oldest mail": sorted + "oldest" + asked,
		"peki orada ne yazmış?": "", "dün ne oldu?": "\n(dün: 27 Aralık 2026)",
	} {
		if got := dateNote(question, []SearchResult{{asked: true}, {}}, now); got != want {
			t.Errorf("%q: %q, want %q", question, got, want)
		}
	}
	bills := []SearchResult{{Text: "Tarih: 24.11.2026 Tutar: 12,50"}, {Text: "Tarih: 24.11.2025"}, {Text: "2026-12-27, 3 May 2026"}, {Text: "Kasım 2026 ekstresi"}}
	for question, want := range map[string]string{
		"geçen ay ne kadar ödedim?": "\n(geçen ay: Kasım 2026, the date in passage [1], [4])",
		"what happened yesterday":   "\n(yesterday: 27 December 2026, the date in passage [3])",
		"iki gün önce ne oldu":      "\n(iki gün önce: 26 Aralık 2026)",
		"geçen yıl ne ödedim":       "\n(geçen yıl: 2025, the date in passage [2])",
	} {
		if got := dateNote(question, bills, now); got != want {
			t.Errorf("%q: %q, want %q", question, got, want)
		}
	}
	if got := dateNote("bu yıl ne ödedim", bills[2:], now); got != "\n(bu yıl: 2026)" { // all of them
		t.Errorf("this year: %q", got)
	}
	if p := askPrompt("[1] text", "dün ne oldu?", nil); !strings.Contains(p, "\n\nQuestion: dün ne oldu?\n(dün: ") {
		t.Errorf("prompt %q", p)
	}
}
