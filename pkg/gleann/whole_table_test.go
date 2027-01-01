package gleann

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/tevfik/gleann/modules/chunking"
)

// boats is a table of n boats, cut into parts as a file is.
func boats(t *testing.T, file string, n int, before string) (items []Item) {
	t.Helper()
	var text strings.Builder
	text.WriteString(before + "| Boat | Harbour | Paid until |\n| --- | --- | --- |\n")
	for i := range n {
		fmt.Fprintf(&text, "| boat-%03d | harbour | 2027-%02d |\n", i, 1+i%12)
	}
	for i, c := range chunking.NewMarkdownChunker(60, 0).ChunkMarkdown(text.String(), file) {
		md := maps.Clone(c.Metadata)
		md["source"], md["chunk_index"] = file, i
		items = append(items, Item{Text: c.Text, Metadata: md})
	}
	return items
}

func self(r *SearchResult) *SearchResult { return r }

// boatsIn is how many boats stand in the results, in order, and how often the names of
// the columns do.
func boatsIn(t *testing.T, rs []SearchResult) (rows, heads int) {
	t.Helper()
	for _, r := range rs {
		heads += strings.Count(r.Text, "| Boat |")
		last := -1
		for i := range 400 {
			if at := strings.Index(r.Text, fmt.Sprintf("| boat-%03d |", i)); at >= 0 {
				if rows++; at < last {
					t.Errorf("boat-%03d stands before the row above it", i)
				}
				last = at
			}
		}
	}
	return rows, heads
}

func TestWholeTables(t *testing.T) {
	ctx := context.Background()
	note := Item{Text: "Every boat in the harbour has a number.", Metadata: map[string]any{"source": "note.md"}}
	search := func(t *testing.T, s Searcher, opts ...SearchOption) []SearchResult {
		t.Helper()
		rs, err := s.Search(ctx, "boat harbour paid", append([]SearchOption{WithTopK(4)}, opts...)...)
		if err != nil || len(rs) == 0 {
			t.Fatalf("%d results, %v", len(rs), err)
		}
		return rs
	}

	t.Run("sizes", func(t *testing.T) {
		for _, c := range []struct {
			name        string
			n, top, max int
			whole       bool
		}{
			{name: "a table that fits", n: 40, top: 4, whole: true},
			{name: "one part brings in a short one", n: 40, top: 1, whole: true},
			{name: "one part of a short one, with room", n: 20, top: 2, whole: true},
			{name: "too long for the passages", n: 300, top: 4},
			{name: "too long for the caller", n: 40, top: 4, max: 900},
			{name: "no longer than the caller allows", n: 40, top: 4, max: 2500, whole: true},
		} {
			s := builtSearcher(t, append(boats(t, "boats.csv", c.n, ""), note))
			found := search(t, s, WithWholeTables(), WithTopK(c.top))
			before, _ := boatsIn(t, found)
			rs := WholeTables(found, self, c.max)
			rows, heads := boatsIn(t, rs)
			if c.whole && (rows != c.n || heads != 1) || !c.whole && (rows != before || rows >= c.n) {
				t.Errorf("%s: %d of %d rows (%d before) under %d heads", c.name, rows, c.n, before, heads)
			}
			if again, _ := boatsIn(t, found); again != before {
				t.Errorf("%s: the results of the caller were changed", c.name)
			}
		}
	})

	t.Run("places", func(t *testing.T) {
		long, short := &wholeTable{index: "i", source: "long", text: strings.Repeat("x", 7000), room: 15000}, &wholeTable{index: "i", source: "short", text: strings.Repeat("y", 5000), room: 15000}
		part := func(t *wholeTable) SearchResult {
			return SearchResult{Text: strings.Repeat("p", 1000), table: t, Metadata: map[string]any{"is_table": true}}
		}
		other := SearchResult{Text: strings.Repeat("o", 1000)}
		for _, c := range []struct {
			name  string
			items []SearchResult
			max   int
			want  string // the first letter and the length of each
		}{
			{"one part of a long one", []SearchResult{other, part(long)}, 0, "o1000 p1000"},
			{"two parts of a long one", []SearchResult{part(long), other, part(long)}, 0, "x7000 o1000"},
			{"at the place of the first", []SearchResult{other, part(short), other, part(short)}, 0, "o1000 y5000 o1000"},
			{"both", []SearchResult{part(short), part(long), part(long), other}, 0, "y5000 x7000 o1000"},
			{"room for one", []SearchResult{part(long), part(short), part(long)}, 9000, "x7000 p1000"},
			{"more text already than topK usual passages", []SearchResult{{Text: strings.Repeat("o", 20000)}, part(short)}, 0, "o20000 p1000"},
			{"none", nil, 0, ""},
		} {
			var got []string
			for _, r := range WholeTables(c.items, self, c.max) {
				got = append(got, fmt.Sprint(r.Text[:1], len(r.Text)))
			}
			if g := strings.Join(got, " "); g != c.want {
				t.Errorf("%s: %s, want %s", c.name, g, c.want)
			}
		}
	})

	t.Run("in a chat", func(t *testing.T) {
		s := builtSearcher(t, append(boats(t, "boats.csv", 40, ""), note))
		for _, c := range []struct {
			mode   string
			budget int
			whole  bool
		}{{"", 0, true}, {"expand", 0, true}, {"none", 0, false}, {"", 4000, false}} {
			chat := &LeannChat{searcher: s, config: ChatConfig{ContextMode: c.mode, ContextBudget: c.budget, DisableParentMerge: true}}
			found, err := chat.searchFresh(ctx, "boat harbour paid", WithTopK(4))
			if err != nil {
				t.Fatal(err)
			}
			if rows, _ := boatsIn(t, chat.prepareContextResults(ctx, found)); (rows == 40) != c.whole {
				t.Errorf("mode %q, budget %d: %d of 40 rows", c.mode, c.budget, rows)
			}
		}
	})

	t.Run("only when asked for", func(t *testing.T) {
		s := builtSearcher(t, append(boats(t, "boats.csv", 40, ""), note))
		rs := WholeTables(search(t, s), self, 0)
		if rows, _ := boatsIn(t, rs); rows == 40 {
			t.Error("a plain search gave the whole table")
		}
	})

	t.Run("what it is", func(t *testing.T) {
		items := boats(t, "boats.csv", 40, "# List\n\nThe boats of this year.\n\n")
		s := builtSearcher(t, append(items, note))
		for _, r := range WholeTables(search(t, s, WithWholeTables(), WithTopK(6)), self, 0) {
			if r.Metadata[metaTableWhole] != true {
				if isTable(r) {
					t.Errorf("a part stayed beside the table: %v", r.Metadata)
				}
				continue
			}
			if r.Metadata["table_rows"] != 40 || r.Metadata["table_subchunk"] != nil || r.Metadata["total_table_subchunks"] != nil || r.Metadata["source"] != "boats.csv" || r.table != nil {
				t.Errorf("metadata %v", r.Metadata)
			}
			p, err := s.passages.Get(r.ID)
			if err != nil || !strings.Contains(p.Text, "boat-000") {
				t.Errorf("its ID is not that of the first part: %v %v", p, err)
			}
			return
		}
		t.Error("no whole table")
	})

	t.Run("two tables", func(t *testing.T) {
		// Of one file, one section and with the same columns; the other one is its copy
		// with other rows.
		items := boats(t, "boats.csv", 20, "")
		second := boats(t, "boats.csv", 20, "")
		for i := range second {
			second[i].Text = strings.ReplaceAll(second[i].Text, "boat-0", "boat-1")
			second[i].Metadata["chunk_index"] = len(items) + i
		}
		s := builtSearcher(t, append(append(items, second...), note))
		rs := WholeTables(search(t, s, WithWholeTables(), WithTopK(8)), self, 0)
		if rows, heads := boatsIn(t, rs); rows != 40 || heads != 2 {
			t.Errorf("%d rows under %d heads, want 40 under 2", rows, heads)
		}
	})

	t.Run("a filter", func(t *testing.T) {
		s := builtSearcher(t, append(boats(t, "boats.csv", 40, ""), note))
		only := func(f MetadataFilter) int {
			rows, _ := boatsIn(t, WholeTables(search(t, s, WithWholeTables(), WithMetadataFilter(f)), self, 0))
			return rows
		}
		if n := only(MetadataFilter{Field: "table_subchunk", Operator: OpLessThan, Value: 2}); n >= 40 {
			t.Error("the parts that a filter leaves out came back")
		}
		if n := only(MetadataFilter{Field: "source", Operator: OpEqual, Value: "boats.csv"}); n != 40 {
			t.Errorf("a filter on the file: %d rows", n)
		}
	})

	t.Run("after an update", func(t *testing.T) {
		cfg, emb := builtIndex(t, append(boats(t, "boats.csv", 20, ""), note))
		b, err := NewBuilder(cfg, emb)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.UpdateIndex(ctx, "idx", boats(t, "boats.csv", 45, ""), []string{"boats.csv"}); err != nil {
			t.Fatal(err)
		}
		s := NewSearcher(cfg, emb)
		if err := s.Load(ctx, "idx"); err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if rows, heads := boatsIn(t, WholeTables(search(t, s, WithWholeTables()), self, 0)); rows != 45 || heads != 1 {
			t.Errorf("%d rows under %d heads", rows, heads)
		}
	})

	t.Run("passages that are not one table", func(t *testing.T) {
		for name, spoil := range map[string]func([]Item) []Item{
			"a part is missing": func(items []Item) []Item { return items[:len(items)-1] },
			"other columns": func(items []Item) []Item {
				items[1].Text = strings.Replace(items[1].Text, "Paid until", "Owner", 1)
				return items
			},
			"no line below them": func(items []Item) []Item {
				items[0].Text = strings.ReplaceAll(items[0].Text, "---", "===")
				return items
			},
		} {
			items := spoil(boats(t, "boats.csv", 40, ""))
			s := builtSearcher(t, append(items, note))
			found := search(t, s, WithWholeTables())
			if rs := WholeTables(found, self, 0); len(rs) != len(found) {
				t.Errorf("%s: %d of %d results", name, len(rs), len(found))
			}
		}
	})

	t.Run("several indexes", func(t *testing.T) {
		// The same file in two indexes are two tables.
		one, two := builtSearcher(t, boats(t, "boats.csv", 20, "")), builtSearcher(t, append(boats(t, "boats.csv", 24, ""), note))
		one.meta.Name, two.meta.Name = "one", "two"
		rs := WholeTables(search(t, NewMultiSearcher(map[string]*LeannSearcher{"one": one, "two": two}), WithWholeTables(), WithTopK(6)), self, 0)
		byIndex := map[string]int{}
		for _, r := range rs {
			n, _ := boatsIn(t, []SearchResult{r})
			if r.Metadata[metaTableWhole] == true {
				byIndex[resultIndex(r)] += n
			}
		}
		if byIndex["two"] != 24 || byIndex["one"] != 20 {
			t.Errorf("rows of the whole tables: %v", byIndex)
		}
	})

	t.Run("a follow-up question", func(t *testing.T) {
		s := builtSearcher(t, append(boats(t, "boats.csv", 40, ""), note))
		rs, err := SearchFollowUp([]string{"which boats are there"}, "and paid until June", func(q string) ([]SearchResult, error) {
			return s.Search(ctx, q, WithTopK(4), WithWholeTables())
		})
		if err != nil {
			t.Fatal(err)
		}
		if rows, heads := boatsIn(t, WholeTables(rs, self, 0)); rows != 40 || heads != 1 {
			t.Errorf("%d rows under %d heads", rows, heads)
		}
	})
}

func TestCutTableHead(t *testing.T) {
	for _, c := range []struct{ text, head, rows string }{
		{"| a | b |\n| --- | :-: |\n| 1 | 2 |", "| a | b |\n| --- | :-: |", "| 1 | 2 |"},
		{"Sheet > May\n| a |\r\n|---|\r\n| --- |\r\n", "Sheet > May\n| a |\r\n|---|", "| --- |"},
		{"| a |\n| --- |", "", ""},
		{"a text - of | words", "", ""},
		{"", "", ""},
	} {
		head, rows, ok := cutTableHead(c.text)
		if ok != (c.rows != "") || ok && (head != c.head || rows != c.rows) {
			t.Errorf("%q: %q, %q, %v", c.text, head, rows, ok)
		}
	}
}
