package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestHandleRootsListChanged_NoSession(t *testing.T) {
	cfg := Config{
		IndexDir:          t.TempDir(),
		EmbeddingProvider: "mock",
	}
	server := NewServer(cfg)
	defer server.Close()

	notif := mcp.JSONRPCNotification{
		Notification: mcp.Notification{
			Method: mcp.MethodNotificationRootsListChanged,
		},
	}

	server.updateRoots(context.Background())
	_ = notif

	server.rootMu.RLock()
	currentRoot := server.workspaceRoot
	server.rootMu.RUnlock()

	if currentRoot != "" {
		t.Errorf("Expected workspaceRoot to remain empty on failure, got %s", currentRoot)
	}
}

func TestRootsDirectoryTransformation(t *testing.T) {
	got := parseFileURI("file:///home/user/workspace/my%20project")
	want := filepath.FromSlash("/home/user/workspace/my project")
	if got != want {
		t.Errorf("parseFileURI = %q, want %q", got, want)
	}
}
