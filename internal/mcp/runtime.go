package mcp

import (
	"context"
	"fmt"
	"net/http"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/pkg/gleann"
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

// HTTPHandler returns a Streamable HTTP transport handler for this MCP server.
// It can be mounted on the REST server's mux behind the normal security
// middleware.
func (s *Server) HTTPHandler() http.Handler {
	return mcpserver.NewStreamableHTTPServer(s.mcpServer, mcpserver.WithEndpointPath("/mcp"))
}

// CancelInFlight cancels lifetime-bound work (in-flight uploads, background
// index builds) without closing the server's pools. A host calls it before
// draining HTTP requests on shutdown so blocked requests return promptly.
func (s *Server) CancelInFlight() {
	s.lifetime()
	s.lifeCancel()
}

func toolRequiresAdmin(name string, req mcp.CallToolRequest) bool {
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
				return newStructuredError(mcpErrUnauthorized, fmt.Sprintf("tool %s requires an admin token", name), 0), nil
			}
		}
		return handler(ctx, req)
	}
}
