package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	mcpsdk "github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

func writeTestMeta(t *testing.T, dir, name string, exposed bool, tags []string) {
	t.Helper()
	idxDir := filepath.Join(dir, name)
	if err := os.MkdirAll(idxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := gleann.IndexMeta{
		Name:       name,
		SourceDir:  t.TempDir(),
		MCPExposed: &exposed,
		Tags:       tags,
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(idxDir, name+".meta.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizeIndex_DeniesPrivateAndOutOfTag(t *testing.T) {
	dir := t.TempDir()
	writeTestMeta(t, dir, "pub", true, []string{"public"})
	writeTestMeta(t, dir, "priv", false, []string{"public"})

	s := NewServer(Config{IndexDir: dir, EmbeddingProvider: "mock"})
	defer s.Close()

	if _, err := s.authorizeIndex(context.Background(), "pub"); err != nil {
		t.Fatalf("expected pub allowed: %v", err)
	}
	if _, err := s.authorizeIndex(context.Background(), "priv"); err == nil {
		t.Fatal("expected priv denied")
	}

	// Graph handlers must refuse private index.
	for name, fn := range map[string]func(context.Context, mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error){
		"communities":     s.handleCommunities,
		"risk_analysis":   s.handleRiskAnalysis,
		"repo_map":        s.handleRepoMap,
		"navigate_symbol": s.handleNavigateSymbol,
	} {
		req := mcpsdk.CallToolRequest{}
		req.Params.Arguments = map[string]any{"index": "priv", "symbol": "Foo"}
		res, err := fn(context.Background(), req)
		if err != nil {
			t.Fatalf("%s returned transport err: %v", name, err)
		}
		if res == nil || !res.IsError {
			t.Errorf("%s did not reject private index", name)
		}
	}

	// GLEANN_TAGS restriction must also block authorizeIndex and authorizeIndexIfPresent.
	t.Setenv("GLEANN_TAGS", "team-a")
	if _, err := s.authorizeIndex(context.Background(), "pub"); err == nil {
		t.Error("expected pub denied under GLEANN_TAGS=team-a")
	}
	if err := s.authorizeIndexIfPresent(context.Background(), "pub"); err == nil {
		t.Error("expected authorizeIndexIfPresent(pub) denied under GLEANN_TAGS=team-a")
	}
	if err := s.authorizeIndexIfPresent(context.Background(), "nonexistent"); err == nil {
		t.Error("expected authorizeIndexIfPresent(nonexistent) denied under GLEANN_TAGS=team-a")
	}
}
