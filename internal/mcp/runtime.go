package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

// Runtime lets an embedding host (the REST server) supply the shared searcher
// cache, configuration and invalidation path instead of the standalone MCP
// process cache.
type Runtime interface {
	AcquireSearcher(ctx context.Context, name string) (*gleann.LeannSearcher, func(), error)
	InvalidateIndex(name string)
	Config() gleann.Config
	Embedder() gleann.EmbeddingComputer
}

// DeleteHookRuntime is optionally implemented by a Runtime to stop watches and
// mark an index as deleting during gleann_index_delete.
type DeleteHookRuntime interface {
	StopWatch(ctx context.Context, name string) (func(), error)
	MarkDeleting(name string) func()
}

// ToolLimiter is optionally implemented by a Runtime to apply per-tool
// request deadlines aligned with the host server's REST route limits.
type ToolLimiter interface {
	ToolTimeout(toolName string) time.Duration
}

// PromptRuntime is optionally implemented by a Runtime so gleann_retrieve returns the
// text that the host server's proxy puts before the passages of a question.
type PromptRuntime interface {
	ContextIntro(question string) string
}

// IndexDeleter is optionally implemented by a Runtime so gleann_index_delete
// executes the host server's full deletion lifecycle (watch stop, deleting
// marker, hooks, cache invalidation, metrics, and webhooks).
type IndexDeleter interface {
	DeleteIndex(ctx context.Context, name string) (existed bool, err error)
}

// StorageReporter is optionally implemented by a Runtime so gleann_storage
// reuses the host server's cached data-usage measurement.
type StorageReporter interface {
	StorageReport() (gleann.StorageReport, error)
}

// BlockMemoryRuntime is optionally implemented by a Runtime so embedded MCP
// memory/session tools share the host server's memory manager directly instead
// of looping back over HTTP via memory.Remote().
type BlockMemoryRuntime interface {
	BlockManager() (*memory.Manager, error)
}

// limitTool enforces the Runtime's per-tool timeout when configured, mapping
// context.DeadlineExceeded to a structured "timeout" MCP error envelope.
func (s *Server) limitTool(name string, handler mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		tl, ok := s.runtime.(ToolLimiter)
		if !ok {
			return handler(ctx, req)
		}
		d := tl.ToolTimeout(name)
		if d <= 0 {
			return handler(ctx, req)
		}
		tctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		res, err := handler(tctx, req)
		if errors.Is(tctx.Err(), context.DeadlineExceeded) && (err != nil || res == nil || res.IsError) {
			return newStructuredError(mcpErrTimeout, fmt.Sprintf("tool %s timed out after %s", s.toolDisplayName(name), d), 0), nil
		}
		if err != nil && errors.Is(err, context.DeadlineExceeded) {
			return newStructuredError(mcpErrTimeout, fmt.Sprintf("tool %s timed out after %s", s.toolDisplayName(name), d), 0), nil
		}
		return res, err
	}
}

// HTTPHandler returns a Streamable HTTP transport handler for this MCP server.
// It must be mounted behind the host's security middleware, which owns the two
// checks mcp-go would otherwise repeat with rules of its own: the body limit
// (GLEANN_MAX_BODY_BYTES; mcp-go's 4 MiB default would refuse uploads through
// gleann_index_file) and the Host allow-list (GLEANN_ALLOWED_HOSTS; mcp-go
// would refuse an allowed host name that a local proxy passes on).
func (s *Server) HTTPHandler() http.Handler {
	return mcpserver.NewStreamableHTTPServer(s.mcpServer,
		mcpserver.WithEndpointPath("/mcp"),
		mcpserver.WithMaxRequestBodyBytes(0),
		mcpserver.WithDisableLocalhostProtection(true),
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			// What the request is pinned to holds for every tool, prompt
			// and resource it calls.
			ctx = clientpin.NewContext(ctx, clientpin.FromRequest(r))
			return s.isolateSessionlessRequest(ctx)
		}),
	)
}

// sessionlessRequest gives a request without a protocol-level session an ID of
// its own. It keeps the subscription filter, which subscriptions/listen needs.
type sessionlessRequest struct {
	mcpserver.SessionWithSubscriptionFilter
	id string
}

func (r sessionlessRequest) SessionID() string { return r.id }

// isolateSessionlessRequest keeps the requests of different HTTP clients apart.
// Protocol version 2026-07-28 has no sessions, and mcp-go finds the request a
// notifications/cancelled names by session and request ID: with an empty
// session ID, one client could cancel the call of another (also with a
// query-scope token) by naming its small integer ID. Clients of that version
// cancel an HTTP request by closing its response, which still works.
func (s *Server) isolateSessionlessRequest(ctx context.Context) context.Context {
	session, ok := mcpserver.ClientSessionFromContext(ctx).(mcpserver.SessionWithSubscriptionFilter)
	if !ok || session.SessionID() != "" {
		return ctx
	}
	return s.mcpServer.WithContext(ctx, sessionlessRequest{session, uuid.NewString()})
}

// CancelInFlight cancels lifetime-bound work (in-flight uploads, background
// index builds) without closing the server's pools. A host calls it before
// draining HTTP requests on shutdown so blocked requests return promptly.
func (s *Server) CancelInFlight() {
	s.lifetime()
	s.lifeCancel()
}

func toolRequiresAdmin(name string, req mcp.CallToolRequest) bool {
	if name == "gleann_storage" {
		return true
	}
	if name == "memory_context" {
		return false
	}
	if name == "gleann_list" {
		if args, ok := req.Params.Arguments.(map[string]any); ok {
			if all, ok := args["all"].(bool); ok && all {
				return true
			}
		}
	}
	if ann, ok := toolAnnotations[name]; ok && ann.ReadOnlyHint != nil && !*ann.ReadOnlyHint {
		return true
	}
	return false
}

// authorizeTool enforces the verified HTTP auth scope when the request carries
// one. Stdio/local calls carry no scope and keep their local-process trust.
func (s *Server) authorizeTool(name string, handler mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if scope, ok := auth.ScopeFromContext(ctx); ok && scope != auth.ScopeAdmin {
			if toolRequiresAdmin(name, req) {
				return newStructuredError(mcpErrUnauthorized, fmt.Sprintf("tool %s requires an admin token", s.toolDisplayName(name)), 0), nil
			}
		}
		return handler(ctx, req)
	}
}
