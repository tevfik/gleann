//go:build !windows

package mcp

import (
	"os"
	"testing"
)

// When the index directory cannot be read, a delete cannot tell whether the
// index exists: that is an internal error, not "not found".
func TestIndexDeleteStatErrorIsNotNotFound(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	srv := newUploadMCPServer(t, 0, "")
	uploadTagged(t, srv, "locked")
	dir := srv.config.IndexDir
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	res := callParityTool(t, srv, "gleann_index_delete", map[string]any{"index": "locked"})
	if !res.IsError || res.StructuredContent.(mcpErrorEnvelope).Error.Code == mcpErrNotFound {
		t.Errorf("delete = %#v, want an error other than not_found", res.StructuredContent)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	res = callParityTool(t, srv, "gleann_index_delete", map[string]any{"index": "ghost"})
	if !res.IsError || res.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrNotFound {
		t.Errorf("missing index = %#v, want not_found", res.StructuredContent)
	}
}
