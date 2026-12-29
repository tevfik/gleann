package integration

import (
	"context"
	"testing"

	_ "github.com/tevfik/gleann/pkg/backends"
	"github.com/tevfik/gleann/pkg/gleann"
)

// TestE2E_ProvenanceInSearchResults verifies that search results
// carry provenance metadata all the way through.
func TestE2E_ProvenanceInSearchResults(t *testing.T) {
	dir := t.TempDir()
	indexName := "e2e-provenance"

	// Create items with provenance metadata.
	items := []gleann.Item{
		{
			Text: "func main() { fmt.Println(\"hello\") }",
			Metadata: map[string]any{
				"source":     "main.go",
				"start_byte": 0,
				"end_byte":   38,
				"start_line": 1,
				"end_line":   1,
			},
		},
		{
			Text: "func helper() { return 42 }",
			Metadata: map[string]any{
				"source":     "helper.go",
				"start_byte": 0,
				"end_byte":   27,
				"start_line": 1,
				"end_line":   1,
			},
		},
	}

	config := gleann.DefaultConfig()
	config.IndexDir = dir
	config.Backend = "hnsw"
	config.HNSWConfig.UseMmap = false

	embedder := &mockEmbeddingComputer{dim: 32}
	builder, err := gleann.NewBuilder(config, embedder)
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	if err := builder.Build(context.Background(), indexName, items); err != nil {
		t.Fatalf("build: %v", err)
	}

	// Search and verify provenance survives in results.
	searcher := gleann.NewSearcher(config, embedder)
	defer searcher.Close()
	defer searcher.Close()

	if err := searcher.Load(context.Background(), indexName); err != nil {
		t.Fatalf("load: %v", err)
	}

	results, err := searcher.Search(context.Background(), "main function", gleann.WithTopK(2))
	if err != nil {
		t.Fatalf("search: %v", err)
	}

	if len(results) == 0 {
		t.Fatal("expected search results")
	}

	for i, r := range results {
		if r.Metadata == nil {
			t.Errorf("result %d: nil metadata", i)
			continue
		}
		if _, ok := r.Metadata["source"]; !ok {
			t.Errorf("result %d: missing source in metadata", i)
		}
		if _, ok := r.Metadata["start_byte"]; !ok {
			t.Errorf("result %d: missing start_byte in metadata", i)
		}
		if _, ok := r.Metadata["start_line"]; !ok {
			t.Errorf("result %d: missing start_line in metadata", i)
		}
		t.Logf("result %d: source=%v start_line=%v score=%.4f", i,
			r.Metadata["source"], r.Metadata["start_line"], r.Score)
	}
}
