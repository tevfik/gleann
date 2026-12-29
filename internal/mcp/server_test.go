package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

func createEmptyCallToolRequest() mcp.CallToolRequest {
	return mcp.CallToolRequest{}
}

func TestNewServer_ToolRegistration(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	if srv == nil {
		t.Fatal("NewServer returned nil")
	}
	if srv.mcpServer == nil {
		t.Fatal("mcpServer is nil")
	}
}

func TestNewServer_ToolNames(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	// Verify tool definitions are well-formed
	tools := []struct {
		name string
		fn   func() interface{ GetName() string }
	}{
		{"gleann_search", nil},
		{"gleann_list", nil},
		{"gleann_ask", nil},
		{"gleann_graph_neighbors", nil},
		{"gleann_document_links", nil},
		{"gleann_read_full_document", nil},
		{"gleann_sync", nil},
	}

	// Build tools directly to verify their structure
	builtTools := map[string]bool{
		srv.buildSearchTool().Name:           true,
		srv.buildListTool().Name:             true,
		srv.buildAskTool().Name:              true,
		srv.buildGraphNeighborsTool().Name:   true,
		srv.buildDocumentLinksTool().Name:    true,
		srv.buildReadFullDocumentTool().Name: true,
		srv.buildDocumentTOCTool().Name:      true,
		srv.buildSyncTool().Name:             true,
	}

	for _, tt := range tools {
		if !builtTools[tt.name] {
			t.Errorf("tool %q not found in registered tools", tt.name)
		}
	}
}

func TestParseFilters(t *testing.T) {
	tests := []struct {
		name      string
		args      map[string]interface{}
		wantCount int
		wantLogic string
	}{
		{
			name:      "no filters",
			args:      map[string]interface{}{},
			wantCount: 0,
			wantLogic: "and",
		},
		{
			name: "single filter",
			args: map[string]interface{}{
				"filters": []interface{}{
					map[string]interface{}{
						"field":    "ext",
						"operator": "eq",
						"value":    ".go",
					},
				},
			},
			wantCount: 1,
			wantLogic: "and",
		},
		{
			name: "multiple filters with or logic",
			args: map[string]interface{}{
				"filter_logic": "or",
				"filters": []interface{}{
					map[string]interface{}{
						"field":    "ext",
						"operator": "eq",
						"value":    ".go",
					},
					map[string]interface{}{
						"field":    "type",
						"operator": "eq",
						"value":    "function",
					},
				},
			},
			wantCount: 2,
			wantLogic: "or",
		},
		{
			name: "invalid filter entry refuses the list",
			args: map[string]interface{}{
				"filters": []interface{}{
					"not a map",
					map[string]interface{}{
						"field":    "ext",
						"operator": "eq",
						"value":    ".py",
					},
				},
			},
			wantCount: 0,
			wantLogic: "and",
		},
		{
			name: "logic in capitals",
			args: map[string]interface{}{
				"filter_logic": "OR",
			},
			wantCount: 0,
			wantLogic: "or",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filters, logic, _ := parseFilters(tt.args)
			if len(filters) != tt.wantCount {
				t.Errorf("parseFilters() got %d filters, want %d", len(filters), tt.wantCount)
			}
			if logic != tt.wantLogic {
				t.Errorf("parseFilters() logic = %q, want %q", logic, tt.wantLogic)
			}
		})
	}
}

func TestHandleList_EmptyIndexDir(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	// Create a mock MCP request
	result, err := srv.handleList(context.Background(), createEmptyCallToolRequest())
	if err != nil {
		t.Fatalf("handleList returned error: %v", err)
	}
	if result == nil {
		t.Fatal("handleList returned nil result")
	}
}

func TestHandleList_WithIndexes(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a fake index directory with its metadata file
	indexDir := filepath.Join(tmpDir, "test-index")
	if err := os.MkdirAll(indexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"name":"test-index","backend":"hnsw","embedding_model":"bge-m3","num_passages":42}`
	if err := os.WriteFile(filepath.Join(indexDir, "test-index.meta.json"), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	result, err := srv.handleList(context.Background(), createEmptyCallToolRequest())
	if err != nil {
		t.Fatalf("handleList returned error: %v", err)
	}
	if got := extractText(result); !strings.Contains(got, "test-index") {
		t.Errorf("the list does not name the index: %q", got)
	}
}

func TestBuildSearchTool_Schema(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	tool := srv.buildSearchTool()
	if tool.Name != "gleann_search" {
		t.Errorf("search tool name = %q, want %q", tool.Name, "gleann_search")
	}
	if len(tool.InputSchema.Required) != 1 {
		t.Errorf("search tool required params = %d, want 1", len(tool.InputSchema.Required))
	}

	// Verify required fields (index auto-resolves when omitted)
	required := map[string]bool{}
	for _, r := range tool.InputSchema.Required {
		required[r] = true
	}
	if !required["query"] || required["index"] {
		t.Error("search tool should require only 'query' (index is optional and auto-resolved)")
	}

	// Verify graph_context property is present in schema
	props := tool.InputSchema.Properties
	if _, ok := props["graph_context"]; !ok {
		t.Error("search tool schema should include 'graph_context' property")
	} else {
		gcProp := props["graph_context"].(map[string]interface{})
		if gcProp["type"] != "boolean" {
			t.Errorf("graph_context type = %v, want boolean", gcProp["type"])
		}
	}
}

func TestLRUEviction(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	// touchLRU should handle empty list gracefully
	srv.touchLRU("nonexistent")
	if len(srv.searcherLRU) != 0 {
		t.Errorf("touchLRU on empty list should not add entries, got %d", len(srv.searcherLRU))
	}

	// evictOldest on empty should not panic
	srv.evictOldest()
	if len(srv.searchers) != 0 {
		t.Error("evictOldest on empty should leave searchers empty")
	}

	// Simulate adding entries to searcherLRU and searchers
	for i := 0; i < 3; i++ {
		name := "idx-" + string(rune('a'+i))
		srv.searchers[name] = nil // placeholder, Close() won't be called on nil
		srv.searcherLRU = append(srv.searcherLRU, name)
	}

	// Touch middle entry — should move to end
	srv.touchLRU("idx-b")
	if srv.searcherLRU[len(srv.searcherLRU)-1] != "idx-b" {
		t.Errorf("touchLRU should move 'idx-b' to end, got %v", srv.searcherLRU)
	}

	// Evict oldest
	srv.evictOldest()
	if _, ok := srv.searchers["idx-a"]; ok {
		t.Error("evictOldest should have removed 'idx-a'")
	}
	if len(srv.searcherLRU) != 2 {
		t.Errorf("after eviction LRU len = %d, want 2", len(srv.searcherLRU))
	}
}

func TestMaxCachedSearchers(t *testing.T) {
	if maxCachedSearchers < 1 {
		t.Error("maxCachedSearchers should be at least 1")
	}
}

func TestBuildReadFullDocumentTool_Schema(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	tool := srv.buildReadFullDocumentTool()
	if tool.Name != "gleann_read_full_document" {
		t.Errorf("expected tool name gleann_read_full_document, got %q", tool.Name)
	}

	required := map[string]bool{}
	for _, r := range tool.InputSchema.Required {
		required[r] = true
	}
	if !required["index"] || !required["vpath"] {
		t.Errorf("expected required fields index and vpath, got %v", tool.InputSchema.Required)
	}
}

func TestHandleReadFullDocument_Validation(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	// 1. Invalid arguments format
	reqBad := mcp.CallToolRequest{}
	reqBad.Params.Arguments = "invalid-type"
	res, err := srv.handleReadFullDocument(context.Background(), reqBad)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Errorf("expected error result for invalid arguments format")
	}

	// 2. Missing required parameters
	reqMissing := mcp.CallToolRequest{}
	reqMissing.Params.Arguments = map[string]interface{}{
		"index": "",
		"vpath": "",
	}
	res2, err := srv.handleReadFullDocument(context.Background(), reqMissing)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res2.IsError {
		t.Errorf("expected error result for empty arguments")
	}

	// 3. Fallback on-disk read inside the index's source directory
	srcDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmpDir, "docs-idx"), 0o755); err != nil {
		t.Fatal(err)
	}
	metaJSON, _ := json.Marshal(gleann.IndexMeta{Name: "docs-idx", SourceDir: srcDir})
	if err := os.WriteFile(filepath.Join(tmpDir, "docs-idx", "docs-idx.meta.json"), metaJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	testFilePath := filepath.Join(srcDir, "readme.md")
	testContent := "# Gleann Full Document Test Content\nValidating read_full_document tool."
	if err := os.WriteFile(testFilePath, []byte(testContent), 0644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	reqFallback := mcp.CallToolRequest{}
	reqFallback.Params.Arguments = map[string]interface{}{
		"index": "docs-idx",
		"vpath": testFilePath,
	}
	res3, err := srv.handleReadFullDocument(context.Background(), reqFallback)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res3.IsError {
		t.Errorf("expected successful file read via fallback, got error result")
	}

	// 4. Relative vpath resolves against the source directory.
	reqRel := mcp.CallToolRequest{}
	reqRel.Params.Arguments = map[string]interface{}{"index": "docs-idx", "vpath": "readme.md"}
	if res4, _ := srv.handleReadFullDocument(context.Background(), reqRel); res4.IsError {
		t.Errorf("relative vpath refused")
	}
}

func TestHandleReadFullDocument_RefusesOutsideSource(t *testing.T) {
	srv, src := serverWithSource(t)
	outsideDir := t.TempDir()
	secret := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A sibling directory sharing the source directory's name as a prefix.
	sibling := src + "-sibling"
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sibling) })
	siblingFile := filepath.Join(sibling, "x.txt")
	if err := os.WriteFile(siblingFile, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	vpaths := []string{secret, siblingFile, "../" + filepath.Base(outsideDir) + "/secret.txt"}
	if err := os.Symlink(secret, filepath.Join(src, "link.txt")); err == nil {
		vpaths = append(vpaths, "link.txt")
	}
	for _, index := range []string{"src", "nonexistent-index"} {
		for _, vp := range vpaths {
			req := mcp.CallToolRequest{}
			req.Params.Arguments = map[string]interface{}{"index": index, "vpath": vp}
			res, err := srv.handleReadFullDocument(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			var text string
			for _, c := range res.Content {
				if tc, ok := c.(mcp.TextContent); ok {
					text += tc.Text
				}
			}
			if strings.Contains(text, "TOP-SECRET") {
				t.Errorf("index %q vpath %q leaked content", index, vp)
			}
		}
	}
}

func TestBuildDocumentTOCTool_Schema(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	tool := srv.buildDocumentTOCTool()
	if tool.Name != "gleann_document_toc" {
		t.Errorf("expected tool name gleann_document_toc, got %q", tool.Name)
	}

	required := map[string]bool{}
	for _, r := range tool.InputSchema.Required {
		required[r] = true
	}
	if !required["index"] {
		t.Errorf("expected required field index, got %v", tool.InputSchema.Required)
	}
}

func TestHandleDocumentTOC_Validation(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})

	// 1. Invalid arguments format
	reqBad := mcp.CallToolRequest{}
	reqBad.Params.Arguments = "invalid-type"
	res, err := srv.handleDocumentTOC(context.Background(), reqBad)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Errorf("expected error result for invalid arguments format")
	}

	// 2. Missing required index parameter
	reqMissing := mcp.CallToolRequest{}
	reqMissing.Params.Arguments = map[string]interface{}{
		"index": "",
	}
	res2, err := srv.handleDocumentTOC(context.Background(), reqMissing)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res2.IsError {
		t.Errorf("expected error result for empty index")
	}
}

func TestBuildSyncTool(t *testing.T) {
	srv := &Server{}
	tool := srv.buildSyncTool()

	if tool.Name != "gleann_sync" {
		t.Errorf("expected name gleann_sync, got %s", tool.Name)
	}
	if tool.Description == "" {
		t.Errorf("expected non-empty description")
	}

	props := tool.InputSchema.Properties
	if props["index"] == nil {
		t.Errorf("expected property index")
	}
	if props["docs_dir"] == nil {
		t.Errorf("expected property docs_dir")
	}
	if props["files"] == nil {
		t.Errorf("expected property files")
	}

	// index is now optional (auto-inferred from current workspace directory if omitted)
	if props["index"] == nil {
		t.Errorf("expected property index")
	}
}

func TestHandleSync(t *testing.T) {
	t.Setenv("GLEANN_ALLOWED_ROOTS", os.TempDir())
	tmpDir := t.TempDir()
	t.Setenv("GLEANN_MEMORY_DIR", tmpDir)
	srv := NewServer(Config{
		IndexDir:          tmpDir,
		EmbeddingProvider: "ollama",
		EmbeddingModel:    "bge-m3",
		OllamaHost:        gleann.DefaultOllamaHost,
		Version:           "test",
	})
	defer srv.Close()

	var capturedOpts SyncOptions
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		capturedOpts = opts
		return "Mock build complete", nil
	}

	cwd, _ := os.Getwd()

	// 1. Auto-resolves index and docs_dir when omitted
	reqOmitted := mcp.CallToolRequest{}
	reqOmitted.Params.Arguments = map[string]interface{}{}
	res, err := srv.handleSync(context.Background(), reqOmitted)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected auto-resolved success, got error: %v", res)
	}
	if capturedOpts.IndexName != strings.ToLower(filepath.Base(cwd)) {
		t.Errorf("expected auto-resolved index %s, got %s", strings.ToLower(filepath.Base(cwd)), capturedOpts.IndexName)
	}
	if capturedOpts.DocsDir != cwd {
		t.Errorf("expected auto-resolved docsDir %s, got %s", cwd, capturedOpts.DocsDir)
	}

	// 2. Non-existent index without docs_dir (auto-builds with docs_dir=cwd)
	reqNoDocsDir := mcp.CallToolRequest{}
	reqNoDocsDir.Params.Arguments = map[string]interface{}{
		"index": "auto-cwd-idx",
	}
	res, err = srv.handleSync(context.Background(), reqNoDocsDir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected auto-build success with docs_dir=cwd, got: %v", res)
	}
	if capturedOpts.DocsDir != cwd || capturedOpts.IndexName != "auto-cwd-idx" || !capturedOpts.IsNew {
		t.Errorf("unexpected options: %+v", capturedOpts)
	}

	// 3. Non-existent index WITH explicit docs_dir (auto-builds with mode=code)
	// Under the allowed root (the temp directory); "/tmp/new-repo" is outside
	// it on macOS (TMPDIR is under /var/folders) and Windows.
	newRepo := filepath.Join(t.TempDir(), "new-repo")
	if err := os.MkdirAll(newRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	reqAutoBuild := mcp.CallToolRequest{}
	reqAutoBuild.Params.Arguments = map[string]interface{}{
		"index":    "new-auto-idx",
		"docs_dir": newRepo,
	}
	res, err = srv.handleSync(context.Background(), reqAutoBuild)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected auto-build success, got error: %v", res)
	}
	if !capturedOpts.IsNew || capturedOpts.IndexName != "new-auto-idx" || capturedOpts.Mode != "code" || !capturedOpts.NoPlugins {
		t.Errorf("unexpected auto-build options: %+v", capturedOpts)
	}

	// 4. Existing index with mocked syncRunner and custom mode
	testIndex := "test-sync-idx"
	idxDir := filepath.Join(tmpDir, testIndex)
	_ = os.MkdirAll(idxDir, 0755)
	meta := gleann.IndexMeta{
		Name:      testIndex,
		SourceDir: "/tmp/mock-source",
	}
	metaBytes, _ := json.Marshal(meta)
	_ = os.WriteFile(filepath.Join(idxDir, testIndex+".meta.json"), metaBytes, 0644)

	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		capturedOpts = opts
		return "Mock sync complete: 2 files processed", nil
	}

	reqValid := mcp.CallToolRequest{}
	reqValid.Params.Arguments = map[string]interface{}{
		"index": testIndex,
		"files": []interface{}{"file1.go", "file2.go"},
		"mode":  "docs",
	}
	res, err = srv.handleSync(context.Background(), reqValid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected success, got error: %v", res)
	}

	if capturedOpts.IndexName != testIndex {
		t.Errorf("expected index %s, got %s", testIndex, capturedOpts.IndexName)
	}
	if capturedOpts.DocsDir != "/tmp/mock-source" {
		t.Errorf("expected docs /tmp/mock-source, got %s", capturedOpts.DocsDir)
	}
	if len(capturedOpts.Files) != 2 || capturedOpts.Files[0] != "file1.go" {
		t.Errorf("expected files [file1.go, file2.go], got %v", capturedOpts.Files)
	}
	if capturedOpts.Mode != "docs" {
		t.Errorf("expected mode 'docs', got %s", capturedOpts.Mode)
	}
	if capturedOpts.IsNew {
		t.Errorf("expected isNew=false for existing index")
	}

	// 5. Long-running sync: returns in_progress if takes > timeout, and prevents duplicate executions
	srv.syncWaitTimeout = 50 * time.Millisecond
	blockRunner := make(chan struct{})
	var syncCallCount atomic.Int64
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		syncCallCount.Add(1)
		<-blockRunner
		return "Done", nil
	}

	reqSlow := mcp.CallToolRequest{}
	reqSlow.Params.Arguments = map[string]interface{}{
		"index": testIndex,
	}

	// First call should wait timeout and return in_progress
	resSlow, err := srv.handleSync(context.Background(), reqSlow)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resSlow.IsError {
		t.Fatalf("expected non-error, got: %v", resSlow)
	}
	var resMap map[string]any
	textContent := resSlow.Content[0].(mcp.TextContent).Text
	if err := json.Unmarshal([]byte(textContent), &resMap); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}
	if resMap["status"] != "in_progress" {
		t.Errorf("expected status in_progress, got %v", resMap["status"])
	}

	// Second concurrent call should return immediately with in_progress and NOT invoke syncRunner again
	resConcurrent, err := srv.handleSync(context.Background(), reqSlow)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resConcurrent.IsError {
		t.Fatalf("expected non-error, got: %v", resConcurrent)
	}
	if syncCallCount.Load() != 1 {
		t.Errorf("expected syncRunner called only once, called %d times", syncCallCount.Load())
	}

	// Release runner
	close(blockRunner)

	// Wait for background task to complete and unregister
	for i := 0; i < 50; i++ {
		resFinal, err := srv.handleSync(context.Background(), reqSlow)
		if err == nil && !resFinal.IsError {
			var m map[string]any
			tc := resFinal.Content[0].(mcp.TextContent).Text
			if json.Unmarshal([]byte(tc), &m) == nil && m["status"] == "success" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestServerCleanToolNames(t *testing.T) {
	srvClean := NewServer(Config{
		CleanToolNames: true,
		IndexDir:       t.TempDir(),
	})
	defer srvClean.Close()

	if !srvClean.cleanToolNames {
		t.Error("expected cleanToolNames to be true")
	}

	// Verify addTool strips gleann_ prefix
	mockHandler := func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, nil
	}

	tool := mcp.Tool{Name: "gleann_test_tool"}
	srvClean.addTool(tool, mockHandler)

	toolMem := mcp.Tool{Name: "memory_test_tool"}
	srvClean.addTool(toolMem, mockHandler)

	cleanInstr := serverInstructionsWithDocsClean("core", "", true)
	for _, want := range []string{"\bdef\b", "impact", "graph_neighbors", "search", "read", "memory_context"} {
		if want == "\bdef\b" {
			if !strings.Contains(cleanInstr, "→\n  def ") && !strings.Contains(cleanInstr, " def ") {
				t.Errorf("clean instructions missing def:\n%s", cleanInstr)
			}
			continue
		}
		if !strings.Contains(cleanInstr, want) {
			t.Errorf("clean instructions missing %q:\n%s", want, cleanInstr)
		}
	}
	for _, bad := range []string{"gleann_def", "gleann_search", "gleann_impact", "gleann_graph_neighbors", "gleann_read", "gleann_sync", "gleann_doc_info"} {
		if strings.Contains(cleanInstr, bad) {
			t.Errorf("clean instructions must not contain prefixed name %q", bad)
		}
	}
	canonicalInstr := serverInstructionsWithDocsClean("core", "", false)
	for _, want := range []string{"gleann_def", "gleann_search", "gleann_impact", "memory_context"} {
		if !strings.Contains(canonicalInstr, want) {
			t.Errorf("canonical instructions missing %q", want)
		}
	}
}

func TestHandleSearch_AutoResolveEmptyIndex(t *testing.T) {
	tmpDir := t.TempDir()
	srv := NewServer(Config{IndexDir: tmpDir})
	defer srv.Close()

	// Calling handleSearch with empty query should return error
	reqEmptyQuery := mcp.CallToolRequest{}
	reqEmptyQuery.Params.Arguments = map[string]interface{}{}
	res, err := srv.handleSearch(context.Background(), reqEmptyQuery)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error for empty query")
	}

	// Calling handleSearch with query but empty index and no indexes found
	reqEmptyIdx := mcp.CallToolRequest{}
	reqEmptyIdx.Params.Arguments = map[string]interface{}{
		"query": "test query",
	}
	res2, err := srv.handleSearch(context.Background(), reqEmptyIdx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res2.Content) == 0 {
		t.Error("expected content in response")
	}
}

func TestHandleSync_ProgressReporting(t *testing.T) {
	t.Setenv("GLEANN_ALLOWED_ROOTS", os.TempDir())
	// handleSync returns live progress when sync is in progress
	tmpDir := t.TempDir()
	srv := NewServer(Config{IndexDir: tmpDir})
	defer srv.Close()
	srv.syncWaitTimeout = 50 * time.Millisecond

	blockRunner := make(chan struct{})
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		if opts.OnProgress != nil {
			opts.OnProgress("vector_index", 45.0, 450, 1000, 18.5, 32.0)
		}
		<-blockRunner
		return "done", nil
	}

	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]interface{}{
		"index":    "progress_test_idx",
		"docs_dir": t.TempDir(),
	}

	// First call starts background sync and times out (returns in_progress)
	res1, err := srv.handleSync(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	tc1 := res1.Content[0].(mcp.TextContent).Text
	var m1 map[string]any
	if err := json.Unmarshal([]byte(tc1), &m1); err != nil {
		t.Fatalf("failed to unmarshal JSON: %v", err)
	}
	if m1["status"] != "in_progress" {
		t.Fatalf("expected in_progress, got %v", m1["status"])
	}
	if m1["pct"] != 45.0 {
		t.Errorf("expected pct 45.0, got %v", m1["pct"])
	}
	if m1["items_done"] != float64(450) {
		t.Errorf("expected items_done 450, got %v", m1["items_done"])
	}
	if m1["total_items"] != float64(1000) {
		t.Errorf("expected total_items 1000, got %v", m1["total_items"])
	}

	// Second concurrent call queries status immediately
	res2, err := srv.handleSync(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	tc2 := res2.Content[0].(mcp.TextContent).Text
	var m2 map[string]any
	if err := json.Unmarshal([]byte(tc2), &m2); err != nil {
		t.Fatalf("failed to unmarshal JSON: %v", err)
	}
	if m2["status"] != "in_progress" {
		t.Fatalf("expected in_progress, got %v", m2["status"])
	}
	if m2["pct"] != 45.0 || m2["phase"] != "vector_index" {
		t.Errorf("expected pct=45.0, phase=vector_index, got pct=%v, phase=%v", m2["pct"], m2["phase"])
	}

	// Release runner
	close(blockRunner)
}

func TestHandleSync_DocsDirAndFilesContained(t *testing.T) {
	srv, src := serverWithSource(t)
	allowed := t.TempDir()
	outside := t.TempDir()
	t.Setenv("GLEANN_ALLOWED_ROOTS", allowed)
	ran := false
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		ran = true
		return "ok", nil
	}

	call := func(args map[string]interface{}) *mcp.CallToolResult {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = args
		res, err := srv.handleSync(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	if res := call(map[string]interface{}{"index": "fresh", "docs_dir": outside}); !res.IsError || ran {
		t.Errorf("docs_dir outside the allowed roots must be refused (ran=%v)", ran)
	}
	if res := call(map[string]interface{}{"index": "src", "files": []interface{}{filepath.Join(outside, "x.go")}}); !res.IsError || ran {
		t.Errorf("file outside the source directory must be refused (ran=%v)", ran)
	}
	if res := call(map[string]interface{}{"index": "src", "files": []interface{}{"../escape.go"}}); !res.IsError || ran {
		t.Errorf("relative escape must be refused (ran=%v)", ran)
	}
	if res := call(map[string]interface{}{"index": "src", "files": []interface{}{filepath.Join(src, "ok.go")}}); res.IsError {
		t.Errorf("file inside the source directory refused: %v", res.Content)
	}
}

// getSearcher returns the cached searcher without keeping it borrowed: the
// caller must not hold it across a freshness replacement. Tool handlers use
// acquireSearcher and release the searcher when done.
func (s *Server) getSearcher(name string) (*gleann.LeannSearcher, error) {
	sr, release, err := s.acquireSearcher(name)
	if err != nil {
		return nil, err
	}
	release()
	return sr, nil
}

func TestResolveIndexName_SourceDirAndSubdirectory(t *testing.T) {
	indexDir := t.TempDir()
	wsRoot := t.TempDir()
	repoA := filepath.Join(wsRoot, "folder-a")
	subA := filepath.Join(repoA, "internal", "auth")
	repoB := filepath.Join(wsRoot, "folder-b")
	for _, d := range []string{subA, repoB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeMeta := func(name, src string) {
		t.Helper()
		dir := filepath.Join(indexDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		meta := gleann.IndexMeta{Name: name, Backend: "hnsw", SourceDir: src}
		data, err := json.Marshal(meta)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".meta.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Two exposed indexes whose names do NOT match folder basenames.
	writeMeta("idx-alpha", repoA)
	writeMeta("idx-beta", repoB)

	srv := NewServer(Config{IndexDir: indexDir})
	defer srv.Close()

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	t.Setenv("GLEANN_INDEX", "")

	// Exact SourceDir match.
	if err := os.Chdir(repoA); err != nil {
		t.Fatal(err)
	}
	if got := srv.resolveIndexName(); got != "idx-alpha" {
		t.Fatalf("resolveIndexName(repoA) = %q, want idx-alpha", got)
	}

	// Nested subdirectory inside SourceDir.
	if err := os.Chdir(subA); err != nil {
		t.Fatal(err)
	}
	if got := srv.resolveIndexName(); got != "idx-alpha" {
		t.Fatalf("resolveIndexName(subA) = %q, want idx-alpha", got)
	}

	// GLEANN_INDEX overrides SourceDir match.
	t.Setenv("GLEANN_INDEX", "idx-beta")
	if got := srv.resolveIndexName(); got != "idx-beta" {
		t.Fatalf("resolveIndexName(env override) = %q, want idx-beta", got)
	}

	// Single exposed index with an absolute SourceDir must NOT leak to an unrelated cwd.
	t.Setenv("GLEANN_INDEX", "")
	singleDir := t.TempDir()
	otherDir := t.TempDir()
	singleMetaDir := filepath.Join(singleDir, "only-repo")
	if err := os.MkdirAll(singleMetaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sm, _ := json.Marshal(gleann.IndexMeta{Name: "only-repo", Backend: "hnsw", SourceDir: repoA})
	if err := os.WriteFile(filepath.Join(singleMetaDir, "only-repo.meta.json"), sm, 0o644); err != nil {
		t.Fatal(err)
	}
	singleSrv := NewServer(Config{IndexDir: singleDir})
	defer singleSrv.Close()
	if err := os.Chdir(otherDir); err != nil {
		t.Fatal(err)
	}
	if got := singleSrv.resolveIndexName(); got != "" {
		t.Fatalf("resolveIndexName(unrelated cwd with absolute SourceDir) = %q, want empty (no cross-project leak)", got)
	}
	// Legacy single exposed index with empty SourceDir still falls back cleanly.
	smLegacy, _ := json.Marshal(gleann.IndexMeta{Name: "only-repo", Backend: "hnsw"})
	if err := os.WriteFile(filepath.Join(singleMetaDir, "only-repo.meta.json"), smLegacy, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := singleSrv.resolveIndexName(); got != "only-repo" {
		t.Fatalf("resolveIndexName(legacy empty SourceDir) = %q, want only-repo", got)
	}
}

func TestHandleRead_AutoPromotesLinesAndTask(t *testing.T) {
	ws := t.TempDir()
	idxDir := t.TempDir()
	metaDir := filepath.Join(idxDir, "proj")
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(gleann.IndexMeta{Name: "proj", Backend: "hnsw", SourceDir: ws})
	if err := os.WriteFile(filepath.Join(metaDir, "proj.meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("package demo\n\n")
	for i := 1; i <= 140; i++ {
		if i == 50 {
			b.WriteString("func targetHelper() string { return \"needle-value\" }\n")
		} else {
			b.WriteString(fmt.Sprintf("// filler line %d\n", i))
		}
	}
	fpath := filepath.Join(ws, "big.go")
	if err := os.WriteFile(fpath, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Config{IndexDir: idxDir})
	defer srv.Close()

	// Without mode, lines:"51-54" must promote to mode=lines (not signatures).
	res, err := srv.handleRead(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Arguments: map[string]any{"path": fpath, "lines": "51-54"}},
	})
	if err != nil || res.IsError {
		t.Fatalf("handleRead(lines) err=%v isError=%v content=%v", err, res.IsError, res.Content)
	}
	txt := extractText(res)
	if !strings.Contains(txt, "mode=lines") || !strings.Contains(txt, "needle-value") {
		t.Fatalf("expected auto-promoted mode=lines with body, got:\n%s", txt)
	}

	// Without mode, query must promote to mode=task.
	res2, err := srv.handleRead(context.Background(), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Arguments: map[string]any{"path": fpath, "query": "needle-value"}},
	})
	if err != nil || res2.IsError {
		t.Fatalf("handleRead(query) err=%v isError=%v content=%v", err, res2.IsError, res2.Content)
	}
	if txt2 := extractText(res2); !strings.Contains(txt2, "mode=task") {
		t.Fatalf("expected auto-promoted mode=task, got:\n%s", txt2)
	}
}

func TestHandleGraphNeighbors_AcceptsSymbolAlias(t *testing.T) {
	s := newGraphQueryServer(t)
	res := callToolResult(t, s.handleGraphNeighbors, map[string]any{
		"index":  graphToolsIndex,
		"symbol": "pkg.Entry",
	})
	if res.IsError {
		t.Fatalf("handleGraphNeighbors with symbol alias failed: %v", res.Content)
	}
}
