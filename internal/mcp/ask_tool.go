package mcp

import (
	"context"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

// --- Ask Tool ---

func (s *Server) buildAskTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_ask",
		Description: "Ask a question about indexed data using RAG (Retrieval-Augmented Generation). Retrieves relevant context and generates an answer.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query",
				},
				"question": map[string]interface{}{
					"type":        "string",
					"description": "Question to ask the LLM based on context.",
				},
				"filters": map[string]interface{}{
					"type":        "array",
					"description": "Optional list of metadata filters to narrow down the retrieved context. Example: [{'field': 'ext', 'operator': 'eq', 'value': '.go'}]",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"field":    map[string]interface{}{"type": "string", "description": "The metadata field to filter on"},
							"operator": map[string]interface{}{"type": "string", "description": "Operator (eq, ne, gt, lt, in, contains, etc.)"},
							"value":    map[string]interface{}{"description": "The value to filter against"},
						},
						"required": []string{"field", "operator", "value"},
					},
				},
				"filter_logic": map[string]interface{}{
					"type":        "string",
					"description": "Logic to combine filters ('and' or 'or'). Default is 'and'.",
					"enum":        []string{"and", "or"},
				},
				"date_from": dateFromProperty,
				"date_to":   dateToProperty,
				"order":     orderProperty,
				"graph_context": map[string]interface{}{
					"type":        "boolean",
					"description": "When true, enrich each result with graph-derived context: symbols in the same file and their caller/callee relationships. Requires a graph index to exist.",
				}},
			Required: []string{"index", "question"},
		},
	}
}

func (s *Server) handleAsk(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	question, _ := args["question"].(string)

	if indexName == "" || question == "" {
		return mcp.NewToolResultError("index and question are required"), nil
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	chat := gleann.NewChat(searcher, s.chatConfig())
	chat.ShareSearcher(s.borrow(indexName))

	var searchOpts []gleann.SearchOption
	filters, logic, ferr := parseFilters(args)
	if ferr != nil {
		return mcp.NewToolResultError("invalid filters: " + ferr.Error()), nil
	}
	if len(filters) > 0 {
		searchOpts = append(searchOpts, gleann.WithMetadataFilter(filters...))
		searchOpts = append(searchOpts, gleann.WithFilterLogic(logic))
	}
	dateOpts, derr := dateArgs(args)
	if derr != nil {
		return mcp.NewToolResultError(derr.Error()), nil
	}
	searchOpts = append(searchOpts, dateOpts...)
	if gc, ok := args["graph_context"].(bool); ok && gc {
		searchOpts = append(searchOpts, gleann.WithGraphContext(true))
	}

	answer, err := chat.Ask(ctx, question, searchOpts...)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Error asking question: %v", err)), nil
	}

	// Log to active session if one is running.
	s.sessionLog(ctx, "ask", indexName, question, 1)

	return mcp.NewToolResultText(answer), nil
}
