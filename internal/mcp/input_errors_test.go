package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// Input that cannot be served is answered with the reason, never with an empty
// or unrelated result.
func TestToolInputErrors(t *testing.T) {
	s := newGraphQueryServer(t)
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nfunc F() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	type handler = func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)
	for _, c := range []struct {
		name string
		h    handler
		args map[string]any
		want string
	}{
		{"range past the end", s.handleRead, map[string]any{"path": "a.go", "lines": "90-99"}, "the text has 4 lines"},
		{"malformed range", s.handleRead, map[string]any{"path": "a.go", "lines": "-3"}, "invalid line range"},
		{"unknown mode", s.handleRead, map[string]any{"path": "a.go", "mode": "xyz"}, "unknown read mode"},
		{"missing file", s.handleRead, map[string]any{"path": "b.go"}, "not found"},
		{"negative reference", s.handleGet, map[string]any{"ref": graphToolsIndex + ":-1"}, "invalid passage ID"},
		{"reference with a tail", s.handleGet, map[string]any{"ref": graphToolsIndex + ":1x"}, "invalid passage ID"},
		{"only missing indexes", s.handleSearchMulti, map[string]any{"query": "q", "indexes": "nope,neither"}, `index "neither" not found`},
	} {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = c.args
		res, err := c.h(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError || !strings.Contains(textOf(res), c.want) {
			t.Errorf("%s: error=%v %q, want %q", c.name, res.IsError, textOf(res), c.want)
		}
	}
}
