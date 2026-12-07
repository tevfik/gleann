package gleann

import (
	"context"
	"strings"
	"testing"
)

func instantPrefixItems() []Item {
	return []Item{
		{Text: "alpha", Metadata: map[string]any{"source": "a.md"}},
		{Text: "beta", Metadata: map[string]any{"source": "b.md"}},
	}
}

func allHavePrefix(t *testing.T, texts []string, prefix string) {
	t.Helper()
	if len(texts) == 0 {
		t.Fatal("the embedder saw no texts")
	}
	for _, txt := range texts {
		if !strings.HasPrefix(txt, prefix) {
			t.Errorf("embedded %q, want prefix %q", txt, prefix)
		}
	}
}

// The first vectors of a lexical-only (--instant) index are embedded with the prompts a normal build uses, and the
// meta records them.
func TestInstantIndexFirstVectorsGetPrefixes(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		cfg   Config
		model string
		pp    string
		qp    string
	}{
		{"e5", Config{}, "multilingual-e5-small", "passage: ", "query: "},
		{"template", Config{BuildPromptTemplate: "Doc: ", QueryPromptTemplate: "Q: "}, "some-model", "Doc: ", "Q: "},
		{"plain", Config{}, "plain-model", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			b, _ := newTestBuilder(t, dir, 8)
			emb := &recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: tc.model}
			b.embedder = emb
			b.config = tc.cfg
			b.config.IndexDir, b.config.Backend = dir, "hnsw"
			if err := b.BuildLexicalOnly("idx", instantPrefixItems()); err != nil {
				t.Fatal(err)
			}
			if m, _ := GetIndexMeta(dir, "idx"); m.PassagePrefix != "" || !m.LexicalOnly {
				t.Fatalf("lexical-only meta %+v", m)
			}
			if _, err := b.Compact(ctx, "idx"); err != nil {
				t.Fatal(err)
			}
			if tc.pp != "" {
				allHavePrefix(t, emb.texts, tc.pp)
			}
			m, err := GetIndexMeta(dir, "idx")
			if err != nil || m.LexicalOnly || !m.VectorReady {
				t.Fatalf("meta %+v %v", m, err)
			}
			if m.PassagePrefix != tc.pp || m.QueryPrefix != tc.qp {
				t.Errorf("recorded prefixes %q / %q, want %q / %q", m.PassagePrefix, m.QueryPrefix, tc.pp, tc.qp)
			}
			if tc.pp == "" {
				for _, txt := range emb.texts {
					if txt != "alpha" && txt != "beta" {
						t.Errorf("embedded %q", txt)
					}
				}
			}
		})
	}
}

// An index that already has vectors keeps its recorded prefixes through a compaction, whatever the embedder or the
// configuration would pick now (also an index from before prefixes existed, which records none).
func TestCompactKeepsRecordedPrefixes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b, _ := newTestBuilder(t, dir, 8)
	emb := &recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: "multilingual-e5-small"}
	b.embedder = emb
	if err := b.Build(ctx, "idx", instantPrefixItems()); err != nil {
		t.Fatal(err)
	}
	if m, _ := GetIndexMeta(dir, "idx"); m.PassagePrefix != "passage: " || m.QueryPrefix != "query: " {
		t.Fatalf("a normal build recorded %+v", m)
	}
	emb.texts = nil
	b.config.BuildPromptTemplate, b.config.QueryPromptTemplate = "Other: ", "OtherQ: "
	if _, err := b.Compact(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	allHavePrefix(t, emb.texts, "passage: ")
	if m, _ := GetIndexMeta(dir, "idx"); m.PassagePrefix != "passage: " || m.QueryPrefix != "query: " {
		t.Errorf("compaction changed the prefixes: %+v", m)
	}

	// Pre-prefix index: vectors, no recorded prefix. Compaction must not start prefixing.
	if err := UpdateIndexMeta(dir, "idx", func(m *IndexMeta) { m.PassagePrefix, m.QueryPrefix = "", "" }); err != nil {
		t.Fatal(err)
	}
	b.config.BuildPromptTemplate, b.config.QueryPromptTemplate = "", ""
	emb.texts = nil
	if _, err := b.Compact(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	for _, txt := range emb.texts {
		if strings.Contains(txt, ": ") {
			t.Errorf("old index re-embedded with a prefix: %q", txt)
		}
	}
	if m, _ := GetIndexMeta(dir, "idx"); m.PassagePrefix != "" || m.QueryPrefix != "" {
		t.Errorf("compaction recorded prefixes on an old index: %+v", m)
	}
}
