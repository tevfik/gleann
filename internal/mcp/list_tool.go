package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/gleann"
)

// --- List Tool ---

func (s *Server) buildListTool() mcp.Tool {
	return mcp.NewTool("gleann_list",
		mcp.WithDescription("List available gleann indexes with their metadata (name, backend, model, passage count, tags, description). Returns structured index metadata with a readable text fallback; set all=true to include private/non-exposed indexes."),
		mcp.WithBoolean("all", mcp.Description("Include indexes not exposed to MCP. Operator GLEANN_TAGS filtering still applies. Default false.")),
		withOutputSchema[indexListPayload](),
	)
}

func (s *Server) handleList(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, _ := request.Params.Arguments.(map[string]interface{})
	all := false
	if args != nil {
		if v, ok := args["all"]; ok && v != nil {
			b, ok := v.(bool)
			if !ok {
				return newStructuredError(mcpErrInvalidArgument, "all must be a boolean", 0), nil
			}
			all = b
		}
	}
	raw, indexes, err := s.listIndexesForMCP(ctx, all)
	if err != nil {
		return structuredError(err, "Error listing indexes"), nil
	}
	payload := indexListPayload{Indexes: indexes, Count: len(indexes)}
	if indexes == nil {
		payload.Indexes = []gleann.IndexMeta{}
	}
	if len(raw) == 0 && len(indexadmin.AllowedTags()) == 0 {
		return mcp.NewToolResultStructured(payload, "No indexes found."), nil
	}
	var sb strings.Builder
	for _, idx := range indexes {
		tagStr := ""
		if len(idx.Tags) > 0 {
			tagStr = fmt.Sprintf(", tags=[%s]", strings.Join(idx.Tags, ", "))
		}
		descStr := ""
		if idx.Description != "" {
			descStr = fmt.Sprintf(" - %s", idx.Description)
		}
		sb.WriteString(fmt.Sprintf("- %s: %d passages, backend=%s, model=%s%s%s\n", idx.Name, idx.NumPassages, idx.Backend, idx.EmbeddingModel, tagStr, descStr))
	}
	if sb.Len() == 0 {
		return mcp.NewToolResultStructured(payload, "No accessible indexes found for MCP."), nil
	}
	return mcp.NewToolResultStructured(payload, sb.String()), nil
}
