package mcp

import (
	"context"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// registerRootsHandler sets up the notification handler for MCP roots changing.
func (s *Server) registerRootsHandler() {
	s.mcpServer.AddNotificationHandler(mcp.MethodNotificationRootsListChanged, s.handleRootsListChanged)
}

func (s *Server) handleRootsListChanged(ctx context.Context, notification mcp.JSONRPCNotification) {
	// In HTTP/embedded mode (s.runtime != nil), ignore client-supplied roots so
	// remote callers cannot mutate server-wide workspaceRoot or escape allowed roots.
	if s.runtime != nil {
		return
	}
	// The handler runs on the loop that reads the client's messages. Asking
	// for the roots and waiting here blocks that loop: the client's answer is
	// never read, and neither is anything after it. Antigravity sends
	// roots/list_changed before initialize, so gleann never answered its
	// initialize and every agy run waited for it until it was killed.
	go s.updateRoots(context.WithoutCancel(ctx))
}

// parseFileURI converts a file:// URI into a local filesystem path, properly
// unescaping percent-encoded characters and stripping the extra leading slash on
// Windows drive paths (file:///C:/repo -> C:/repo).
func parseFileURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimPrefix(raw, "file://")
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return raw
	}
	p := u.Path
	if unesc, err := url.PathUnescape(p); err == nil {
		p = unesc
	}
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

// workspaceDir returns the client-reported workspace root if set, otherwise
// the current working directory.
func (s *Server) workspaceDir() string {
	s.rootMu.RLock()
	root := s.workspaceRoot
	s.rootMu.RUnlock()
	if root != "" {
		return root
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return cwd
}

func (s *Server) updateRoots(ctx context.Context) {
	if s.runtime != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req := mcp.ListRootsRequest{}
	res, err := s.mcpServer.RequestRoots(ctx, req)
	if err != nil {
		log.Printf("Failed to request roots from client: %v", err)
		return
	}

	if res == nil || len(res.Roots) == 0 {
		log.Println("No roots provided by client.")
		return
	}

	// Never overwrite s.config.IndexDir: gleann stores indexes in
	// $GLEANN_INDEX_DIR or <configDir>/indexes, not <workspace>/.gleann.
	// Store the workspace root as a hint for index/path resolution only.
	primaryRoot := parseFileURI(res.Roots[0].URI)
	if primaryRoot == "" {
		return
	}

	s.rootMu.Lock()
	s.workspaceRoot = primaryRoot
	s.rootMu.Unlock()

	log.Printf("Roots changed. Gleann active workspace hint updated to: %s", primaryRoot)
}
