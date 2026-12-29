package mcp

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A preview is cut between letters, not inside one.
func TestPreviewKeepsLettersWhole(t *testing.T) {
	long := "a" + strings.Repeat("ğ", 200)
	if got := cutPreview(long, 120); !utf8.ValidString(got) || got != "a"+strings.Repeat("ğ", 119)+"…" {
		t.Errorf("cutPreview = %q", got)
	}
	if s := strings.Repeat("ğ", 120); cutPreview(s, 120) != s {
		t.Errorf("a text of exactly 120 letters was cut")
	}

	srv := newUploadMCPServer(t, 0, "")
	t.Setenv("GLEANN_MEMORY_DIR", t.TempDir())
	uploadTagged(t, srv, "x")
	if res := testCall(t, srv.handleInjectKG, map[string]any{"index": "x", "nodes": []any{map[string]any{"id": "n1", "type": "fact", "content": long}}}); res.IsError {
		t.Fatal(extractText(res))
	}
	res := testCall(t, srv.handleTraverseKG, map[string]any{"index": "x", "start_id": "n1"})
	if out := extractText(res); res.IsError || !strings.Contains(out, "ğ…") || strings.Contains(out, `\x`) {
		t.Errorf("traverse preview: %s", out)
	}
}
