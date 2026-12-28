package gleann

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSearchFindsTheRowOfATable(t *testing.T) {
	first := []string{"Ayşe", "Can", "Elif", "Kemal", "Selin", "Burak"}
	last := []string{"Kaya", "Demir", "Polat", "Koç", "Arslan", "Çelik"}
	var items []Item
	part := func() string { return "# staff\n\n| Ad | Telefon |\n| --- | --- |\n" }
	n := 0
	where := map[string]int{}
	for i, f := range first { // every part holds every name, but each person once
		for j, l := range last {
			where[f+" "+l] = (i + j) % 6
		}
	}
	for p := range 6 {
		rows := part()
		for who, at := range where {
			if at == p {
				n++
				rows += fmt.Sprintf("| %s | 0531 737 %02d %02d |\n", who, p, n)
			}
		}
		items = append(items, Item{Text: rows, Metadata: map[string]any{"source": "staff.csv", "part": p, "is_table": true}})
	}
	items = append(items, Item{Text: "Ayşe Kaya telefon etti.", Metadata: map[string]any{"source": "note.txt"}})
	s := latestSearcher(t, items)
	for who, at := range where {
		rs, err := s.Search(context.Background(), who+" telefon", WithTopK(3))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(rs, isTable)
		if i < 0 || !strings.Contains(rs[i].Text, "| "+who+" |") {
			t.Errorf("%s: %v, want part %d first", who, rs, at)
		}
	}
	// The parts that a filter leaves out do not come back.
	rs, err := s.Search(context.Background(), "Ayşe Kaya", WithTopK(3), WithMetadataFilter(MetadataFilter{Field: "part", Operator: OpGreaterThan, Value: 0}))
	if err != nil || len(rs) == 0 || strings.Contains(rs[0].Text, "| Ayşe Kaya |") {
		t.Errorf("with a filter: %v, %v", rs, err)
	}
	// By words only too.
	rs, err = s.Search(context.Background(), "Can Demir", WithTopK(3), WithHybridAlpha(0))
	if err != nil || len(rs) == 0 || !strings.Contains(rs[0].Text, "Can Demir") {
		t.Errorf("by words: %v, %v", resultFiles(rs), err)
	}
}

func TestPlaceTables(t *testing.T) {
	table := func(id int64, score, row float32) SearchResult {
		return SearchResult{ID: id, Score: score, tableRow: row, Metadata: map[string]any{"is_table": true}}
	}
	rs := []SearchResult{table(1, 0.9, 0.2), {ID: 2, Score: 0.8}, table(3, 0.7, 0.2), table(4, 0.1, 1)}
	placeTables(rs)
	var ids []int64
	var scores []float32
	for _, r := range rs {
		ids, scores = append(ids, r.ID), append(scores, r.Score)
	}
	if !reflect.DeepEqual(ids, []int64{4, 2, 1, 3}) || !reflect.DeepEqual(scores, []float32{0.9, 0.8, 0.7, 0.1}) {
		t.Errorf("order %v, scores %v", ids, scores)
	}
	placeTables(nil)
	one := []SearchResult{{ID: 1}, table(2, 1, 1)}
	placeTables(one)
	if one[0].ID != 1 {
		t.Error("a single table moved")
	}
}

func TestCSVIsReadWithoutTheDocumentPlugin(t *testing.T) {
	m := &PluginManager{Registry: &PluginRegistry{Plugins: []Plugin{
		{Name: "gleann-plugin-docs", Capabilities: []string{CapDocumentExtraction}, Extensions: []string{".csv", ".pdf"}},
	}}}
	if p := m.FindDocumentExtractor(".CSV"); p != nil {
		t.Errorf("csv goes to %s", p.Name)
	}
	if p := m.FindDocumentExtractor(".pdf"); p == nil {
		t.Error("pdf has no plugin")
	}
	m.Registry.Plugins[0].Name = "my-tables"
	if p := m.FindDocumentExtractor(".csv"); p == nil {
		t.Error("another plugin for csv is not used")
	}
}

// TestPlaceEntries: messages, events and contacts are compared like rows, contacts
// also by their whole name.
func TestPlaceEntries(t *testing.T) {
	entry := func(id int64, file string, score, share float32, whole bool) SearchResult {
		return SearchResult{ID: id, Score: score, tableRow: share, wholeName: whole, Metadata: map[string]any{"source": file}}
	}
	for name, c := range map[string]struct {
		in   []SearchResult
		want []int64
	}{
		"most words": {[]SearchResult{entry(1, "a.mbox", 0.9, 0.5, false), entry(2, "note.txt", 0.8, 0, false), entry(3, "a.mbox", 0.7, 1, false)}, []int64{3, 2, 1}},
		"few words":  {[]SearchResult{entry(1, "a.mbox", 0.9, 0.2, false), entry(2, "a.ics", 0.8, 0.5, false)}, []int64{1, 2}},
		// A contact goes before other contacts, not before the mail of the same person.
		"whole name": {[]SearchResult{entry(1, "a.mbox", 0.9, 0.5, false), entry(2, "a.vcf", 0.8, 0.5, false), entry(3, "a.vcf", 0.7, 0.5, true)}, []int64{1, 3, 2}},
	} {
		placeTables(c.in)
		var got []int64
		for i, r := range c.in {
			got = append(got, r.ID)
			if i > 0 && r.Score > c.in[i-1].Score {
				t.Errorf("%s: scores do not fall", name)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestContactNamedIn(t *testing.T) {
	contact := SearchResult{Text: "# people.vcf > ## Barış Aslan\n\n- Phone: 1", Metadata: map[string]any{"source": "people.vcf"}}
	for query, want := range map[string]bool{
		"Barış Aslan telefon numarası": true, "baris aslanın telefonu": true, "phone number of Aslan, Barış": true,
		"Barış Arslan telefonu": false, "Barış telefonu": false, "": false,
	} {
		if got := contactNamedIn(query)(contact); got != want {
			t.Errorf("%q: %v", query, got)
		}
	}
	mail := SearchResult{Text: contact.Text, Metadata: map[string]any{"source": "a.mbox"}}
	if contactNamedIn("Barış Aslan")(mail) {
		t.Error("a mail is no contact")
	}
}
