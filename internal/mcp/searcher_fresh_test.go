package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexing"
	_ "github.com/tevfik/gleann/pkg/backends"
	"github.com/tevfik/gleann/pkg/gleann"
)

func freshFixture(t *testing.T) (*Server, gleann.Config, *testBudgetEmbedder) {
	t.Helper()
	dir := t.TempDir()
	emb := &testBudgetEmbedder{dim: 8}
	glCfg := gleann.DefaultConfig()
	glCfg.IndexDir = dir
	glCfg.Backend = "hnsw"

	items := []gleann.Item{
		{Text: "apple pie recipe", Metadata: map[string]any{"source": "a.md", "chunk_index": 0}},
		{Text: "banana bread", Metadata: map[string]any{"source": "b.md", "chunk_index": 0}},
		{Text: "cherry tart dessert", Metadata: map[string]any{"source": "c.md", "chunk_index": 0}},
	}
	b1, err := gleann.NewBuilder(glCfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	if err := b1.Build(context.Background(), "idx", items); err != nil {
		t.Fatalf("Build: %v", err)
	}
	srv := NewServer(Config{IndexDir: dir, EmbeddingProvider: "custom", EmbeddingModel: "test-model"})
	srv.embedder = emb
	t.Cleanup(srv.Close)
	return srv, glCfg, emb
}

func expectTop1(t *testing.T, s *gleann.LeannSearcher, texts ...string) {
	t.Helper()
	for _, want := range texts {
		rs, err := s.Search(context.Background(), want, gleann.WithTopK(1), gleann.WithHybridAlpha(1.0))
		if err != nil {
			t.Fatalf("Search(%q): %v", want, err)
		}
		if len(rs) != 1 || rs[0].Text != want {
			t.Errorf("Search(%q) = %+v; stale or mismatched passage", want, rs)
		}
	}
}

// A CLI sync in another process that only touches the delta (the common
// incremental sync) is absorbed by the cached searcher in place: the main
// vector file stays loaded and the new passage is searchable.
func TestGetSearcher_DeltaSyncRefreshesInPlace(t *testing.T) {
	srv, glCfg, emb := freshFixture(t)
	ctx := context.Background()

	first, release, err := srv.acquireSearcher("idx")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if again, err := srv.getSearcher("idx"); err != nil || again != first {
		t.Fatalf("an unchanged index must reuse the cached searcher (err=%v)", err)
	}

	b2, err := gleann.NewBuilder(glCfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	if err := b2.UpdateIndex(ctx, "idx", []gleann.Item{
		{Text: "date syrup cake and more", Metadata: map[string]any{"source": "d.md", "chunk_index": 0}},
	}, []string{"a.md"}); err != nil {
		t.Fatalf("UpdateIndex: %v", err)
	}

	second, release, err := srv.acquireSearcher("idx")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if second != first {
		t.Fatal("a delta-only publication must not replace the cached searcher")
	}
	expectTop1(t, second, "cherry tart dessert", "banana bread", "date syrup cake and more")
}

// A publication that replaces the main vector file (a merge renumbers the
// slots) replaces the cached searcher; the old one stays open for the call
// that borrowed it and closes the moment that call releases it.
func TestGetSearcher_MergeReplacesAndClosesAfterLastBorrower(t *testing.T) {
	t.Setenv("GLEANN_DELTA_MIN", "0")
	t.Setenv("GLEANN_DELTA_SHARE", "0")
	srv, glCfg, emb := freshFixture(t)
	ctx := context.Background()

	first, releaseFirst, err := srv.acquireSearcher("idx")
	if err != nil {
		t.Fatal(err)
	}
	b2, err := gleann.NewBuilder(glCfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	if err := b2.UpdateIndex(ctx, "idx", []gleann.Item{
		{Text: "date syrup cake and more", Metadata: map[string]any{"source": "d.md", "chunk_index": 0}},
	}, []string{"a.md"}); err != nil {
		t.Fatalf("UpdateIndex: %v", err)
	}

	second, releaseSecond, err := srv.acquireSearcher("idx")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseSecond()
	if second == first {
		t.Fatal("the cached searcher was not replaced after the main vector file changed")
	}
	expectTop1(t, second, "cherry tart dessert", "banana bread", "date syrup cake and more")

	// The borrower of the retired searcher is still tracked, not closed.
	srv.searcherMu.Lock()
	ref := srv.searcherRefs[first]
	srv.searcherMu.Unlock()
	if ref == nil || ref.refs != 1 || !ref.retired {
		t.Fatalf("the retired searcher must be tracked as borrowed and retired, got %+v", ref)
	}
	// ...and the last release closes it at once (no grace timer).
	releaseFirst()
	srv.searcherMu.Lock()
	_, tracked := srv.searcherRefs[first]
	srv.searcherMu.Unlock()
	if tracked {
		t.Fatal("the retired searcher is still tracked after its last release")
	}
	if _, err := first.Search(ctx, "banana bread", gleann.WithTopK(1), gleann.WithHybridAlpha(1.0)); err == nil {
		t.Fatal("a retired searcher must be closed once its last borrower released it")
	}
}

// An external `gleann index sync` (for example from the OpenCode plugin's
// background execute.after hook) updates both lexical passages and the AST
// graph; a long-lived MCP server must observe both without restart or eviction.
func TestGetSearcher_ExternalSyncUpdatesGraphAndSearch(t *testing.T) {
	repoDir := t.TempDir()
	indexDir := t.TempDir()
	const idxName = "sync-fresh"
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/fresh\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(repoDir, "main.go")
	initialSrc := "package main\n\nfunc Alpha() {}\nfunc Beta() { Alpha() }\n"
	if err := os.WriteFile(mainPath, []byte(initialSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	glCfg := gleann.DefaultConfig()
	glCfg.IndexDir = indexDir
	common := indexing.Options{
		Config:    glCfg,
		Mode:      indexing.ModeCode,
		NoPlugins: true,
	}
	if _, err := indexing.Build(ctx, indexing.BuildOptions{
		Options:     common,
		Name:        idxName,
		DocsDir:     repoDir,
		InstantOnly: true,
		Graph:       true,
	}); err != nil {
		t.Fatalf("indexing.Build: %v", err)
	}

	srv := NewServer(Config{IndexDir: indexDir})
	defer srv.Close()
	t.Setenv("GLEANN_INDEX", idxName)

	call := func(h func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) string {
		t.Helper()
		res, err := h(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: args}})
		if err != nil {
			t.Fatalf("tool error: %v", err)
		}
		if res.IsError {
			t.Fatalf("tool returned error: %v", res.Content)
		}
		return extractText(res)
	}

	// Verify initial state (and auto-resolution without passing index).
	if out := call(srv.handleSearch, map[string]any{"query": "Alpha"}); !strings.Contains(out, "Alpha") {
		t.Fatalf("initial search missing Alpha: %s", out)
	}
	if out := call(srv.handleDef, map[string]any{"symbol": "Alpha"}); !strings.Contains(out, "main.go") {
		t.Fatalf("initial def missing Alpha: %s", out)
	}
	alphaFQN := "example.com/fresh.Alpha"
	if out := call(srv.handleGraphNeighbors, map[string]any{"node_fqn": alphaFQN}); !strings.Contains(out, "Beta") || strings.Contains(out, "Gamma") {
		t.Fatalf("unexpected initial graph neighbors: %s", out)
	}

	// Edit source and run external indexing.Sync on the same index.
	updatedSrc := initialSrc + "func Gamma() { Alpha() }\n"
	if err := os.WriteFile(mainPath, []byte(updatedSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := indexing.Sync(ctx, indexing.SyncOptions{
		Options:     common,
		Name:        idxName,
		DocsDir:     repoDir,
		Graph:       true,
		InstantOnly: true,
	}); err != nil {
		t.Fatalf("indexing.Sync: %v", err)
	}

	// Same long-lived MCP server (no restart, no evictIndex) must see Gamma everywhere.
	if out := call(srv.handleSearch, map[string]any{"query": "Gamma"}); !strings.Contains(out, "Gamma") {
		t.Fatalf("search after external sync missing Gamma: %s", out)
	}
	if out := call(srv.handleDef, map[string]any{"symbol": "Gamma"}); !strings.Contains(out, "Gamma") {
		t.Fatalf("def after external sync missing Gamma: %s", out)
	}
	if out := call(srv.handleGraphNeighbors, map[string]any{"node_fqn": alphaFQN}); !strings.Contains(out, "Gamma") {
		t.Fatalf("graph_neighbors after external sync missing Gamma caller: %s", out)
	}
	if out := call(srv.handleImpact, map[string]any{"symbol": alphaFQN}); !strings.Contains(out, "Gamma") {
		t.Fatalf("impact after external sync missing Gamma caller: %s", out)
	}
}

func TestCoreToolSchemas_IndexOptional(t *testing.T) {
	srv := NewServer(Config{IndexDir: t.TempDir()})
	defer srv.Close()

	checks := []struct {
		name string
		tool mcp.Tool
		want []string
	}{
		{"gleann_search", srv.buildSearchTool(), []string{"query"}},
		{"gleann_graph_neighbors", srv.buildGraphNeighborsTool(), []string{"node_fqn"}},
		{"gleann_impact", srv.buildImpactTool(), []string{"symbol"}},
	}
	for _, tc := range checks {
		got := tc.tool.InputSchema.Required
		if len(got) != len(tc.want) || got[0] != tc.want[0] {
			t.Errorf("%s Required = %v, want %v", tc.name, got, tc.want)
		}
	}

	// With no resolvable index, omitted index still fails cleanly.
	t.Setenv("GLEANN_INDEX", "")
	res, err := srv.handleGraphNeighbors(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Arguments: map[string]any{"node_fqn": "pkg.Foo"}},
	})
	if err != nil || !res.IsError || !strings.Contains(extractText(res), "index and node_fqn are required") {
		t.Errorf("handleGraphNeighbors without index = err:%v isError:%v content:%v", err, res.IsError, res.Content)
	}
	res, err = srv.handleImpact(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Arguments: map[string]any{"symbol": "pkg.Foo"}},
	})
	if err != nil || !res.IsError || !strings.Contains(extractText(res), "index and symbol are required") {
		t.Errorf("handleImpact without index = err:%v isError:%v content:%v", err, res.IsError, res.Content)
	}
}
