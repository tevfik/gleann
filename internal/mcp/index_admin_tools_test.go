package mcp

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

func newUploadMCPServer(t *testing.T, maxBytes int64, inbox string) *Server {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", filepath.Join(home, ".gleann"))
	ollama := newFakeOllamaMCP(t)
	srv := NewServer(Config{
		IndexDir:          t.TempDir(),
		EmbeddingProvider: "ollama",
		EmbeddingModel:    fmt.Sprintf("upload-test-%d", time.Now().UnixNano()),
		OllamaHost:        ollama.URL,
		ToolsProfile:      "full",
		MaxUploadBytes:    maxBytes,
		UploadInboxDir:    inbox,
	})
	t.Cleanup(srv.Close)
	return srv
}

func TestMCPIndexFile_UploadBase64PathAndErrors(t *testing.T) {
	inbox := t.TempDir()
	srv := newUploadMCPServer(t, 1<<20, inbox)
	content := "# Uploaded\n\nMCP upload body text.\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(content))

	res := callParityTool(t, srv, "gleann_index_file", map[string]any{
		"index": "up", "source_name": "notes.md", "content_base64": encoded,
	})
	if res.IsError {
		t.Fatalf("upload failed: %v", res.StructuredContent)
	}
	out, ok := res.StructuredContent.(indexadmin.UploadResult)
	if !ok {
		t.Fatalf("upload structured type = %T", res.StructuredContent)
	}
	if out.Index != "up" || out.Source != "notes.md" || out.Bytes != int64(len(content)) || out.Passages < 1 {
		t.Errorf("upload result = %+v", out)
	}
	meta, err := gleann.GetIndexMeta(srv.config.IndexDir, "up")
	if err != nil || meta.NumPassages < 1 {
		t.Fatalf("created index meta = %+v, %v", meta, err)
	}

	// Non-empty index is refused with a structured already_exists error.
	again := callParityTool(t, srv, "gleann_index_file", map[string]any{
		"index": "up", "source_name": "other.md", "content_base64": encoded,
	})
	if !again.IsError || again.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrAlreadyExists {
		t.Errorf("duplicate upload = %#v", again.StructuredContent)
	}

	// Path form requires the configured inbox and stays inside it.
	if err := os.WriteFile(filepath.Join(inbox, "inbox.md"), []byte("# Inbox\n\nInbox body.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fromPath := callParityTool(t, srv, "gleann_index_file", map[string]any{
		"index": "frompath", "path": filepath.Join(inbox, "inbox.md"),
	})
	if fromPath.IsError {
		t.Fatalf("path upload failed: %v", fromPath.StructuredContent)
	}
	if got := fromPath.StructuredContent.(indexadmin.UploadResult); got.Source != "inbox.md" {
		t.Errorf("path upload source = %q", got.Source)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("# Outside\n\nno"), 0o644); err != nil {
		t.Fatal(err)
	}
	badPath := callParityTool(t, srv, "gleann_index_file", map[string]any{"index": "bad", "path": outside})
	if !badPath.IsError || badPath.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrInvalidArgument {
		t.Errorf("outside path = %#v", badPath.StructuredContent)
	}

	// Malformed base64, both/neither inputs and missing source_name are invalid arguments.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"malformed base64", map[string]any{"index": "x", "source_name": "a.md", "content_base64": "!!!"}},
		{"both inputs", map[string]any{"index": "x", "source_name": "a.md", "content_base64": encoded, "path": filepath.Join(inbox, "inbox.md")}},
		{"neither input", map[string]any{"index": "x", "source_name": "a.md"}},
		{"missing source_name", map[string]any{"index": "x", "content_base64": encoded}},
		{"invalid source_name", map[string]any{"index": "x", "source_name": "..", "content_base64": encoded}},
	} {
		r := callParityTool(t, srv, "gleann_index_file", tc.args)
		if !r.IsError || r.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrInvalidArgument {
			t.Errorf("%s = %#v", tc.name, r.StructuredContent)
		}
	}

	// Size cap is checked before decoding.
	small := newUploadMCPServer(t, 8, "")
	tooBig := callParityTool(t, small, "gleann_index_file", map[string]any{
		"index": "big", "source_name": "big.md", "content_base64": encoded,
	})
	if !tooBig.IsError || tooBig.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrInvalidArgument {
		t.Errorf("oversize upload = %#v", tooBig.StructuredContent)
	}
	if _, err := os.Stat(filepath.Join(small.config.IndexDir, "big")); !os.IsNotExist(err) {
		t.Errorf("oversize upload created an index: %v", err)
	}

	// Empty text yields a structured extract failure and leaves no index.
	emptyB64 := base64.StdEncoding.EncodeToString([]byte(""))
	empty := callParityTool(t, srv, "gleann_index_file", map[string]any{
		"index": "empty", "source_name": "empty.txt", "content_base64": emptyB64,
	})
	if !empty.IsError || empty.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrExtractFailed {
		t.Errorf("empty upload = %#v", empty.StructuredContent)
	}
	if _, err := os.Stat(filepath.Join(srv.config.IndexDir, "empty")); !os.IsNotExist(err) {
		t.Errorf("empty upload left an index: %v", err)
	}
}

func TestMCPIndexDelete_DeleteBusyPrivateAndMissing(t *testing.T) {
	srv := newUploadMCPServer(t, 0, "")
	content := base64.StdEncoding.EncodeToString([]byte("# Delete me\n\nbody text.\n"))
	if res := callParityTool(t, srv, "gleann_index_file", map[string]any{
		"index": "del", "source_name": "del.md", "content_base64": content,
	}); res.IsError {
		t.Fatalf("setup upload: %v", res.StructuredContent)
	}

	// A held index lock maps to structured busy.
	lock, err := store.AcquireLock(filepath.Join(srv.config.IndexDir, "del.lock"))
	if err != nil {
		t.Fatal(err)
	}
	busy := callParityTool(t, srv, "gleann_index_delete", map[string]any{"index": "del"})
	_ = lock.Release()
	if !busy.IsError {
		t.Fatal("delete with held lock succeeded")
	}
	if env, ok := busy.StructuredContent.(mcpErrorEnvelope); !ok || env.Error.Code != mcpErrBusy || env.Error.RetryAfterS == 0 {
		t.Errorf("busy delete = %#v", busy.StructuredContent)
	}
	if _, err := os.Stat(filepath.Join(srv.config.IndexDir, "del")); err != nil {
		t.Fatalf("refused delete removed the index: %v", err)
	}

	res := callParityTool(t, srv, "gleann_index_delete", map[string]any{"index": "del"})
	if res.IsError {
		t.Fatalf("delete failed: %v", res.StructuredContent)
	}
	out := res.StructuredContent.(indexDeletePayload)
	if !out.Deleted || !out.Existed {
		t.Errorf("delete payload = %+v", out)
	}
	if _, err := os.Stat(filepath.Join(srv.config.IndexDir, "del")); !os.IsNotExist(err) {
		t.Errorf("deleted index directory still exists: %v", err)
	}
	missing := callParityTool(t, srv, "gleann_index_delete", map[string]any{"index": "del"})
	if !missing.IsError || missing.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrNotFound {
		t.Errorf("second delete = %#v", missing.StructuredContent)
	}

	// A private index is refused before deletion.
	writeParityIndexMeta(t, srv, "secret", 1)
	if err := gleann.UpdateIndexMeta(srv.config.IndexDir, "secret", func(m *gleann.IndexMeta) {
		off := false
		m.MCPExposed = &off
	}); err != nil {
		t.Fatal(err)
	}
	priv := callParityTool(t, srv, "gleann_index_delete", map[string]any{"index": "secret"})
	if !priv.IsError || priv.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrUnauthorized {
		t.Errorf("private delete = %#v", priv.StructuredContent)
	}
	if !strings.Contains(fmt.Sprint(priv.StructuredContent), "private") {
		t.Errorf("private delete message lacks reason: %#v", priv.StructuredContent)
	}
}
