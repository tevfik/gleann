package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	mcpsdk "github.com/mark3labs/mcp-go/mcp"
)

func TestHandleRootsListChanged_NoSession(t *testing.T) {
	cfg := Config{
		IndexDir:          t.TempDir(),
		EmbeddingProvider: "mock",
	}
	server := NewServer(cfg)
	defer server.Close()

	notif := mcpsdk.JSONRPCNotification{
		Notification: mcpsdk.Notification{
			Method: mcpsdk.MethodNotificationRootsListChanged,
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

// testRootsSession is a client session that answers roots/list requests.
type testRootsSession struct {
	roots []mcpsdk.Root
	err   error
	ch    chan mcpsdk.JSONRPCNotification
}

func (s *testRootsSession) Initialize()                                            {}
func (s *testRootsSession) Initialized() bool                                      { return true }
func (s *testRootsSession) NotificationChannel() chan<- mcpsdk.JSONRPCNotification { return s.ch }
func (s *testRootsSession) SessionID() string                                      { return "h2-roots" }
func (s *testRootsSession) ListRoots(ctx context.Context, _ mcpsdk.ListRootsRequest) (*mcpsdk.ListRootsResult, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &mcpsdk.ListRootsResult{Roots: s.roots}, nil
}

func TestRootsListChanged_UpdatesWorkspaceHintWithoutClobberingIndexDir(t *testing.T) {
	srv, _ := testLLMServer(t, nil)
	origIndexDir := srv.config.IndexDir
	_, release, err := srv.acquireSearcher("idx")
	if err != nil {
		t.Fatal(err)
	}
	release()

	ws := filepath.Join(t.TempDir(), "my repo")
	slashed := filepath.ToSlash(filepath.Join(filepath.Dir(ws), "my%20repo"))
	prefix := "file://"
	if !strings.HasPrefix(slashed, "/") {
		prefix = "file:///"
	}
	uri := prefix + slashed
	sess := &testRootsSession{
		roots: []mcpsdk.Root{{URI: uri, Name: "ws"}, {URI: "file:///ignored"}},
		ch:    make(chan mcpsdk.JSONRPCNotification, 1),
	}
	ctx := srv.mcpServer.WithContext(context.Background(), sess)

	// Exercise concurrent readers alongside updateRoots under -race.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_ = srv.workspaceDir()
		}
	}()
	srv.updateRoots(ctx)
	wg.Wait()

	if got := srv.workspaceDir(); got != filepath.FromSlash(ws) {
		t.Errorf("workspaceDir() = %q, want %q", got, filepath.FromSlash(ws))
	}
	if srv.config.IndexDir != origIndexDir {
		t.Errorf("IndexDir overwritten: got %q, want %q", srv.config.IndexDir, origIndexDir)
	}
	// Existing index must still be accessible because IndexDir was preserved.
	if _, rel, err := srv.acquireSearcher("idx"); err != nil {
		t.Errorf("index stopped loading after root change: %v", err)
	} else {
		rel()
	}
}

func TestRootsListChanged_NoRootsOrErrorKeepsConfig(t *testing.T) {
	for _, sess := range []*testRootsSession{
		{err: errors.New("client refused")},
		{roots: nil},
	} {
		srv := NewServer(Config{IndexDir: t.TempDir(), EmbeddingProvider: "custom"})
		before := srv.config.IndexDir
		sess.ch = make(chan mcpsdk.JSONRPCNotification, 1)
		srv.updateRoots(srv.mcpServer.WithContext(context.Background(), sess))
		if srv.config.IndexDir != before {
			t.Errorf("IndexDir changed to %q", srv.config.IndexDir)
		}
		srv.rootMu.RLock()
		ws := srv.workspaceRoot
		srv.rootMu.RUnlock()
		if ws != "" {
			t.Errorf("workspaceRoot = %q, want empty", ws)
		}
		srv.Close()
	}
}
