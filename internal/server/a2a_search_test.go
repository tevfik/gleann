package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Without an index the passages of all indexes count: "idx" comes first by
// name and has more than enough hits of its own. A damaged index is no reason
// to answer nothing.
func TestA2A_NoIndexUsesAllOfThem(t *testing.T) {
	s, h, rec := newAskServer(t)
	w := postObj(h, "/api/indexes/zoo/build", map[string]any{"texts": []string{"the quetzal eats alpha avocados"}})
	if w.Code != http.StatusOK {
		t.Fatalf("build: %d %s", w.Code, w.Body.String())
	}
	broken := filepath.Join(s.config.IndexDir, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "broken.meta.json"), []byte(`{"name":"broken","backend":"hnsw"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := s.a2aSearchHandler(a2a.SkillContext{Query: "what does the quetzal eat"})
	if err != nil || !strings.HasPrefix(out, "[zoo] ") {
		t.Errorf("search: err=%v %q", err, out)
	}
	if _, err = s.a2aAskHandler(a2a.SkillContext{Query: "what does the quetzal eat"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(rec.last(t)); !strings.Contains(string(b), "avocados") {
		t.Errorf("the passage did not reach the model: %.600s", b)
	}
}

// A question about a time gets all short documents of that time, over several indexes too.
func TestA2A_AllShortDocumentsOfATime(t *testing.T) {
	s, _, _ := newBuildServer(t)
	for _, name := range []string{"power", "water"} {
		bills := map[string]string{}
		for month := 1; month <= 12; month++ {
			bills[fmt.Sprintf("2026-%02d %s.md", month, name)] = fmt.Sprintf("# Bill\n\nThe %s bill of month %d.\n", name, month)
		}
		buildFormat2DocsIndex(t, s, name, bills)
	}
	search := indexesSearcher{s, []string{"power", "water"}}
	for _, c := range []struct {
		opts []gleann.SearchOption
		want int
	}{
		{[]gleann.SearchOption{gleann.WithTopK(10), gleann.WithDates("2026", "2026"), gleann.WithFilledTime()}, 24},
		{[]gleann.SearchOption{gleann.WithTopK(10), gleann.WithDates("2026", "2026")}, 10},
	} {
		got, err := search.Search(context.Background(), "bill", c.opts...)
		if err != nil || len(got) != c.want {
			t.Errorf("%d results, want %d (%v)", len(got), c.want, err)
		}
	}
}
