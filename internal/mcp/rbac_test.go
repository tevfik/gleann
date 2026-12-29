package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

type blockMemStubRuntime struct {
	stubRuntime
	mgr *memory.Manager
}

func (r blockMemStubRuntime) BlockManager() (*memory.Manager, error) { return r.mgr, nil }

func TestHTTPMCPRBACStorageAndMemoryContext(t *testing.T) {
	req := mcp.CallToolRequest{}
	if !toolRequiresAdmin("gleann_storage", req) {
		t.Fatal("gleann_storage must require admin scope to match REST /api/storage")
	}
	if toolRequiresAdmin("memory_context", req) {
		t.Fatal("memory_context must allow query scope to match REST /api/blocks/context")
	}

	idxDir := t.TempDir()
	st, err := memory.OpenStore(filepath.Join(t.TempDir(), "mem.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mgr := memory.NewManager(st)
	if _, err := mgr.Remember("shared host memory fact"); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(Config{
		IndexDir: idxDir,
		Runtime: blockMemStubRuntime{
			stubRuntime: stubRuntime{cfg: gleann.Config{IndexDir: idxDir}},
			mgr:         mgr,
		},
	})
	t.Cleanup(srv.Close)

	if rc := srv.remoteMemoryClient(context.Background()); rc != nil {
		t.Fatal("embedded HTTP MCP server must not probe memory.Remote()")
	}

	qctx := auth.WithScope(context.Background(), auth.ScopeQuery)
	mreq := mcp.CallToolRequest{}
	mreq.Params.Arguments = map[string]any{"scope": "all"}
	res, err := srv.handleMemoryContext(qctx, mreq)
	if err != nil {
		t.Fatalf("handleMemoryContext error: %v", err)
	}
	if res.IsError {
		t.Fatalf("handleMemoryContext returned error for query scope: %+v", res.Content)
	}
}
