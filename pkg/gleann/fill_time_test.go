package gleann

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// A question about a time is read from all short documents of that time, not from the
// ten that say it best.
func TestSearchFillsATime(t *testing.T) {
	var items []Item
	for m := 1; m <= 12; m++ {
		for d := 1; d <= 5; d++ {
			items = append(items, datedItem(fmt.Sprintf("bill-%02d-%d.txt", m, d), fmt.Sprintf("2026-%02d-%02d", m, d), fmt.Sprintf("electricity bill number %d%02d", d, m)))
		}
		items = append(items,
			datedItem(fmt.Sprintf("old-%02d.txt", m), fmt.Sprintf("2025-%02d-01", m), fmt.Sprintf("electricity bill number 9%02d", m)),
			datedItem(fmt.Sprintf("report-%02d.txt", m), fmt.Sprintf("2024-%02d-01", m), fmt.Sprintf("electricity report number 8%02d ", m)+strings.Repeat("of the plant ", 150)))
	}
	cfg, emb := builtIndex(t, items)
	s := NewSearcher(cfg, emb)
	if err := s.Load(context.Background(), "idx"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	several := NewMultiSearcher(map[string]*LeannSearcher{"idx": s})

	for _, c := range []struct {
		name string
		want int
		opts []SearchOption
	}{
		{"a search is not a question", 10, []SearchOption{WithDates("2025", "2025")}},
		{"every document of the time", 12, []SearchOption{WithFilledTime(), WithDates("2025", "2025")}},
		{"four times top-k at most", 40, []SearchOption{WithFilledTime(), WithDates("2026", "2026")}},
		{"top-k counts", 12, []SearchOption{WithFilledTime(), WithDates("2026", ""), WithTopK(3)}},
		{"long passages", 10, []SearchOption{WithFilledTime(), WithDates("", "2024")}},
		{"no time", 10, []SearchOption{WithFilledTime()}},
		{"the newest", 10, []SearchOption{WithFilledTime(), WithDates("2026", "2026"), WithOrder(OrderNewest)}},
	} {
		for kind, searcher := range map[string]Searcher{"one index": s, "several": several} {
			got, err := searcher.Search(context.Background(), "electricity", c.opts...)
			if err != nil || len(got) != c.want {
				t.Errorf("%s, %s: %d results, want %d (%v)", c.name, kind, len(got), c.want, err)
			}
		}
	}
}

func TestFilledTopK(t *testing.T) {
	time := []SearchOption{WithFilledTime(), WithDates("2026", "")}
	for _, c := range []struct {
		name                string
		opts                []SearchOption
		n, topK, size, want int
	}{
		{"short ones", time, 100, 10, 200, 40},
		{"until the size of topK full ones", time, 100, 10, 1000, 15},
		{"the first topK in any case", time, 100, 10, 9000, 10},
		{"fewer than topK", time, 3, 10, 200, 3},
		{"all of one index", time, 100, 0, 200, 0},
		{"without the option", []SearchOption{WithDates("2026", "")}, 100, 10, 200, 10},
	} {
		if got := FilledTopK(c.opts, c.n, c.topK, func(int) int { return c.size }); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
