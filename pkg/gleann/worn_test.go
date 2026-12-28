package gleann

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/store"
)

// Many saves of the same files do not wear the word statistics out, with and
// without vectors.
func TestUpdatesRenewWordStatistics(t *testing.T) {
	for _, lexical := range []bool{false, true} {
		ctx, dir := context.Background(), t.TempDir()
		b, _ := newTestBuilder(t, dir, 8)
		update := b.UpdateIndexWithStats
		var err error
		if items := wornItems("water.txt", "power.txt"); lexical {
			_, err = b.BuildPassages("n", items)
			update = b.UpdateLexicalWithStats
		} else {
			err = b.Build(ctx, "n", items)
		}
		for i := 0; i < 12 && err == nil; i++ {
			_, err = update(ctx, "n", wornItems("water.txt"), []string{"water.txt"})
		}
		if err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(filepath.Join(dir, "n", "n.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if worn, err := st.Worn(ctx); err != nil || worn {
			t.Errorf("lexical %v: worn %v, %v", lexical, worn, err)
		}
		st.Close()
	}
}

func wornItems(sources ...string) []Item {
	var items []Item
	for _, s := range sources {
		items = append(items, Item{Text: "amount due 120", Metadata: map[string]any{"source": s}})
	}
	return items
}
