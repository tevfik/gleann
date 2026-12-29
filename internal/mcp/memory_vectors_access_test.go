package mcp

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// newMemoryVectorsMCPServer has the index "mine" (tag "team") and serves the
// tenant "team".
func newMemoryVectorsMCPServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("GLEANN_MEMORY_DIR", t.TempDir())
	srv := newUploadMCPServer(t, 0, "")
	uploadTagged(t, srv, "mine", "team")
	return srv
}

func uploadTagged(t *testing.T, srv *Server, name string, tags ...string) {
	t.Helper()
	res := callParityTool(t, srv, "gleann_index_file", map[string]any{
		"index": name, "source_name": "a.md", "content_base64": base64.StdEncoding.EncodeToString([]byte("# A\n\nTheir text.\n")),
	})
	if res.IsError {
		t.Fatalf("upload %s: %v", name, res.StructuredContent)
	}
	if err := gleann.UpdateIndexMeta(srv.config.IndexDir, name, func(m *gleann.IndexMeta) { m.Tags = tags }); err != nil {
		t.Fatal(err)
	}
}

// The entities of "mine" are mirrored into the index "mine_memory_vectors".
// When that index carries the tags of another tenant, or its metadata cannot
// be read, the memory tools must refuse before they write anything.
func TestMemoryToolsDoNotReachAnotherTenantsVectorIndex(t *testing.T) {
	inject := map[string]any{"index": "mine", "nodes": []any{map[string]any{"id": "n1", "type": "fact", "content": "confidential plan"}}}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, srv *Server, metaPath string)
	}{
		{"tags of another tenant", func(*testing.T, *Server, string) {}},
		{"unreadable metadata", func(t *testing.T, _ *Server, metaPath string) {
			if err := os.WriteFile(metaPath, []byte("{"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newMemoryVectorsMCPServer(t)
			const mirror = "mine_memory_vectors"
			uploadTagged(t, srv, mirror, "other")
			metaPath := filepath.Join(srv.config.IndexDir, mirror, mirror+".meta.json")
			tc.setup(t, srv, metaPath)
			before, err := os.ReadFile(metaPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("GLEANN_TAGS", "team")

			for tool, args := range map[string]map[string]any{
				"inject": inject,
				"delete": {"index": "mine", "id": "n1"},
			} {
				h := srv.handleInjectKG
				if tool == "delete" {
					h = srv.handleDeleteEntity
				}
				if res := testCall(t, h, args); !res.IsError || !strings.Contains(extractText(res), "access denied") {
					t.Errorf("%s: error=%v %q, want access denied", tool, res.IsError, extractText(res))
				}
			}
			after, err := os.ReadFile(metaPath)
			if err != nil || !bytes.Equal(after, before) {
				t.Errorf("a memory tool changed another tenant's index: %s, %v", after, err)
			}
		})
	}
}

// The mirror index that the server creates itself has no tags and stays usable.
func TestMemoryToolsKeepUsingTheirOwnVectorIndex(t *testing.T) {
	srv := newMemoryVectorsMCPServer(t)
	t.Setenv("GLEANN_TAGS", "team")
	for _, id := range []string{"n1", "n2"} {
		args := map[string]any{"index": "mine", "nodes": []any{map[string]any{"id": id, "type": "fact", "content": "fact " + id}}}
		if res := testCall(t, srv.handleInjectKG, args); res.IsError {
			t.Fatalf("inject %s: %s", id, extractText(res))
		}
	}
	m, err := gleann.GetIndexMeta(srv.config.IndexDir, "mine_memory_vectors")
	if err != nil || m.NumPassages != 2 {
		t.Errorf("mirror index = %+v, %v, want 2 passages", m, err)
	}
}
