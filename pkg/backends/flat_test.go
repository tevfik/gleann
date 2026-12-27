package backends_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tevfik/gleann/modules/flat"
	"github.com/tevfik/gleann/pkg/gleann"
)

// textEmbedder gives every text its own random vector and counts its work.
type textEmbedder struct{ texts int }

func (e *textEmbedder) Compute(_ context.Context, texts []string) ([][]float32, error) {
	e.texts += len(texts)
	out := make([][]float32, len(texts))
	for i, s := range texts {
		h := fnv.New64a()
		h.Write([]byte(s))
		out[i] = randomVectors(rand.New(rand.NewSource(int64(h.Sum64()>>1))), 1, 32)[0]
	}
	return out, nil
}

func (e *textEmbedder) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	v, err := e.Compute(ctx, []string{text})
	return v[0], err
}
func (e *textEmbedder) Dimensions() int   { return 32 }
func (e *textEmbedder) ModelName() string { return "text" }

func passages(from, to int) []gleann.Item {
	var items []gleann.Item
	for i := from; i < to; i++ {
		items = append(items, gleann.Item{Text: fmt.Sprintf("passage %d", i), Metadata: map[string]any{"source": fmt.Sprintf("f%d.txt", i/10)}})
	}
	return items
}

// An index is built, gains and loses files through the delta and through a
// merge, and must find every passage that is there and none that is gone.
func TestFlatAndAutoLifecycle(t *testing.T) {
	ctx := context.Background()
	// Every setting with both backends, not every combination: each case writes
	// several indexes to disk.
	for _, c := range []struct {
		backend string
		prune   bool // recomputing needs the mapped searcher, for hnsw too
		dtype   string
		mmap    bool
	}{
		{"flat", false, "", true},
		{"flat", false, "f16", false},
		{"flat", true, "", true},
		{"auto", false, "f16", true},
		{"auto", false, "", false},
		{"auto", true, "f16", true},
	} {
		backend, prune, dtype, mmap := c.backend, c.prune, c.dtype, c.mmap
		t.Run(fmt.Sprintf("%s prune=%v dtype=%s mmap=%v", backend, prune, dtype, mmap), func(t *testing.T) {
			config, embedder := gleann.DefaultConfig(), &textEmbedder{}
			config.IndexDir, config.Backend, config.UseMmap = t.TempDir(), backend, &mmap
			config.HNSWConfig.VectorDType, config.HNSWConfig.PruneEmbeddings = dtype, prune
			b, err := gleann.NewBuilder(config, embedder)
			if err != nil {
				t.Fatal(err)
			}
			find := func(want bool, numbers ...int) {
				t.Helper()
				s := gleann.NewSearcher(config, embedder)
				if err := s.Load(ctx, "x"); err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				for _, i := range numbers {
					text, before := fmt.Sprintf("passage %d", i), embedder.texts
					got, err := s.Search(ctx, text, gleann.WithTopK(3), gleann.WithHybridAlpha(1))
					if err != nil || len(got) != 3 {
						t.Fatalf("%d results, error %v", len(got), err)
					}
					if (got[0].Text == text) != want {
						t.Errorf("search for %q found %q", text, got[0].Text)
					}
					if n := embedder.texts - before; prune && n > 200 || !prune && n != 1 {
						t.Errorf("a search computed %d vectors", n)
					}
				}
			}

			if err := b.Build(ctx, "x", passages(0, 600)); err != nil {
				t.Fatal(err)
			}
			meta, err := gleann.GetIndexMeta(config.IndexDir, "x")
			if err != nil || meta.Backend != backend {
				t.Fatalf("backend %q, error %v", meta.Backend, err)
			}
			file, err := os.ReadFile(filepath.Join(config.IndexDir, "x", "x.index"))
			if err != nil || binary.LittleEndian.Uint32(file) != flat.Magic {
				t.Fatalf("not a flat index file: %v", err)
			}
			mode := gleann.StorageStore
			if prune {
				mode = gleann.StorageRecompute
			}
			if vs := gleann.InspectVectorStorage(config.IndexDir, *meta); string(vs.Mode) != string(mode) {
				t.Errorf("storage mode %q, want %q", vs.Mode, mode)
			}
			find(true, 0, 333, 599)

			stats, err := b.UpdateIndexWithStats(ctx, "x", passages(600, 630), []string{"f0.txt"})
			if err != nil || stats.Mode != gleann.UpdateInPlace {
				t.Fatalf("mode %v, error %v", stats, err)
			}
			find(true, 11, 599, 629)
			find(false, 0, 9)

			t.Setenv("GLEANN_DELTA_MIN", "20")
			if b, err = gleann.NewBuilder(config, embedder); err != nil {
				t.Fatal(err)
			}
			before := embedder.texts
			stats, err = b.UpdateIndexWithStats(ctx, "x", passages(630, 700), []string{"f1.txt"})
			if err != nil || stats.Mode == gleann.UpdateInPlace {
				t.Fatalf("mode %v, error %v", stats, err)
			}
			if n := embedder.texts - before; !prune && n != 70 {
				t.Errorf("a merge computed %d vectors, want the 70 new ones", n)
			}
			find(true, 20, 610, 699)
			find(false, 5, 15)
		})
	}
}

// "auto" goes by the number of vectors, and opens what either backend wrote.
func TestAutoOpensBoth(t *testing.T) {
	ctx, config := context.Background(), gleann.DefaultConfig()
	vecs := randomVectors(rand.New(rand.NewSource(1)), 500, 32)
	factory := func(name string) gleann.BackendFactory {
		f, err := gleann.GetBackend(name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	extra := randomVectors(rand.New(rand.NewSource(2)), 10, 32)
	for _, writer := range []string{"flat", "hnsw", "auto"} {
		file, err := factory(writer).NewBuilder(config).Build(ctx, vecs)
		if err != nil {
			t.Fatal(err)
		}
		if file, err = factory("auto").NewBuilder(config).AddVectors(ctx, file, extra, 500); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "x.index")
		if err := os.WriteFile(path, file, 0o600); err != nil {
			t.Fatal(err)
		}
		mapped := factory("auto").NewSearcher(config).(gleann.MmapBackendSearcher)
		if err := mapped.LoadFromFile(ctx, path); err != nil {
			t.Fatal(err)
		}
		off := false
		config.UseMmap = &off
		loaded := factory("auto").NewSearcher(config)
		config.UseMmap = nil
		if _, ok := loaded.(gleann.MmapBackendSearcher); ok {
			t.Error("a searcher without mmap offers to map a file")
		}
		if err := loaded.Load(ctx, file, gleann.IndexMeta{}); err != nil {
			t.Fatal(err)
		}
		for _, s := range []gleann.BackendSearcher{mapped, loaded} {
			if ids, _, err := s.Search(ctx, extra[3], 1); err != nil || !slices.Equal(ids, []int64{503}) {
				t.Errorf("%s: found %v, error %v", writer, ids, err)
			}
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	mapped := factory("auto").NewSearcher(config).(gleann.MmapBackendSearcher)
	if err := mapped.LoadFromFile(ctx, filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a missing file must give an error")
	}
	if err := mapped.Close(); err != nil {
		t.Error(err)
	}
}
