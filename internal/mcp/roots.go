package mcp

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

var (
	activeRoot string
	rootMutex  sync.RWMutex
)

// registerRootsHandler sets up the notification handler for MCP roots changing.
func (s *Server) registerRootsHandler() {
	s.mcpServer.AddNotificationHandler(mcp.MethodNotificationRootsListChanged, s.handleRootsListChanged)
}

func (s *Server) handleRootsListChanged(ctx context.Context, notification mcp.JSONRPCNotification) {
	// The handler runs on the loop that reads the client's messages. Asking
	// for the roots and waiting here blocks that loop: the client's answer is
	// never read, and neither is anything after it. Antigravity sends
	// roots/list_changed before initialize, so gleann never answered its
	// initialize and every agy run waited for it until it was killed.
	go s.updateRoots(context.WithoutCancel(ctx))
}

func (s *Server) updateRoots(ctx context.Context) {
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

	// Assuming the first root is the primary workspace folder
	primaryRoot := res.Roots[0].URI

	// Convert file:///home/user/project to /home/user/project
	primaryRoot = strings.TrimPrefix(primaryRoot, "file://")

	rootMutex.Lock()
	activeRoot = primaryRoot
	// Dynamically update the index directory to point to the .gleann folder inside the workspace root
	s.config.IndexDir = filepath.Join(primaryRoot, ".gleann")
	rootMutex.Unlock()

	log.Printf("Roots changed. Gleann active workspace updated to: %s. IndexDir is now: %s", primaryRoot, s.config.IndexDir)

	// Clear the cached searchers since the index directory has changed
	s.searcherMu.Lock()
	var toClose []*gleann.LeannSearcher
	for k, searcher := range s.searchers {
		if sr := s.retireSearcherLocked(searcher); sr != nil {
			toClose = append(toClose, sr)
		}
		delete(s.searchers, k)
	}
	s.searcherLRU = []string{}
	s.searcherMu.Unlock()
	for _, sr := range toClose {
		sr.Close()
	}
}
