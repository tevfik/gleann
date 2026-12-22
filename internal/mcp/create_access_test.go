package mcp

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// createCalls are the two tools that can create the index "x".
func createCalls(t *testing.T) map[string]map[string]any {
	t.Helper()
	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "a.go"), []byte("package a\n\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GLEANN_ALLOWED_ROOTS", docs)
	return map[string]map[string]any{
		"gleann_sync":       {"index": "x", "docs_dir": docs},
		"gleann_index_file": {"index": "x", "source_name": "a.md", "content_base64": base64.StdEncoding.EncodeToString([]byte("# A\n\nOurs.\n"))},
	}
}

// An index whose metadata cannot be read is not a new index: whether the
// client may write it is unknown, so it is refused and stays as it is.
func TestCreatingToolsRefuseAnIndexWithUnreadableMetadata(t *testing.T) {
	for tool, args := range createCalls(t) {
		for _, tags := range []string{"", "team"} {
			t.Run(tool+" GLEANN_TAGS="+tags, func(t *testing.T) {
				srv := newUploadMCPServer(t, 0, "")
				uploadTagged(t, srv, "x", "other")
				metaPath := filepath.Join(srv.config.IndexDir, "x", "x.meta.json")
				if err := os.WriteFile(metaPath, []byte("{"), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Setenv("GLEANN_TAGS", tags)
				res := callParityTool(t, srv, tool, args)
				want := "cannot be read"
				if tags != "" {
					want = "access denied" // the reason is not told
				}
				if !res.IsError || !strings.Contains(extractText(res), want) {
					t.Errorf("error=%v %q, want %q", res.IsError, extractText(res), want)
				}
				if b, err := os.ReadFile(metaPath); err != nil || string(b) != "{" {
					t.Errorf("the index was written: %s, %v", b, err)
				}
			})
		}
	}
}
