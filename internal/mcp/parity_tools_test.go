package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mcpsdk "github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

func parityTestServer(t *testing.T) *Server {
	t.Helper()
	srv := NewServer(Config{
		IndexDir:          t.TempDir(),
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "test-model",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
		ToolsProfile:      "full",
	})
	t.Cleanup(srv.Close)
	return srv
}

func writeParityIndexMeta(t *testing.T, srv *Server, name string, passages int) {
	t.Helper()
	dir := filepath.Join(srv.config.IndexDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(gleann.IndexMeta{
		Name: name, Backend: "hnsw", EmbeddingModel: "test-model",
		NumPassages: passages, StoreFormat: 2,
	})
	if err := os.WriteFile(filepath.Join(dir, name+".meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
}

func callParityTool(t *testing.T, srv *Server, name string, args map[string]any) *mcpsdk.CallToolResult {
	t.Helper()
	st := srv.mcpServer.GetTool(name)
	if st == nil {
		t.Fatalf("tool %q not registered", name)
	}
	req := mcpsdk.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := st.Handler(context.Background(), req)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res == nil {
		t.Fatalf("%s: nil result", name)
	}
	return res
}

func TestParityTools_StructuredHealthAndStorage(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", cfgDir)
	srv := parityTestServer(t)
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := callParityTool(t, srv, "gleann_health", nil)
	if h.IsError {
		t.Fatalf("health error: %v", h.StructuredContent)
	}
	health, ok := h.StructuredContent.(gleann.HealthInfo)
	if !ok {
		t.Fatalf("health structured type = %T", h.StructuredContent)
	}
	want := gleann.BuildHealthInfo("test")
	if health.Status != want.Status || health.Version != "test" || health.Engine != want.Engine ||
		len(health.Features) != len(want.Features) || health.Features[0] != want.Features[0] {
		t.Errorf("health = %+v, want %+v", health, want)
	}

	st := callParityTool(t, srv, "gleann_storage", nil)
	if st.IsError {
		t.Fatalf("storage error: %v", st.StructuredContent)
	}
	rep, ok := st.StructuredContent.(gleann.StorageReport)
	if !ok {
		t.Fatalf("storage structured type = %T", st.StructuredContent)
	}
	if rep.IndexDir != srv.config.IndexDir || rep.DataDir != cfgDir || rep.DataBytes != 2 ||
		rep.DataFolders["config.json"] != 2 {
		t.Errorf("storage report = %+v", rep)
	}
	for _, name := range []string{"gleann_health", "gleann_storage", "gleann_passages", "gleann_sections"} {
		tool := srv.mcpServer.GetTool(name).Tool
		if tool.OutputSchema.Type != "object" {
			t.Errorf("%s outputSchema.type = %q, want object", name, tool.OutputSchema.Type)
		}
	}
}

func TestParityTools_PassagesAndSectionsMatchListing(t *testing.T) {
	srv := parityTestServer(t)
	writeParityIndexMeta(t, srv, "demo", 4)
	seedDocStore(t, srv, "demo",
		docSeed{source: "docs/a.md", passages: []store.NewPassage{
			{Text: "intro one", Meta: `{"section_id":"s0","section_title":"Intro","section_path":"Intro","heading_level":1}`},
			{Text: "intro two", Meta: `{"section_id":"s0","section_title":"Intro","section_path":"Intro","heading_level":1}`},
			{Text: "details", Meta: `{"section_id":"s1","section_title":"Details","section_path":"Intro > Details","heading_level":2}`},
		}},
		docSeed{source: "plain.txt", passages: []store.NewPassage{{Text: "plain text", Meta: `{}`}}},
	)

	res := callParityTool(t, srv, "gleann_passages", map[string]any{"index": "demo", "limit": 2.0, "offset": 1.0})
	if res.IsError {
		t.Fatalf("passages error: %v", res.StructuredContent)
	}
	got, ok := res.StructuredContent.(passageListPayload)
	if !ok {
		t.Fatalf("passages structured type = %T", res.StructuredContent)
	}
	want, err := gleann.ListStoredPassages(context.Background(), srv.config.IndexDir, "demo", 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Count != len(want) || got.Limit != 2 || got.Offset != 1 || len(got.Passages) != len(want) {
		t.Errorf("passages payload = %+v, want count %d", got, len(want))
	}
	for i := range want {
		if got.Passages[i].ID != want[i].ID || got.Passages[i].Text != want[i].Text || got.Passages[i].ChunkNo != want[i].ChunkNo {
			t.Errorf("passage %d = %+v, want %+v", i, got.Passages[i], want[i])
		}
	}

	secRes := callParityTool(t, srv, "gleann_sections", map[string]any{"index": "demo", "limit": 10.0})
	if secRes.IsError {
		t.Fatalf("sections error: %v", secRes.StructuredContent)
	}
	secGot, ok := secRes.StructuredContent.(sectionListPayload)
	if !ok {
		t.Fatalf("sections structured type = %T", secRes.StructuredContent)
	}
	secWant, err := gleann.ListStoredSections(context.Background(), srv.config.IndexDir, "demo", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if secGot.Count != len(secWant) || secGot.Limit != 10 || len(secGot.Sections) != len(secWant) {
		t.Errorf("sections payload = %+v, want %d sections", secGot, len(secWant))
	}
	if len(secGot.Sections) != 2 || secGot.Sections[0].SectionID != "s0" || secGot.Sections[0].PassageCount != 2 ||
		secGot.Sections[1].SectionID != "s1" {
		t.Errorf("sections = %+v", secGot.Sections)
	}

	// Invalid pagination and missing/private indexes are structured errors.
	for _, tc := range []struct {
		name string
		args map[string]any
		code string
	}{
		{"bad limit", map[string]any{"index": "demo", "limit": float32(2)}, mcpErrInvalidArgument},
		{"limit too high", map[string]any{"index": "demo", "limit": 100000.0}, mcpErrInvalidArgument},
		{"bad offset", map[string]any{"index": "demo", "offset": -1.0}, mcpErrInvalidArgument},
		{"missing index", map[string]any{"index": "ghost"}, mcpErrNotFound},
		{"missing index arg", map[string]any{}, mcpErrInvalidArgument},
	} {
		r := callParityTool(t, srv, "gleann_passages", tc.args)
		if !r.IsError {
			t.Errorf("%s: expected tool error", tc.name)
			continue
		}
		env, ok := r.StructuredContent.(mcpErrorEnvelope)
		if !ok || env.Error.Code != tc.code {
			t.Errorf("%s: structured error = %#v, want code %q", tc.name, r.StructuredContent, tc.code)
		}
	}
}

func TestParityTools_ListStructuredAllAndTags(t *testing.T) {
	t.Setenv("GLEANN_TAGS", "")
	srv := parityTestServer(t)
	writeParityIndexMeta(t, srv, "public", 1)
	writeParityIndexMeta(t, srv, "private", 1)
	if err := gleann.UpdateIndexMeta(srv.config.IndexDir, "private", func(m *gleann.IndexMeta) {
		v := false
		m.MCPExposed = &v
		m.Tags = []string{"internal"}
	}); err != nil {
		t.Fatal(err)
	}
	if err := gleann.UpdateIndexMeta(srv.config.IndexDir, "public", func(m *gleann.IndexMeta) {
		m.Tags = []string{"team"}
	}); err != nil {
		t.Fatal(err)
	}

	res := callParityTool(t, srv, "gleann_list", map[string]any{})
	if res.IsError {
		t.Fatalf("list error: %v", res.StructuredContent)
	}
	got, ok := res.StructuredContent.(indexListPayload)
	if !ok || got.Count != 1 || got.Indexes[0].Name != "public" {
		t.Errorf("default list = %#v", res.StructuredContent)
	}
	allRes := callParityTool(t, srv, "gleann_list", map[string]any{"all": true})
	if allRes.IsError {
		t.Fatalf("list all error: %v", allRes.StructuredContent)
	}
	allGot, ok := allRes.StructuredContent.(indexListPayload)
	if !ok || allGot.Count != 2 {
		t.Errorf("all list = %#v, want 2 indexes", allRes.StructuredContent)
	}
	if bad := callParityTool(t, srv, "gleann_list", map[string]any{"all": "yes"}); !bad.IsError {
		t.Error("non-boolean all must be an error")
	}

	// GLEANN_TAGS remains an operator boundary even with all=true.
	t.Setenv("GLEANN_TAGS", "team")
	tagRes := callParityTool(t, srv, "gleann_list", map[string]any{"all": true})
	tagGot, ok := tagRes.StructuredContent.(indexListPayload)
	if tagRes.IsError || !ok || tagGot.Count != 1 || tagGot.Indexes[0].Name != "public" {
		t.Errorf("tag-filtered all list = %#v", tagRes.StructuredContent)
	}
	// Private index reads are refused with a structured unauthorized error.
	priv := callParityTool(t, srv, "gleann_passages", map[string]any{"index": "private"})
	if !priv.IsError {
		t.Fatal("private index read succeeded")
	}
	env, ok := priv.StructuredContent.(mcpErrorEnvelope)
	if !ok || env.Error.Code != mcpErrUnauthorized || !strings.Contains(env.Error.Message, "private") {
		t.Errorf("private error = %#v", priv.StructuredContent)
	}
}
