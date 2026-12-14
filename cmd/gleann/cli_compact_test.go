package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestCLIIndexCompact(t *testing.T) {
	e := newCLIEnv(t)
	ctx := context.Background()

	// Build a small vector index directly in e.IndexDir, then delete one source
	// to create dead slots without needing any external embedding server at CLI time.
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = e.IndexDir
	cfg.Backend = "hnsw"
	cfg.HNSWConfig.PruneEmbeddings = false

	emb := &cliDetEmbedder{dim: 8}
	b, err := gleann.NewBuilder(cfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	items := []gleann.Item{
		{Text: "alpha one", Metadata: map[string]any{"source": "a.md"}},
		{Text: "alpha two", Metadata: map[string]any{"source": "a.md"}},
		{Text: "beta one", Metadata: map[string]any{"source": "b.md"}},
		{Text: "beta two", Metadata: map[string]any{"source": "b.md"}},
	}
	if err := b.Build(ctx, "demo", items); err != nil {
		t.Fatal(err)
	}
	if _, err := b.UpdateIndexWithStats(ctx, "demo", nil, []string{"a.md"}); err != nil {
		t.Fatal(err)
	}

	// --check reports fragmentation and exits with status 1.
	r := e.run("index", "compact", "demo", "--check")
	wantExit(t, r, 1)
	mustContain(t, "compact --check", r.Out, "needs compaction", "2 dead slots")

	// Compacting reclaims the 2 dead slots offline (0 embedded) and outputs JSON.
	r = e.run("index", "compact", "demo", "--json")
	wantExit(t, r, 0)
	var rows []struct {
		Name      string `json:"name"`
		Compacted bool   `json:"compacted"`
		Reused    int    `json:"reused"`
		Embedded  int    `json:"embedded"`
		Reclaimed int    `json:"reclaimed_slots"`
	}
	if err := json.Unmarshal([]byte(r.Out), &rows); err != nil {
		t.Fatalf("unmarshal compact --json: %v\nout=%s", err, r.Out)
	}
	if len(rows) != 1 || !rows[0].Compacted || rows[0].Reused != 2 || rows[0].Embedded != 0 || rows[0].Reclaimed != 2 {
		t.Fatalf("unexpected compact JSON output: %+v", rows)
	}

	// --check after compaction exits 0.
	r = e.run("index", "compact", "demo", "--check")
	wantExit(t, r, 0)
	mustContain(t, "compact --check after", r.Out, "already compact")
}

func TestCLIGraphExplainShowsDocumentedIn(t *testing.T) {
	e := newCLIEnv(t)
	if err := os.WriteFile(filepath.Join(e.Docs, "go.mod"), []byte("module example.com/cli\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Docs, "auth.go"), []byte("package cli\n\nfunc VerifyAuthToken(tok string) bool { return tok != \"\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Docs, "README.md"), []byte("# Security Overview\n\nRequests call `VerifyAuthToken` before accessing handlers.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = e.IndexDir
	b, err := gleann.NewBuilder(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.BuildLexicalOnly("gdoc", []gleann.Item{
		{Text: "VerifyAuthToken", Metadata: map[string]any{"source": "auth.go"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := indexing.BuildGraphIndexErr(indexing.GraphOptions{
		Name:     "gdoc",
		DocsDir:  e.Docs,
		IndexDir: e.IndexDir,
	}); err != nil {
		t.Fatal(err)
	}

	r := e.run("graph", "explain", "example.com/cli.VerifyAuthToken", "--index", "gdoc")
	wantExit(t, r, 0)
	mustContain(t, "graph explain docs", r.Out, "Documented in (1):", "README.md")
}

type cliDetEmbedder struct{ dim int }

func (e *cliDetEmbedder) Compute(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, txt := range texts {
		v := make([]float32, e.dim)
		for j := 0; j < e.dim; j++ {
			v[j] = float32(len(txt)+j+1) * 0.1
		}
		out[i] = v
	}
	return out, nil
}

func (e *cliDetEmbedder) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	vs, _ := e.Compute(ctx, []string{text})
	return vs[0], nil
}

func (e *cliDetEmbedder) Dimensions() int   { return e.dim }
func (e *cliDetEmbedder) ModelName() string { return "cli-det" }
