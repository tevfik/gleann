package indexing

import (
	"context"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestParseJSONL(t *testing.T) {
	input := strings.Join([]string{
		`{"source":"git:1","text":"initial commit","metadata":{"repo":"gleann"}}`,
		``,
		`{"id":"note-2","text":"second record using id alias"}`,
		`{"text":"content hashed record"}`,
		`{"source":"git:1","text":"updated commit text"}`,
		`{"source":"obsolete","text":"to be dropped"}`,
		`{"source":"obsolete","delete":true}`,
	}, "\n")

	res, err := ParseJSONL(strings.NewReader(input), JSONLParseOptions{ChunkSize: 64, ChunkOverlap: 8})
	if err != nil {
		t.Fatalf("ParseJSONL: %v", err)
	}
	if res.Skipped != 0 {
		t.Fatalf("skipped = %d, want 0", res.Skipped)
	}
	if len(res.DeleteSources) != 1 || res.DeleteSources[0] != "obsolete" {
		t.Fatalf("DeleteSources = %v, want [obsolete]", res.DeleteSources)
	}
	if len(res.UpsertSources) != 3 {
		t.Fatalf("UpsertSources = %v, want 3 entries", res.UpsertSources)
	}
	if res.Items[0].Text != "updated commit text" {
		t.Fatalf("expected last-write-wins for git:1, got %q", res.Items[0].Text)
	}
	if !strings.HasPrefix(res.UpsertSources[2], "jsonl:") {
		t.Fatalf("expected auto content-hash source, got %q", res.UpsertSources[2])
	}
}

func TestParseJSONL_InvalidAndLongChunking(t *testing.T) {
	bad := "{\"source\":\"a\",\"text\":\"ok\"}\nnot-json\n{\"source\":\"b\"}\n"
	if _, err := ParseJSONL(strings.NewReader(bad), JSONLParseOptions{}); err == nil {
		t.Fatal("expected error on invalid line")
	}
	res, err := ParseJSONL(strings.NewReader(bad), JSONLParseOptions{SkipInvalid: true})
	if err != nil {
		t.Fatalf("SkipInvalid failed: %v", err)
	}
	if res.Skipped != 2 || len(res.Items) != 1 {
		t.Fatalf("got skipped=%d items=%d, want 2 and 1", res.Skipped, len(res.Items))
	}

	// Record longer than ChunkSize words splits into multiple chunks with chunk_no.
	words := strings.Repeat("alpha beta gamma delta. ", 15) // 60 words
	longLine := `{"source":"long:1","text":"` + strings.TrimSpace(words) + `"}`
	splitRes, err := ParseJSONL(strings.NewReader(longLine), JSONLParseOptions{ChunkSize: 20, ChunkOverlap: 4})
	if err != nil {
		t.Fatalf("long ParseJSONL: %v", err)
	}
	if len(splitRes.Items) < 2 {
		t.Fatalf("expected long record to split, got %d chunk(s)", len(splitRes.Items))
	}
	if _, ok := splitRes.Items[0].Metadata["chunk_no"]; !ok {
		t.Fatalf("expected chunk_no metadata on split record: %+v", splitRes.Items[0].Metadata)
	}
}

func TestIngestJSONL_CreateUpsertDeleteAndFilter(t *testing.T) {
	indexDir := t.TempDir()
	ctx := context.Background()

	initial := strings.Join([]string{
		`{"source":"git:c1","text":"switched mutex to rwmutex for concurrency","metadata":{"repo":"gleann","kind":"commit"}}`,
		`{"source":"git:c2","text":"deprecated legacy parser removed","metadata":{"repo":"gleann","kind":"commit"}}`,
	}, "\n")

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = indexDir
	cfg.Backend = ""

	res, err := IngestJSONL(ctx, JSONLIngestOptions{
		Options:        Options{Config: cfg},
		Name:           "decisions",
		Reader:         strings.NewReader(initial),
		Description:    "Git commit rationale",
		DescriptionSet: true,
		Tags:           []string{"git", "adr"},
		InstantOnly:    true,
	})
	if err != nil {
		t.Fatalf("initial IngestJSONL: %v", err)
	}
	if !res.Created || res.Backend != gleann.DefaultConfig().Backend || res.Upserted != 2 || res.Deleted != 0 {
		t.Fatalf("unexpected initial result: %+v", res)
	}

	meta, err := gleann.GetIndexMeta(indexDir, "decisions")
	if err != nil {
		t.Fatalf("GetIndexMeta: %v", err)
	}
	if meta.Mode != ModeJSONL {
		t.Fatalf("meta.Mode = %q, want %q", meta.Mode, ModeJSONL)
	}
	if meta.Description != "Git commit rationale" {
		t.Fatalf("meta.Description = %q", meta.Description)
	}
	if meta.SourceDir != "" {
		t.Fatalf("meta.SourceDir = %q, want empty", meta.SourceDir)
	}

	// Upsert git:c1 and delete git:c2.
	delta := strings.Join([]string{
		`{"source":"git:c1","text":"switched rwmutex to sharded lock map","metadata":{"repo":"gleann","kind":"commit"}}`,
		`{"source":"git:c2","delete":true}`,
	}, "\n")
	res2, err := IngestJSONL(ctx, JSONLIngestOptions{
		Options:     Options{Config: cfg},
		Name:        "decisions",
		Reader:      strings.NewReader(delta),
		InstantOnly: true,
	})
	if err != nil {
		t.Fatalf("delta IngestJSONL: %v", err)
	}
	if res2.Created || res2.Upserted != 1 || res2.Deleted != 1 {
		t.Fatalf("unexpected delta result: %+v", res2)
	}

	// Search confirms updated content is found and deleted/old content is gone.
	searchCfg := cfg
	searchCfg.Backend = "hnsw"
	searcher := gleann.NewSearcher(searchCfg, nil)
	if err := searcher.Load(ctx, "decisions"); err != nil {
		t.Fatalf("searcher.Load: %v", err)
	}
	defer searcher.Close()

	hits, err := searcher.Search(ctx, "sharded lock map", gleann.WithTopK(5))
	if err != nil || len(hits) != 1 || hits[0].Metadata["source"] != "git:c1" {
		t.Fatalf("expected updated git:c1 hit, got hits=%+v err=%v", hits, err)
	}
	oldHits, err := searcher.Search(ctx, "deprecated legacy parser", gleann.WithTopK(5))
	if err != nil || len(oldHits) != 0 {
		t.Fatalf("expected deleted git:c2 to vanish, got hits=%+v err=%v", oldHits, err)
	}
	filtHits, err := searcher.Search(ctx, "sharded", gleann.WithTopK(5), gleann.WithMetadataFilters([]gleann.MetadataFilter{{
		Field: "kind", Operator: "eq", Value: "commit",
	}}))
	if err != nil || len(filtHits) != 1 {
		t.Fatalf("expected metadata filter match, got hits=%+v err=%v", filtHits, err)
	}
}
