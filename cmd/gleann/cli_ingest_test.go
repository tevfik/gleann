package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestCLIIngest_HelpAndLifecycle(t *testing.T) {
	e := newCLIEnv(t)

	help := e.run("index", "ingest", "--help")
	wantExit(t, help, 0)
	if !strings.Contains(help.Out, "--jsonl") {
		t.Fatalf("ingest help missing --jsonl:\n%s", help.Out)
	}

	jsonlPath := filepath.Join(t.TempDir(), "records.jsonl")
	initial := strings.Join([]string{
		`{"source":"adr:1","text":"chosen hnsw backend for fast incremental upserts","metadata":{"type":"adr"}}`,
		`{"source":"adr:2","text":"temporary workaround to remove later","metadata":{"type":"adr"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(jsonlPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	r := e.run("index", "ingest", "decisions", "--jsonl", jsonlPath, "--instant", "--desc", "Architecture decisions", "--tags", "adr,notes", "--json")
	wantExit(t, r, 0)
	var out indexing.JSONLIngestResult
	if err := json.Unmarshal([]byte(r.Out), &out); err != nil {
		t.Fatalf("invalid json output %q: %v", r.Out, err)
	}
	if !out.Created || out.Backend != gleann.DefaultConfig().Backend || out.Upserted != 2 {
		t.Fatalf("unexpected ingest result: %+v", out)
	}

	// Upsert adr:1 and delete adr:2.
	deltaPath := filepath.Join(t.TempDir(), "delta.jsonl")
	delta := strings.Join([]string{
		`{"source":"adr:1","text":"confirmed hnsw default with mmap storage","metadata":{"type":"adr"}}`,
		`{"source":"adr:2","delete":true}`,
	}, "\n") + "\n"
	if err := os.WriteFile(deltaPath, []byte(delta), 0o644); err != nil {
		t.Fatal(err)
	}
	r2 := e.run("index", "ingest", "decisions", "--jsonl", deltaPath, "--instant", "--json")
	wantExit(t, r2, 0)

	// Search returns updated text (lexical-only index searches BM25 by default).
	sr := e.run("search", "decisions", "mmap storage", "--json")
	wantExit(t, sr, 0)
	if !strings.Contains(sr.Out, "adr:1") {
		t.Fatalf("expected adr:1 in search output:\n%s", sr.Out)
	}

	// sync points users to `gleann index ingest` for JSONL indexes.
	sy := e.run("index", "sync", "decisions")
	wantExit(t, sy, 1)
	if !strings.Contains(sy.Err, "gleann index ingest decisions --jsonl") {
		t.Fatalf("expected JSONL ingest hint on sync, got stderr=%q", sy.Err)
	}
}
