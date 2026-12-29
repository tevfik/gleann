package indexing

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/pkg/gleann"
)

type fakeFileInfo struct {
	name string
	size int64
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() fs.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func TestWorkerCount_RespectsGOMAXPROCS(t *testing.T) {
	prev := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(prev)
	if got := workerCount(); got != 2 {
		t.Errorf("workerCount() with GOMAXPROCS=2 = %d, want 2", got)
	}
}

func TestPartitionFileBatches(t *testing.T) {
	files := make([]FileEntry, 5)
	for i := range files {
		files[i] = FileEntry{
			Path: fmt.Sprintf("f%d.pdf", i),
			Info: fakeFileInfo{name: fmt.Sprintf("f%d.pdf", i), size: 10 << 20}, // 10 MiB each
		}
	}

	// Cap by file count (2 files per batch -> 3 batches: 2, 2, 1).
	byFiles := partitionFileBatches(files, 2, 0)
	if len(byFiles) != 3 || len(byFiles[0]) != 2 || len(byFiles[1]) != 2 || len(byFiles[2]) != 1 {
		t.Fatalf("unexpected file-count batches: %v", len(byFiles))
	}

	// Cap by byte budget (25 MiB -> 20 MiB, 20 MiB, 10 MiB -> 3 batches).
	byBytes := partitionFileBatches(files, 0, 25<<20)
	if len(byBytes) != 3 || len(byBytes[0]) != 2 || len(byBytes[1]) != 2 || len(byBytes[2]) != 1 {
		t.Fatalf("unexpected byte-cap batches: %v", len(byBytes))
	}
}

type stubBatchEmbedder struct{}

func (stubBatchEmbedder) Compute(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0, 0, 0}
	}
	return out, nil
}
func (stubBatchEmbedder) ComputeSingle(_ context.Context, _ string) ([]float32, error) {
	return []float32{1, 0, 0, 0}, nil
}
func (stubBatchEmbedder) Dimensions() int   { return 4 }
func (stubBatchEmbedder) ModelName() string { return "stub-batch" }

func TestBuild_StreamingBatchedMatchesAllFiles(t *testing.T) {
	t.Setenv("GLEANN_BUILD_BATCH_FILES", "2")
	t.Setenv("GLEANN_BUILD_BATCH_MB", "64")

	docsDir := t.TempDir()
	idxDir := t.TempDir()
	for i := 0; i < 5; i++ {
		p := filepath.Join(docsDir, fmt.Sprintf("doc_%d.md", i))
		content := fmt.Sprintf("# Document %d\n\nUnique keyword token_%d for batch streaming verification.\n", i, i)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = idxDir
	cfg.EmbeddingModel = "stub-batch"

	res, err := Build(context.Background(), BuildOptions{
		Options: Options{
			Config:    cfg,
			Embedder:  stubBatchEmbedder{},
			NoPlugins: true,
		},
		Name:    "batched-test",
		DocsDir: docsDir,
	})
	if err != nil {
		t.Fatalf("batched Build: %v", err)
	}
	if res.Chunks < 5 {
		t.Fatalf("expected >= 5 chunks across 5 files, got %d", res.Chunks)
	}

	// Verify every file's unique keyword is searchable in the built index.
	s := gleann.NewSearcher(cfg, stubBatchEmbedder{})
	if err := s.Load(context.Background(), "batched-test"); err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer s.Close()

	for i := 0; i < 5; i++ {
		hits, err := s.Search(context.Background(), fmt.Sprintf("token_%d", i), gleann.WithTopK(5))
		if err != nil {
			t.Fatalf("Search token_%d: %v", i, err)
		}
		if len(hits) == 0 {
			t.Errorf("missing search hit for token_%d", i)
		}
	}
}

// The progress of a streamed build covers the whole build, not each batch.
func TestBatchedBuildProgress(t *testing.T) {
	for _, batch := range []string{"2", "0"} {
		t.Run("batch "+batch, func(t *testing.T) {
			t.Setenv("GLEANN_BUILD_BATCH_FILES", batch)
			docs := t.TempDir()
			for i := range 5 {
				writeFile(t, filepath.Join(docs, fmt.Sprintf("f%d.txt", i)), fmt.Sprintf("text number %d", i))
			}
			env := newEnv(t)
			opts := env.options(nil)
			var seen, read []Progress
			opts.Progress = func(p Progress) {
				if p.Phase == "vector_index" {
					seen = append(seen, p)
				} else {
					read = append(read, p)
				}
			}
			if _, err := Build(context.Background(), BuildOptions{Options: opts, Name: "p", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			for i, p := range read { // every file counts as soon as it is read
				if p.Phase != "read_documents" || p.ItemsDone != i || p.TotalItems != 5 || p.ItemsDone < 5 && p.Pct >= 100 {
					t.Errorf("reading, step %d: %+v", i, p)
				}
			}
			if len(read) != 6 {
				t.Errorf("%d steps while reading 5 files, want 6", len(read))
			}
			if len(seen) < 2 {
				t.Fatalf("progress = %+v", seen)
			}
			for i, p := range seen {
				if p.TotalItems != 5 || i > 0 && p.Pct < seen[i-1].Pct || p.ItemsDone < 5 && p.Pct >= 100 {
					t.Errorf("step %d: %+v", i, p)
				}
			}
			if last := seen[len(seen)-1]; last.ItemsDone != 5 || last.Pct != 100 {
				t.Errorf("last = %+v", last)
			}
		})
	}
}

// Pictures come after the documents, which can be searched batch by batch.
func TestBatchedBuildReadsPicturesLast(t *testing.T) {
	env, _ := newMediaEnv(t)
	docs := t.TempDir()
	for _, name := range []string{"a.png", "b.JPG", "c.txt", "d.txt", "e.txt"} {
		writeFile(t, filepath.Join(docs, name), "content of "+name)
	}
	var got [][]string
	ro := ReadOptions{NoPlugins: true, Multimodal: multimodal.NewProcessor(env.cfg.OllamaHost, "fake-vision")}
	err := readDocumentsBatched(context.Background(), docs, ro, newPrinter(nil, nil), true, 2, 0,
		func(items []gleann.Item, _ []*PluginDoc, _ batchPosition) error {
			var names []string
			for _, it := range items {
				names = append(names, fmt.Sprint(it.Metadata["source"]))
			}
			got = append(got, names)
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if want := "[[c.txt d.txt] [e.txt a.png] [b.JPG]]"; fmt.Sprint(got) != want {
		t.Errorf("batches %v, want %s", got, want)
	}
}
