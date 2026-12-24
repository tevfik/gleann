package mcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

type stubRuntime struct {
	cfg gleann.Config
}

func (r stubRuntime) AcquireSearcher(ctx context.Context, name string) (*gleann.LeannSearcher, func(), error) {
	return nil, func() {}, nil
}
func (r stubRuntime) InvalidateIndex(name string)        {}
func (r stubRuntime) Config() gleann.Config              { return r.cfg }
func (r stubRuntime) Embedder() gleann.EmbeddingComputer { return nil }

func TestHTTPRuntimeIgnoresClientRootsAndWorkspaceDir(t *testing.T) {
	idxDir := t.TempDir()
	secretDir := t.TempDir()
	secretFile := filepath.Join(secretDir, "admin.token")
	if err := os.WriteFile(secretFile, []byte("gl_supersecret"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(Config{
		IndexDir: idxDir,
		Runtime:  stubRuntime{cfg: gleann.Config{IndexDir: idxDir}},
	})
	t.Cleanup(srv.Close)

	// Simulate an attacker trying to hijack workspaceRoot directly or via notification.
	srv.rootMu.Lock()
	srv.workspaceRoot = secretDir
	srv.rootMu.Unlock()

	// readRoots must NOT contain secretDir or process cwd in HTTP/embedded mode.
	for _, root := range srv.readRoots(context.Background()) {
		if filepath.Clean(root) == filepath.Clean(secretDir) {
			t.Fatalf("readRoots leaked workspaceRoot %q in HTTP/embedded mode", root)
		}
	}

	// gleann_read must refuse to read admin.token even when workspaceRoot points to secretDir.
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]interface{}{
		"path": secretFile,
		"mode": "full",
	}
	res, err := srv.handleRead(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected gleann_read to reject secretFile in HTTP mode, got: %+v", res.Content)
	}

	// docsDirAllowed must NOT treat client workspaceRoot as allowed when allowed_roots is restrictive.
	allowedRoot := t.TempDir()
	t.Setenv("GLEANN_ALLOWED_ROOTS", allowedRoot)
	if srv.docsDirAllowed(context.Background(), secretDir, nil) {
		t.Fatalf("docsDirAllowed allowed workspaceRoot %q outside GLEANN_ALLOWED_ROOTS in HTTP mode", secretDir)
	}
	if !srv.docsDirAllowed(context.Background(), filepath.Join(allowedRoot, "sub"), nil) {
		t.Fatalf("docsDirAllowed rejected path inside GLEANN_ALLOWED_ROOTS")
	}

	// Calling handleRootsListChanged / updateRoots must be a no-op under HTTP runtime.
	srv.rootMu.Lock()
	srv.workspaceRoot = ""
	srv.rootMu.Unlock()
	srv.handleRootsListChanged(context.Background(), mcp.JSONRPCNotification{})
	srv.updateRoots(context.Background())
	srv.rootMu.RLock()
	got := srv.workspaceRoot
	srv.rootMu.RUnlock()
	if got != "" {
		t.Fatalf("workspaceRoot mutated in HTTP mode: %q", got)
	}
}
