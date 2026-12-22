package indexing

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/tokenest"
	"github.com/tevfik/gleann/pkg/gleann"
)

func longDoc(seed string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Rapor %s\n\n", seed)
	for i := range 150 {
		fmt.Fprintf(&b, "Değerlendirme %s maddesi %d numaralı bölümde açıklanmıştır.", seed, i)
		b.WriteString([]string{" ", "\n\n"}[i%5/4])
	}
	return b.String()
}

func largest(t *testing.T, cfg gleann.Config, name, source string) int {
	t.Helper()
	n := 0
	for _, p := range passageSet(t, cfg, name) {
		if src, text, _ := strings.Cut(p, "|"); source == "" || src == source {
			n = max(n, tokenest.Count(text))
		}
	}
	return n
}

func TestChunkLimitFollowsTheModel(t *testing.T) {
	ctx := context.Background()
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), longDoc("a"))
	writeFile(t, filepath.Join(docs, "b.txt"), strings.TrimPrefix(longDoc("b"), "# "))
	env := newEnv(t)

	build := func(name, model string, set func(*gleann.ChunkConfig)) *gleann.IndexMeta {
		t.Helper()
		opts := env.options(nil)
		opts.Config.EmbeddingModel = model
		opts.Embedder = embedding.NewCachedComputer(&flakyComputer{model: model}, embedding.CacheOptions{MemoryOnly: true})
		if set != nil {
			set(&opts.Config.ChunkConfig)
		}
		if _, err := Build(ctx, BuildOptions{Options: opts, Name: name, DocsDir: docs}); err != nil {
			t.Fatal(err)
		}
		meta, err := gleann.GetIndexMeta(env.cfg.IndexDir, name)
		if err != nil {
			t.Fatal(err)
		}
		return meta
	}
	const e5 = "multilingual-e5-small"
	for _, c := range []struct {
		name, model  string
		set          func(*gleann.ChunkConfig)
		size, tokens int
	}{
		{"short", e5, nil, 512, 440},
		{"ragdefault", e5, func(c *gleann.ChunkConfig) { c.ChunkSize = 500 }, 500, 440},
		{"minilm", "all-minilm", nil, 512, 220},
		{"long", "bge-m3", nil, 512, 0},
		{"unknown", "my-model", nil, 512, 0},
		{"chosen", e5, func(c *gleann.ChunkConfig) { c.ChunkSize = 300 }, 300, 0},
		{"chosen512", e5, func(c *gleann.ChunkConfig) { c.SizeSet = true }, 512, 0},
	} {
		m := build(c.name, c.model, c.set)
		if m.ChunkSize != c.size || m.ChunkMaxTokens != c.tokens || m.ChunkOverlap == nil || *m.ChunkOverlap != 50 {
			t.Errorf("%s: recorded size %d, overlap %v, tokens %d; want %d, 50, %d", c.name, m.ChunkSize, m.ChunkOverlap, m.ChunkMaxTokens, c.size, c.tokens)
		}
		if n := largest(t, env.cfg, c.name, ""); (c.tokens > 0) != (n <= 440) || c.tokens > 0 && n > c.tokens {
			t.Errorf("%s: largest passage has %d tokens, limit %d", c.name, n, c.tokens)
		}
	}
}

// A sync cuts changed files as the index was built, whatever the default is
// now; an index from an earlier release keeps its word-sized chunks.
func TestSyncKeepsTheRecordedChunkSize(t *testing.T) {
	ctx := context.Background()
	const model = "multilingual-e5-small"
	for _, c := range []struct {
		name   string
		build  func(*gleann.ChunkConfig)
		strip  bool // meta.json without chunk fields
		sync   func(*gleann.ChunkConfig)
		lo, hi int // tokens of the largest passage of the synced file
	}{
		{name: "tokens", lo: 250, hi: 440},
		{name: "flag", build: func(c *gleann.ChunkConfig) { c.ChunkSize, c.SizeSet = 60, true }, lo: 60, hi: 240},
		{name: "old", strip: true, lo: 700, hi: 2000},
		{name: "chosennow", sync: func(c *gleann.ChunkConfig) { c.ChunkSize, c.SizeSet = 60, true }, lo: 60, hi: 240},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := newEnv(t)
			env.cfg.EmbeddingModel = model
			docs := t.TempDir()
			writeFile(t, filepath.Join(docs, "a.md"), longDoc("a"))
			opts := env.options(nil)
			opts.Embedder = embedding.NewCachedComputer(&flakyComputer{model: model}, embedding.CacheOptions{MemoryOnly: true})
			bo := opts
			if c.build != nil {
				c.build(&bo.Config.ChunkConfig)
			}
			if _, err := Build(ctx, BuildOptions{Options: bo, Name: "x", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			if c.strip {
				if err := gleann.UpdateIndexMeta(env.cfg.IndexDir, "x", func(m *gleann.IndexMeta) {
					m.ChunkSize, m.ChunkOverlap, m.ChunkMaxTokens = 0, nil, 0
				}); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := gleann.GetIndexMeta(env.cfg.IndexDir, "x")
			writeFile(t, filepath.Join(docs, "c.md"), longDoc("c"))
			so := opts
			if c.sync != nil {
				c.sync(&so.Config.ChunkConfig)
			}
			if _, err := Sync(ctx, SyncOptions{Options: so, Name: "x"}); err != nil {
				t.Fatal(err)
			}
			if n := largest(t, env.cfg, "x", "c.md"); n < c.lo || n > c.hi {
				t.Errorf("largest synced passage has %d tokens, want %d to %d", n, c.lo, c.hi)
			}
			after, _ := gleann.GetIndexMeta(env.cfg.IndexDir, "x")
			if after.ChunkSize != before.ChunkSize || after.ChunkMaxTokens != before.ChunkMaxTokens {
				t.Errorf("sync changed the recorded size: %d/%d -> %d/%d", before.ChunkSize, before.ChunkMaxTokens, after.ChunkSize, after.ChunkMaxTokens)
			}
			if c.name == "tokens" || c.name == "flag" {
				if _, err := Build(ctx, BuildOptions{Options: bo, Name: "fresh", DocsDir: docs}); err != nil {
					t.Fatal(err)
				}
				if a, b := passageSet(t, env.cfg, "x"), passageSet(t, env.cfg, "fresh"); strings.Join(a, "\n") != strings.Join(b, "\n") {
					t.Error("sync and a fresh build differ")
				}
			}
		})
	}
}
