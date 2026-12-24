package mcp

// Session tracking tools:
//
//   gleann_session_start  — begin a named work session; all subsequent
//                           gleann_search_ids / gleann_search / gleann_ask
//                           calls are automatically logged to block memory
//                           under that session's scope.
//
//   gleann_session_end    — end the active session and write a summary block.
//
//   gleann_session_status — show the currently active session and its log count.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/memory"
)

// activeSession records the currently running work session.
type activeSession struct {
	mu        sync.Mutex
	name      string
	startedAt time.Time
	logCount  int
}

// ── sessionLog is called by other MCP handlers ────────────────────────────────

// sessionLog records a search or ask event to block memory if a session is active.
// It is intentionally fire-and-forget (errors are silently dropped) so that
// session tracking never disrupts the primary tool call.
func (s *Server) sessionLog(ctx context.Context, action, index, query string, resultCount int) {
	s.session.mu.Lock()
	name := s.session.name
	if name == "" {
		s.session.mu.Unlock()
		return
	}
	s.session.logCount++
	count := s.session.logCount
	s.session.mu.Unlock()

	content := fmt.Sprintf("[%s] %s on index=%q query=%q → %d results",
		time.Now().Format("15:04:05"), action, index, query, resultCount)

	if rc := s.remoteMemoryClient(ctx); rc != nil {
		_, _ = rc.AddScopedNote(name, memory.TierShort, fmt.Sprintf("log#%d", count), content)
		return
	}

	mgr, err := s.getBlockManager()
	if err != nil {
		return
	}

	_, _ = mgr.AddScopedNote(name, memory.TierShort, fmt.Sprintf("log#%d", count), content)
}

// sessionDenied refuses the session tools to a client pinned to one index: the
// session belongs to the whole server and logs the searches of every client. A
// session name is a memory scope, so GLEANN_TAGS applies to it.
func (s *Server) sessionDenied(ctx context.Context, name string) *mcp.CallToolResult {
	if !clientpin.FromContext(ctx).Empty() {
		return mcp.NewToolResultError("access denied: sessions are shared by all clients of this server and are not available to a client restricted to one index")
	}
	if err := indexadmin.CheckMemoryScope(s.currentConfig().IndexDir, name); err != nil {
		return mcp.NewToolResultError(err.Error())
	}
	return nil
}

// ── gleann_session_start ──────────────────────────────────────────────────────

func (s *Server) buildSessionStartTool() mcp.Tool {
	return mcp.Tool{
		Name: "gleann_session_start",
		Description: "Begin a named work session.  All gleann_search, gleann_search_ids and " +
			"gleann_ask calls made while the session is active are automatically logged to " +
			"gleann's persistent memory so the next session can resume context.  " +
			"Sessions are kept in gleann's memory store and survive server restarts.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Session name, e.g. \"refactor-auth\" or \"debug-oom-crash\"",
				},
			},
			Required: []string{"name"},
		},
	}
}

func (s *Server) handleSessionStart(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}
	name, _ := args["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return mcp.NewToolResultError("name must not be empty"), nil
	}
	if res := s.sessionDenied(ctx, name); res != nil {
		return res, nil
	}

	s.session.mu.Lock()
	prev := s.session.name
	s.session.name = name
	s.session.startedAt = time.Now()
	s.session.logCount = 0
	s.session.mu.Unlock()

	note := fmt.Sprintf("Session started at %s", time.Now().Format(time.RFC3339))
	if rc := s.remoteMemoryClient(ctx); rc != nil {
		_, _ = rc.AddScopedNote(name, memory.TierMedium, "session_start", note)
	} else if mgr, err := s.getBlockManager(); err == nil {
		_, _ = mgr.AddScopedNote(name, memory.TierMedium, "session_start", note)
	}

	msg := fmt.Sprintf("Session %q started. All search/ask calls will be logged.", name)
	if prev != "" && prev != name {
		msg += fmt.Sprintf(" (previous session %q was open and has been replaced)", prev)
	}
	return mcp.NewToolResultText(msg), nil
}

// ── gleann_session_end ────────────────────────────────────────────────────────

func (s *Server) buildSessionEndTool() mcp.Tool {
	return mcp.Tool{
		Name: "gleann_session_end",
		Description: "End the active work session.  Writes a summary block to persistent " +
			"memory with any notes you provide.  Use gleann_session_status to see what " +
			"was logged this session.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"summary": map[string]interface{}{
					"type":        "string",
					"description": "Optional 1-3 sentence summary of what was accomplished",
				},
			},
		},
	}
}

func (s *Server) handleSessionEnd(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if res := s.sessionDenied(ctx, ""); res != nil {
		return res, nil
	}
	s.session.mu.Lock()
	name := s.session.name
	started := s.session.startedAt
	count := s.session.logCount
	s.session.name = ""
	s.session.logCount = 0
	s.session.mu.Unlock()

	if name == "" {
		return mcp.NewToolResultText("No active session."), nil
	}

	args, _ := request.Params.Arguments.(map[string]interface{})
	userSummary, _ := args["summary"].(string)

	dur := time.Since(started).Round(time.Second)
	content := fmt.Sprintf("Session %q ended after %s (%d events logged).", name, dur, count)
	if userSummary != "" {
		content += "\n\nSummary: " + userSummary
	}

	if rc := s.remoteMemoryClient(ctx); rc != nil {
		_, _ = rc.AddScopedNote(name, memory.TierLong, "session_summary", content)
	} else if mgr, err := s.getBlockManager(); err == nil {
		_, _ = mgr.AddScopedNote(name, memory.TierLong, "session_summary", content)
		_ = mgr.EndSession()
	}

	return mcp.NewToolResultText(content), nil
}

// ── gleann_session_status ─────────────────────────────────────────────────────

func (s *Server) buildSessionStatusTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_session_status",
		Description: "Show the currently active session name and how many events have been logged.",
		InputSchema: mcp.ToolInputSchema{Type: "object"},
	}
}

func (s *Server) handleSessionStatus(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if res := s.sessionDenied(ctx, ""); res != nil {
		return res, nil
	}
	s.session.mu.Lock()
	name := s.session.name
	started := s.session.startedAt
	count := s.session.logCount
	s.session.mu.Unlock()

	if name == "" {
		return mcp.NewToolResultText("No active session. Use gleann_session_start to begin one."), nil
	}

	dur := time.Since(started).Round(time.Second)
	return mcp.NewToolResultText(fmt.Sprintf(
		"Active session: %q\nStarted: %s (%s ago)\nEvents logged: %d",
		name, started.Format(time.RFC3339), dur, count,
	)), nil
}
