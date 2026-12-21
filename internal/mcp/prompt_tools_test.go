package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

func TestRegisterPrompts(t *testing.T) {
	cfg := Config{
		IndexDir:          t.TempDir(),
		EmbeddingProvider: "mock",
	}
	server := NewServer(cfg)

	// Create mock requests
	req1 := mcp.GetPromptRequest{}
	req1.Params.Name = "gleann-deep-refactor"
	req1.Params.Arguments = map[string]string{
		"index":     "test-index",
		"component": "auth",
	}

	// We expect this to fail gracefully because test-index does not exist
	res, err := server.handleDeepRefactorPrompt(context.Background(), req1)
	if err == nil {
		t.Errorf("Expected error for missing index, got nil")
	}
	if res != nil {
		t.Errorf("Expected nil result on error")
	}

	req2 := mcp.GetPromptRequest{}
	req2.Params.Name = "gleann-bug-hunter"
	req2.Params.Arguments = map[string]string{
		"index":             "test-index",
		"error_description": "panic: nil pointer dereference",
	}

	res2, err := server.handleBugHunterPrompt(context.Background(), req2)
	if err == nil {
		t.Errorf("Expected error for missing index, got nil")
	}
	if res2 != nil {
		t.Errorf("Expected nil result on error")
	}

	// Test missing arguments
	req3 := mcp.GetPromptRequest{}
	req3.Params.Arguments = map[string]string{"index": "test-index"} // missing component
	_, err = server.handleDeepRefactorPrompt(context.Background(), req3)
	if err == nil || err.Error() != "component argument is required" {
		t.Errorf("Expected component argument error, got: %v", err)
	}

	req4 := mcp.GetPromptRequest{}
	req4.Params.Arguments = map[string]string{"index": "test-index"} // missing error_description
	_, err = server.handleBugHunterPrompt(context.Background(), req4)
	if err == nil || err.Error() != "error_description argument is required" {
		t.Errorf("Expected error_description argument error, got: %v", err)
	}

	// Verify clean-names strips the "gleann-" prefix on prompt names.
	cleanSrv := NewServer(Config{
		IndexDir:          t.TempDir(),
		EmbeddingProvider: "mock",
		CleanToolNames:    true,
	})
	if got := server.promptName("gleann-bug-hunter"); got != "gleann-bug-hunter" {
		t.Errorf("default promptName = %q, want gleann-bug-hunter", got)
	}
	if got := cleanSrv.promptName("gleann-bug-hunter"); got != "bug-hunter" {
		t.Errorf("clean promptName = %q, want bug-hunter", got)
	}
	if got := cleanSrv.promptName("gleann-deep-refactor"); got != "deep-refactor" {
		t.Errorf("clean promptName = %q, want deep-refactor", got)
	}
}

func TestBugHunterPromptAutoResolvesIndexAndIncludesFailureMemory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", home)

	idxDir := t.TempDir()
	srcDir := t.TempDir()
	t.Setenv("GLEANN_INDEX", "demo")

	gCfg := gleann.DefaultConfig()
	gCfg.IndexDir = idxDir
	b, err := gleann.NewBuilder(gCfg, nil)
	if err != nil {
		t.Fatalf("NewBuilder: %v", err)
	}
	if _, err := b.BuildPassages("demo", []gleann.Item{
		{Text: "func Charge(client *Client) error { if client == nil { return ErrNilClient } return nil }", Metadata: map[string]any{"source": "billing/charge.go"}},
	}); err != nil {
		t.Fatalf("BuildPassages: %v", err)
	}

	s := NewServer(Config{
		IndexDir:          idxDir,
		EmbeddingProvider: "none",
		CleanToolNames:    true,
	})
	t.Cleanup(s.Close)
	s.rootMu.Lock()
	s.workspaceRoot = srcDir
	s.rootMu.Unlock()
	mgr, err := s.blockMem.get()
	if err != nil {
		t.Fatalf("blockMem.get: %v", err)
	}
	scope := memory.DetectRepoScopeAt(srcDir)
	if _, err := mgr.RecordFailureScoped(scope, "", memory.Failure{
		Command: "go test ./billing",
		Error:   "ErrNilClient panic",
		Fix:     "Always guard client != nil before calling Charge",
	}); err != nil {
		t.Fatalf("RecordFailureScoped: %v", err)
	}

	req := mcp.GetPromptRequest{}
	req.Params.Name = "bug-hunter"
	req.Params.Arguments = map[string]string{
		"error_description": "ErrNilClient panic",
	}
	res, err := s.handleBugHunterPrompt(context.Background(), req)
	if err != nil {
		t.Fatalf("handleBugHunterPrompt without index: %v", err)
	}
	txt := res.Messages[0].Content.(mcp.TextContent).Text
	if !strings.Contains(txt, "Always guard client != nil") {
		t.Errorf("expected failure memory fix in bug-hunter prompt:\n%s", txt)
	}
	if !strings.Contains(txt, "gleann_memory_failure_add") {
		t.Errorf("expected tool-guided instruction in bug-hunter prompt:\n%s", txt)
	}
}

func TestMemoryForgetAcceptsQueryAndIDAliases(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", home)

	s := NewServer(Config{IndexDir: t.TempDir(), EmbeddingProvider: "mock"})
	t.Cleanup(s.Close)
	mgr, err := s.blockMem.get()
	if err != nil {
		t.Fatalf("blockMem.get: %v", err)
	}
	b1, err := mgr.AddNote(memory.TierLong, "alias-query", "unique forget query fact alpha")
	if err != nil {
		t.Fatalf("AddNote 1: %v", err)
	}
	b2, err := mgr.AddNote(memory.TierLong, "alias-id", "unique forget id fact beta")
	if err != nil {
		t.Fatalf("AddNote 2: %v", err)
	}

	req1 := mcp.CallToolRequest{}
	req1.Params.Arguments = map[string]any{"query": "forget query fact alpha"}
	r1, err := s.handleMemoryForget(context.Background(), req1)
	if err != nil || r1.IsError {
		t.Fatalf("memory_forget with query alias failed: err=%v res=%+v", err, r1)
	}
	_ = b1

	req2 := mcp.CallToolRequest{}
	req2.Params.Arguments = map[string]any{"id": b2.ID}
	r2, err := s.handleMemoryForget(context.Background(), req2)
	if err != nil || r2.IsError {
		t.Fatalf("memory_forget with id alias failed: err=%v res=%+v", err, r2)
	}
}
