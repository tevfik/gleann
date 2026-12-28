package gleann

import (
	"context"
	"strings"
	"testing"
)

func TestGuessLanguage(t *testing.T) {
	cases := []struct {
		name string
		src  []string
		text []string
		want string
	}{
		{"turkish prose", []string{"a.md", "b.md"}, []string{"Odadaki ışıkları kapattı.", "Toplantı yarın."}, "tr"},
		{"english prose", []string{"a.md", "b.md"}, []string{"Turn the lights off.", "Meeting tomorrow."}, ""},
		{"turkish only in code", []string{"a.go", "b.md"}, []string{"// ışık", "plain text"}, ""},
		{"converted pdf counts as prose", []string{"rapor.pdf"}, []string{"Güneş ışığı"}, "tr"},
		{"no prose", []string{"main.go"}, []string{"package main"}, ""},
	}
	for _, c := range cases {
		got := guessLanguage(len(c.src), func(i int) (string, string) { return passageKind(c.src[i]), c.text[i] })
		if got != c.want {
			t.Errorf("%s: guessLanguage = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestProseLanguageThreshold(t *testing.T) {
	for _, c := range []struct {
		prose, tr int
		want      string
	}{{0, 0, ""}, {1, 1, "tr"}, {20, 1, "tr"}, {21, 1, ""}, {100, 0, ""}} {
		if got := proseLanguage(c.prose, c.tr); got != c.want {
			t.Errorf("proseLanguage(%d, %d) = %q, want %q", c.prose, c.tr, got, c.want)
		}
	}
}

// Turkish documents that come after the first build, as in the later batches of
// a streamed one, switch the Turkish rules on for the whole index.
func TestUpdateWithTurkishDocumentsSwitchesTheRulesOn(t *testing.T) {
	item := func(source, text string) Item {
		return Item{Text: text, Metadata: map[string]any{"source": source, "chunk_index": 0}}
	}
	english := []Item{item("a.md", "Turn the lights off."), item("b.md", "The café opens at nine; bring Işık.")}
	turkish := []Item{item("c.md", "Akşam olunca odadaki ışıkları kapattı."), item("d.md", "Bahçedeki ağaçlar çiçek açtı.")}
	for _, lexicalOnly := range []bool{false, true} {
		dir := t.TempDir()
		b, _ := newFormat2Builder(t, dir, 8)
		ctx := context.Background()
		var err error
		if first := english[:1]; lexicalOnly {
			err = b.BuildLexicalOnly("x", first)
		} else {
			err = b.Build(ctx, "x", first)
		}
		if err != nil {
			t.Fatal(err)
		}
		find := func(query, want string) {
			t.Helper()
			s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, &testEmbedder{dim: 8})
			if err := s.Load(ctx, "x"); err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			rs, err := s.Search(ctx, query, WithTopK(1), WithHybridAlpha(0))
			if err != nil {
				t.Fatal(err)
			}
			if len(rs) == 0 || !strings.Contains(rs[0].Text, want) {
				t.Errorf("lexical only %v, query %q: top hit %v, want the passage with %q", lexicalOnly, query, rs, want)
			}
		}
		open := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, &testEmbedder{dim: 8})
		if err := open.Load(ctx, "x"); err != nil {
			t.Fatal(err)
		}
		defer open.Close()
		for _, items := range [][]Item{english[1:], turkish} {
			if lexicalOnly {
				var st UpdateStats
				err = b.updateLexical(ctx, "x", items, nil, &st)
			} else {
				err = b.UpdateIndex(ctx, "x", items, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		// A searcher that was open meanwhile holds the old rules: it must load again.
		if c, err := open.Change(ctx); err != nil || c != IndexFullReload {
			t.Errorf("lexical only %v: change seen by an open searcher = %v, %v; want a full reload", lexicalOnly, c, err)
		}
		find("IŞIKLARI", "ışıkları")
		find("agaclar", "ağaçlar")
		// Rows from before the switch follow the new rules too.
		find("isik", "Işık")
		find("LIGHTS", "lights")
	}
}

// WP2.4: an upper-case Turkish query matches lower-case Turkish prose (the
// dotless I), and an ASCII-only query matches it too, in a fresh build that
// was never told its language.
func TestTurkishCorpusMatchesUpperCaseAndASCIIQueries(t *testing.T) {
	dir := t.TempDir()
	b, _ := newFormat2Builder(t, dir, 8)
	ctx := context.Background()
	items := []Item{
		{Text: "Akşam olunca odadaki ışıkları kapattı ve uyudu.", Metadata: map[string]any{"source": "a.md", "chunk_index": 0}},
		{Text: "Toplantı yarın sabah dokuzda başlayacak.", Metadata: map[string]any{"source": "b.md", "chunk_index": 0}},
		{Text: "Bahçedeki ağaçlar çiçek açtı.", Metadata: map[string]any{"source": "c.md", "chunk_index": 0}},
	}
	if err := b.Build(ctx, "tr", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, &testEmbedder{dim: 8})
	if err := s.Load(ctx, "tr"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{"IŞIKLARI", "ışıkları", "isiklari"} {
		rs, err := s.Search(ctx, q, WithTopK(1), WithHybridAlpha(0))
		if err != nil {
			t.Fatal(err)
		}
		if len(rs) == 0 || !strings.Contains(rs[0].Text, "ışıkları") {
			t.Errorf("query %q: top hit %v, want the passage with ışıkları", q, rs)
		}
	}
}
