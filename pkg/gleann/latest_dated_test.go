package gleann

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAsksForEntry(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	for query, want := range map[string]string{
		"Ali Kaya'nın son maili":                   "last Ali Kaya nın",
		"what was the last email from Ali Kaya?":   "last Ali Kaya",
		"bir sonraki diş hekimi randevum ne zaman": "next diş hekimi",
		"When is my next team meeting?":            "next team meeting",
		"en eski mail":                             "oldest",
		"gelecek ay ödenecekler":                   "",
		"next Tuesday":                             "",
		"Ali Kaya'nın maili":                       "",
	} {
		got := ""
		if order, next, rest, ok := asksForEntry(query, now); ok {
			got = "last "
			if next {
				got = "next "
			} else if order.oldest {
				got = "oldest "
			}
			got = strings.TrimSpace(got + strings.Join(queryParts.FindAllString(rest, -1), " "))
		}
		if got != want {
			t.Errorf("%q: %q, want %q", query, got, want)
		}
	}
}

func TestEntryTime(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 30, 0, 0, time.FixedZone("+03", 3*3600))
	for _, c := range []struct{ fields, last, next string }{
		{"- Date: 2026-12-28 09:00", "2026-12-28 09:00", ""},
		{"- Date: 2026-12-28 10:00 - 11:00", "", "2026-12-28 10:00"},
		{"- Date: 2026-12-28", "2026-12-28 00:00", "2026-12-28 00:00"}, // all of today
		{"- Date: 2026-12-01 10:00\n- Repeats: weekly", "2026-12-22 10:00", "2026-12-29 10:00"},
		{"- Date: 2026-12-01 10:00\n- Repeats: every 2 weeks", "2026-12-15 10:00", "2026-12-29 10:00"},
		{"- Date: 2020-05-14\n- Repeats: yearly", "2026-05-14 00:00", "2027-05-14 00:00"},
		{"- Date: 2026-12-26 08:00\n- Repeats: daily until 2026-12-27", "2026-12-27 08:00", ""},
		{"- Date: 2027-01-01 10:00\n- Status: cancelled", "", ""},
		{"- Place: Ankara", "", ""},
		{"- Date: 2026-12-07 18:00\n- Repeats: weekly on Monday, Wednesday, Friday", "2026-12-25 18:00", "2026-12-28 18:00"},
		{"- Date: 2026-10-31\n- Repeats: monthly", "2026-10-31 00:00", "2026-12-31 00:00"}, // November has none
		{"- Date: 1604-02-05\n- Repeats: yearly", "2026-02-05 00:00", "2027-02-05 00:00"},
		{"- Date: 2026-11-10 10:00\n- Repeats: monthly on the 2nd Tuesday", "2026-12-08 10:00", "2027-01-12 10:00"},
		{"- Date: 2026-10-30\n- Repeats: monthly on the last Friday", "2026-12-25 00:00", "2027-01-29 00:00"},
		{"- Date: 2026-07-29\n- Repeats: monthly on the 5th Wednesday", "2026-09-30 00:00", "2026-12-30 00:00"},
		{"- Date: 2026-05-10\n- Repeats: yearly on the 2nd Sunday", "2026-05-10 00:00", "2027-05-09 00:00"},
		{"- Date: 2020-01-06 18:00\n- Repeats: weekly until 2020-03-09", "2020-03-09 18:00", ""},
		{"- Date: 2026-12-28 10:00 +0900", "2026-12-28 04:00", ""},
		{"- Date: 2026-12-28 07:00 UTC", "", "2026-12-28 10:00"},
	} {
		got := func(next bool) string {
			if at, ok := entryTime(c.fields, now, next); ok {
				return at.Format("2006-01-02 15:04")
			}
			return ""
		}
		if last, next := got(false), got(true); last != c.last || next != c.next {
			t.Errorf("%q: last %q, next %q, want %q and %q", c.fields, last, next, c.last, c.next)
		}
	}
}

func TestSearchLastAndNextEntry(t *testing.T) {
	mail := func(id, subject, from, to, date, text string) Item {
		return Item{Text: "# Inbox.mbox > ## " + subject + "\n\n- From: " + from + "\n- To: " + to + "\n- Date: " + date + "\n\n" + text + " " + id, Metadata: map[string]any{"source": "Inbox.mbox"}}
	}
	event := func(id, title, date string) Item {
		return Item{Text: "# home.ics > ## " + title + "\n\n- Date: " + date + "\n\n" + id, Metadata: map[string]any{"source": "home.ics"}}
	}
	s := latestSearcher(t, []Item{
		mail("m1", "Kombi bakımı", "Ali Kaya", "ben", "2026-09-14 10:00", "Usta yarın gelecek."),
		mail("m2", "Yemek", "Ali Kaya", "ben", "2026-11-02 10:00", "Fırını ısıt."),
		mail("m3", "Re: Yemek", "ben", "Ali Kaya", "2026-11-03 10:00", "Teşekkürler."),
		mail("m4", "Kombi bakımı", "Şule Demir", "ben", "2026-12-20 10:00", "Ali Kaya yazdı mı?"),
		event("e1", "Diş hekimi", "2026-12-10 14:00"),
		event("e2", "Diş hekimi", "2027-01-05 14:00"),
		event("e3", "Diş hekimi", "2027-02-05 14:00"),
		event("e4", "Berber", "2026-12-29 14:00"),
		{Text: "Diş hekimi randevusu için en son ne zaman aranmalı, bir sonraki kontrol", Metadata: map[string]any{"source": "saglik.txt"}},
	})
	s.now = func() time.Time { return time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC) }
	for query, want := range map[string]string{
		"Ali Kaya'nın son maili":            "m2",
		"Ali Kaya en son ne yazdı":          "m2",
		"Ali Kaya'ya yazdığım son mail":     "m3",
		"Ali Kaya'nın en eski maili":        "m1",
		"kombi hakkındaki son mail":         "m4",
		"latest mail":                       "m4",
		"bir sonraki diş hekimi randevum":   "e2",
		"son diş hekimi randevusu ne zaman": "e1",
		"sıradaki randevum":                 "e4",
	} {
		rs, err := s.Search(context.Background(), query, WithTopK(5))
		if err != nil || len(rs) == 0 || !strings.HasSuffix(rs[0].Text, want) {
			t.Errorf("%q: %v, %+v, want %s", query, err, rs, want)
		}
		for i := 1; i < len(rs); i++ {
			if rs[i].Score > rs[i-1].Score {
				t.Errorf("%q: scores do not fall", query)
			}
		}
	}
	rs, err := s.Search(context.Background(), "Ali Kaya'nın son maili", WithTopK(5), WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpEqual, Value: "home.ics"}))
	for _, r := range rs {
		if resultFile(r) != "home.ics" {
			t.Errorf("filter ignored: %q, %v", r.Text, err)
		}
	}
}

func TestEventRepeats(t *testing.T) {
	for rule, want := range map[string]string{
		"FREQ=WEEKLY;BYDAY=MO": "weekly", "FREQ=WEEKLY;INTERVAL=2": "every 2 weeks", "FREQ=DAILY;INTERVAL=1": "daily",
		"FREQ=DAILY;INTERVAL=3;UNTIL=20270630T000000Z": "every 3 days until 2027-06-30", "FREQ=YEARLY;UNTIL=20300101": "yearly until 2030-01-01", "": "",
		"FREQ=WEEKLY;BYDAY=FR,MO,WE": "weekly on Monday, Wednesday, Friday", "FREQ=WEEKLY;BYDAY=TU": "weekly on Tuesday",
		"FREQ=WEEKLY;COUNT=10": "weekly until 2020-03-09", "FREQ=WEEKLY;COUNT=4;BYDAY=MO,WE": "weekly on Monday, Wednesday until 2020-01-15",
		"FREQ=MONTHLY;BYDAY=2MO": "monthly on the 2nd Monday", "FREQ=MONTHLY;BYDAY=FR;BYSETPOS=-1": "monthly on the last Friday", "FREQ=MONTHLY;BYDAY=1TU;COUNT=2": "monthly on the 1st Tuesday until 2020-02-04",
		"FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR": "weekly on Monday, Tuesday, Wednesday, Thursday, Friday", "FREQ=YEARLY;BYMONTH=1;BYDAY=1MO": "yearly on the 1st Monday",
		"FREQ=MONTHLY;BYMONTHDAY=6": "monthly", "FREQ=MONTHLY;BYMONTHDAY=1,15": "monthly, on other days too", "FREQ=MONTHLY;BYDAY=MO,TU": "monthly, on other days too", "FREQ=WEEKLY;BYDAY=XX": "weekly, on other days too",
		"FREQ=YEARLY;BYMONTH=3": "yearly, on other days too", "FREQ=SECONDLY;COUNT=5": "secondly",
	} {
		if got := eventRepeats(rule, "2020-01-06 18:00"); got != want { // a Monday
			t.Errorf("%q: %q, want %q", rule, got, want)
		}
	}
	if got := eventRepeats("FREQ=WEEKLY;COUNT=2", ""); got != "weekly" {
		t.Errorf("without a start: %q", got)
	}
}

// TestEntriesOfSeveralIndexes: the last mail of all indexes comes first, and an index
// that has only guessed does not outweigh one that holds the words.
func TestEntriesOfSeveralIndexes(t *testing.T) {
	entry := func(id int64, index string, score float32, head float64, day int) SearchResult {
		return SearchResult{ID: id, Score: score, Metadata: map[string]any{"source": "a.mbox", indexMetaKey: index},
			entry: &entryOrder{head: head, at: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC)}}
	}
	in := []SearchResult{{ID: 9, Score: 1}, entry(1, "a", 0.9, 1, 3), entry(1, "b", 0.8, 0.95, 7), entry(2, "c", 0.7, 0, 9), entry(3, "a", 0.6, 1, 5)}
	got := LatestFirst("Ali'nin son maili", in)
	var ids []string
	for i, r := range got {
		index, _ := r.Metadata[indexMetaKey].(string)
		ids = append(ids, index+strconv.Itoa(int(r.ID)))
		if r.Score != in[i].Score {
			t.Errorf("score %v in place %d, want %v", r.Score, i, in[i].Score)
		}
	}
	if s := strings.Join(ids, " "); s != "b1 a3 a1 9 c2" {
		t.Errorf("order %s", s)
	}
	if got := LatestFirst("Ali'nin maili", in); got[0].ID != 9 {
		t.Errorf("moved without a question for the last: %+v", got[0])
	}
}

// TestRankMultiSearch: the results of several indexes in one order, with their own
// metadata.
func TestRankMultiSearch(t *testing.T) {
	at := func(day int) *entryOrder {
		return &entryOrder{head: 1, at: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC)}
	}
	in := []MultiSearchResult{
		{Index: "a", SearchResult: SearchResult{Score: 0.5, Text: "a1", Metadata: map[string]any{"source": "x.mbox"}, entry: at(3)}},
		{Index: "a", SearchResult: SearchResult{Score: 0.9, Text: "a2"}},
		{Index: "b", SearchResult: SearchResult{Score: 0.7, Text: "b1", Metadata: map[string]any{"source": "y.mbox"}, entry: at(5)}},
	}
	for query, want := range map[string]string{"last mail": "b1 a1 a2", "mail": "a2 b1 a1"} {
		var got []string
		for i, r := range RankMultiSearch(query, in, 2, 0.5) {
			got = append(got, r.Text)
			if r.Index != r.Text[:1] || r.Metadata[indexMetaKey] != nil || r.Score != []float32{0.9, 0.7, 0.5}[i] {
				t.Errorf("%q: result %d is %+v", query, i, r)
			}
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%q: %s, want %s", query, s, want)
		}
	}
}

func datedMail(file, subject, from, date, text string) Item {
	return Item{Text: "# " + file + " > ## " + subject + "\n\n- From: " + from + "\n- To: ben\n- Date: " + date + "\n\n" + text, Metadata: map[string]any{"source": file}}
}

func datedEvent(title, date string) Item {
	return Item{Text: "# home.ics > ## " + title + "\n\n- Date: " + date, Metadata: map[string]any{"source": "home.ics"}}
}

func plainItem(file, text string) Item {
	return Item{Text: text, Metadata: map[string]any{"source": file}}
}

// firstResults searches on 28 December 2026 and compares the start of the first result.
func firstResults(t *testing.T, s *LeannSearcher, want map[string]string, opts ...SearchOption) {
	t.Helper()
	s.now = func() time.Time { return time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC) }
	for query, start := range want {
		rs, err := s.Search(context.Background(), query, append([]SearchOption{WithTopK(5)}, opts...)...)
		if err != nil || len(rs) == 0 {
			t.Errorf("%q: %v, %v", query, rs, err)
			continue
		}
		_, title, _ := strings.Cut(rs[0].Text, "> ## ")
		if title == "" {
			title = resultFile(rs[0])
		}
		if !strings.HasPrefix(strings.ReplaceAll(title, "\n", " "), start) {
			t.Errorf("%q: %q, want %q", query, title, start)
		}
	}
}

// TestLastEntryBetweenOthers: passages without a date are between the messages.
func TestLastEntryBetweenOthers(t *testing.T) {
	s := latestSearcher(t, []Item{
		datedMail("Inbox.mbox", "A", "Ali Kaya", "2026-12-25 10:00", "x"), datedMail("Inbox.mbox", "B", "Can Öz", "2026-12-01 10:00", "x"),
		plainItem("Inbox.mbox", "continued text of B"), datedMail("Inbox.mbox", "C", "Can Öz", "2026-12-24 10:00", "x"),
	})
	firstResults(t, s, map[string]string{"son mail": "A ", "last mail": "A ", "en eski e-posta": "B "})
	firstResults(t, s, map[string]string{"son mail": "A "}, WithMinScore(0.1))
}

// TestLastEntryOfNamesLikeVerbs: Martin, LinkedIn and Aydın end like a Turkish verb.
func TestLastEntryOfNamesLikeVerbs(t *testing.T) {
	s := latestSearcher(t, []Item{
		datedMail("Inbox.mbox", "Kredi kartı ekstresi", "Garanti", "2026-10-02 10:00", "Ekstreniz ektedir."),
		datedMail("Inbox.mbox", "Toplantı", "Aydın Demir", "2026-11-02 10:00", "Yarın."), datedMail("Inbox.mbox", "New connection", "LinkedIn", "2026-09-02 10:00", "You have a request."),
		datedMail("Inbox.mbox", "Report", "Martin Weber", "2026-08-02 10:00", "See the file."), datedMail("Inbox.mbox", "Yemek", "Ali Kaya", "2026-12-20 10:00", "Fırını ısıt."),
		datedEvent("Diş hekimi", "2026-12-27 14:00"), datedEvent("Toplantı", "2026-12-20 14:00"), datedEvent("Berber", "2026-12-29 14:00"), datedEvent("Toplantı", "2027-01-05 14:00"),
	})
	firstResults(t, s, map[string]string{
		"last mail from Martin": "Report", "last email from LinkedIn": "New", "Aydın'ın son maili": "Toplantı  - From", "son kredi maili": "Kredi",
		"Ali Kaya en son ne yazdı?": "Yemek", "bir sonraki toplantım ne zaman": "Toplantı  - Date: 2027", "son toplantı ne zaman": "Toplantı  - Date: 2026",
	})
}

// TestEntriesLeaveOthersAlone: minutes of meetings and source code are not asked for
// with an event or a mail.
func TestEntriesLeaveOthersAlone(t *testing.T) {
	items := []Item{
		datedEvent("Team meeting", "2026-12-15 10:00"), datedEvent("Ekip toplantısı", "2026-12-16 10:00"), datedEvent("Team meeting", "2027-01-05 10:00"),
		datedMail("Inbox.mbox", "Hello", "Can Öz", "2026-12-20 10:00", "How are you? I stored the boxes."),
		plainItem("chat/store.go", "// SaveLast stores the last message of a chat; how it is stored: in the session"),
	}
	for m := 1; m <= 9; m++ {
		items = append(items, plainItem(fmt.Sprintf("meeting minutes 2026-%02d.txt", m), fmt.Sprintf("Minutes of the team meeting. Decisions: budget %d approved.", m)),
			plainItem(fmt.Sprintf("toplantı tutanağı 2026-%02d.txt", m), fmt.Sprintf("Ekip toplantısı tutanağı. Kararlar: bütçe %d onaylandı.", m)))
	}
	s := latestSearcher(t, items)
	firstResults(t, s, map[string]string{
		"latest meeting minutes": "meeting minutes 2026-09", "son toplantı tutanağı": "toplantı tutanağı 2026-09", "how is the last message of the chat stored": "chat/store.go",
	}, WithHybridAlpha(0))
	for query, want := range map[string]bool{
		"minutes of the last meeting": false, "decisions of the next meeting": false, "son toplantının kararları": false, "how is the last message stored": false,
		"bir sonraki team meeting": true,
	} {
		rs, err := s.Search(context.Background(), query, WithTopK(10))
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(rs, func(r SearchResult) bool { return r.entry != nil }); got != want {
			t.Errorf("%q: placed by date %v, want %v", query, got, want)
		}
	}
}

func TestEntriesOfOthersWithTheSurname(t *testing.T) {
	var in []MultiSearchResult
	for name, item := range map[string]Item{"a": datedMail("a.mbox", "Kombi", "Ali Kaya", "2026-10-02 10:00", "Usta."), "b": datedMail("b.mbox", "Fatura", "Mehmet Kaya", "2026-12-02 10:00", "Ek.")} {
		s := latestSearcher(t, []Item{item, plainItem("x.txt", "Bahçe")})
		s.now = func() time.Time { return time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC) }
		rs, err := s.Search(context.Background(), "Ali Kaya'nın son maili", WithTopK(5))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			in = append(in, MultiSearchResult{Index: name, SearchResult: r})
		}
	}
	if got := RankMultiSearch("Ali Kaya'nın son maili", in, 2, 0.7); got[0].Index != "a" {
		t.Errorf("first is %q", got[0].Text)
	}
}

func TestLastEntryCopiesAndFilter(t *testing.T) {
	var items []Item
	for i := 1; i <= 6; i++ {
		for _, dir := range []string{"mail/", "copy/"} {
			it := datedMail("Inbox.mbox", fmt.Sprintf("Kombi %d", i), "Ali Kaya", fmt.Sprintf("2026-11-%02d 10:00", i), "Usta "+strings.Repeat("gelecek ", i))
			it.Metadata = map[string]any{"source": dir + "Inbox.mbox"}
			items = append(items, it)
		}
	}
	for i := range maxEntries + 5 {
		items = append(items, datedMail("new.mbox", fmt.Sprint("N", i), "Can Öz", "2026-12-02 10:00", "x"))
	}
	s := latestSearcher(t, items)
	firstResults(t, s, map[string]string{"son mail": "Kombi 6"}, WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpEqual, Value: "mail/Inbox.mbox"}))
	rs, err := s.Search(context.Background(), "Ali Kaya'nın son maili", WithTopK(4))
	seen := map[string]bool{}
	for _, r := range rs {
		seen[r.Text] = true
	}
	if err != nil || len(rs) != 4 || len(seen) != 4 {
		t.Errorf("%d results, %d texts, %v", len(rs), len(seen), err)
	}
}

// TestFollowUpKeepsLastEntry: one index is not placed again by rows that belong to
// another question.
func TestFollowUpKeepsLastEntry(t *testing.T) {
	in := []MultiSearchResult{
		{Index: "a", SearchResult: SearchResult{Score: 0.9, Text: "last", Metadata: map[string]any{"source": "a.mbox"}, entry: &entryOrder{}}},
		{Index: "a", SearchResult: SearchResult{Score: 0.5, Text: "other", tableRow: 1, Metadata: map[string]any{"source": "a.mbox"}}},
	}
	for indexes := 1; indexes <= 2; indexes++ {
		if got := RankMultiSearch("peki orada ne yazmış?", in, indexes, 0.7); got[0].Text != "last" {
			t.Errorf("%d indexes: first is %q", indexes, got[0].Text)
		}
	}
}

// TestLastOfVersionsAndTalks: the newest mail policy is a document, and what was said
// at the last meeting is not in the calendar.
func TestLastOfVersionsAndTalks(t *testing.T) {
	items := []Item{
		datedMail("Inbox.mbox", "E-posta politikası hakkında", "Can Öz", "2026-02-02 10:00", "Okudunuz mu?"), datedMail("Inbox.mbox", "Sprint 3 raporu", "Can Öz", "2026-05-02 10:00", "x"), datedMail("Inbox.mbox", "Yemek", "Ali Kaya", "2026-06-02 10:00", "x"),
		datedEvent("Ekip toplantısı", "2026-12-15 10:00"), datedEvent("Ekip toplantısı", "2027-01-05 10:00"), plainItem("notlar/a.txt", "Ekip toplantısı tutanağı. Bütçe konuşuldu."),
	}
	for v := 1; v <= 4; v++ {
		items = append(items, plainItem(fmt.Sprintf("e-posta politikası v%d.docx", v), fmt.Sprintf("Şirket e-posta politikası. Ekler en fazla %d MB olabilir.", v*10)))
	}
	s := latestSearcher(t, items)
	firstResults(t, s, map[string]string{"son 3 mail": "Yemek", "summarize my last 3 emails": "Yemek"})
	firstResults(t, s, map[string]string{"en güncel e-posta politikası": "e-posta politikası v4"}, WithHybridAlpha(0))
	if rs, asked := topResults(t, s, "son ekip toplantısında ne konuştuk?"); asked {
		t.Errorf("told to be the last one: %q", rs[0].Text)
	}
}
