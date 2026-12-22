package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

// A delete that waits for the index lock checks the access again once it has
// it: by then the index may belong to another tenant.
func TestIndexDeleteRechecksAccessUnderTheLock(t *testing.T) {
	srv := newUploadMCPServer(t, 0, "")
	uploadTagged(t, srv, "x", "team")
	t.Setenv("GLEANN_TAGS", "team")
	unlock, err := indexing.LockIndex(context.Background(), srv.config.IndexDir, "x")
	if err != nil {
		t.Fatal(err)
	}
	res := make(chan *mcp.CallToolResult, 1)
	go func() {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"index": "x"}
		r, _ := srv.handleIndexDelete(context.Background(), req)
		res <- r
	}()
	select {
	case r := <-res:
		t.Fatalf("the delete did not wait for the lock: %#v", r.StructuredContent)
	case <-time.After(500 * time.Millisecond):
	}
	if err := gleann.UpdateIndexMeta(srv.config.IndexDir, "x", func(m *gleann.IndexMeta) { m.Tags = []string{"other"} }); err != nil {
		t.Fatal(err)
	}
	unlock()
	r := <-res
	if !r.IsError || r.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrUnauthorized {
		t.Errorf("delete = %#v, want unauthorized", r.StructuredContent)
	}
	if _, err := gleann.GetIndexMeta(srv.config.IndexDir, "x"); err != nil {
		t.Errorf("another tenant's index was deleted: %v", err)
	}
}
