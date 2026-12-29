package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/pkg/gleann"
)

func writeCatalogTestMeta(t *testing.T, indexDir, name, desc string, tags []string, exposed bool) {
	t.Helper()
	dir := filepath.Join(indexDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := gleann.IndexMeta{
		Name:        name,
		Backend:     "hnsw",
		Description: desc,
		Tags:        tags,
		MCPExposed:  &exposed,
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".meta.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInitializeInstructions_IncludesIndexDescriptions(t *testing.T) {
	indexDir := t.TempDir()
	t.Setenv("GLEANN_TAGS", "")
	writeCatalogTestMeta(t, indexDir, "decisions", "Past architecture decisions\n  and trade-offs", []string{"notes", "adr"}, true)
	writeCatalogTestMeta(t, indexDir, "secret-idx", "Private internal notes", []string{"private"}, false)
	writeCatalogTestMeta(t, indexDir, "nodesc", "", []string{"code"}, true)

	srv := NewServer(Config{IndexDir: indexDir, ToolsProfile: "core", Version: "test"})
	res := contractInitialize(t, srv)

	if !strings.Contains(res.Instructions, "Available indexes") {
		t.Fatalf("expected Available indexes section:\n%s", res.Instructions)
	}
	if !strings.Contains(res.Instructions, "- decisions (@notes, @adr): Past architecture decisions and trade-offs") {
		t.Errorf("missing normalized public index catalog line:\n%s", res.Instructions)
	}
	if strings.Contains(res.Instructions, "secret-idx") || strings.Contains(res.Instructions, "Private internal notes") {
		t.Errorf("private index leaked into initialize instructions:\n%s", res.Instructions)
	}
	if strings.Contains(res.Instructions, "- nodesc") {
		t.Errorf("index without description should be omitted:\n%s", res.Instructions)
	}
	contractAssertMentionsRegistered(t, res.Instructions, srv)
}

func TestInitializeInstructions_RespectsGLEANNTagsAndClientPin(t *testing.T) {
	indexDir := t.TempDir()
	t.Setenv("GLEANN_TAGS", "team-a")
	writeCatalogTestMeta(t, indexDir, "alpha", "Team A handbook", []string{"team-a"}, true)
	writeCatalogTestMeta(t, indexDir, "beta", "Team B handbook", []string{"team-b"}, true)

	cat := indexCatalogSummaryCtx(context.Background(), indexDir)
	if !strings.Contains(cat, "alpha") {
		t.Errorf("expected team-a index alpha in catalog, got %q", cat)
	}
	if strings.Contains(cat, "beta") {
		t.Errorf("team-b index beta leaked under GLEANN_TAGS=team-a, got %q", cat)
	}

	pinnedCtx := clientpin.NewContext(context.Background(), clientpin.New("alpha"))
	catPinned := indexCatalogSummaryCtx(pinnedCtx, indexDir)
	if strings.Contains(catPinned, "beta") {
		t.Errorf("pinned context leaked beta: %q", catPinned)
	}

	// serverInstructionsWithDocsClean (used for pinnedInstructions) omits catalog.
	pinnedInstr := serverInstructionsWithDocsClean("core", "", false)
	if strings.Contains(pinnedInstr, "Available indexes") {
		t.Errorf("pinned instructions must not include index catalog:\n%s", pinnedInstr)
	}
}

func TestMCP_ToolDescriptionsReflexiveTriggers(t *testing.T) {
	srv := contractProfileServer(t, Config{ToolsProfile: "core"}, "")
	memTool := srv.buildMemorySearchTool()
	if !strings.Contains(memTool.Description, "before claiming a decision was never made") {
		t.Errorf("memory_search description missing reflexive trigger: %q", memTool.Description)
	}
	searchTool := srv.buildSearchTool()
	if !strings.Contains(searchTool.Description, "user-curated indexes") {
		t.Errorf("gleann_search description missing curated index guidance: %q", searchTool.Description)
	}
}
