package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

func (s *Server) buildSearchMultiTool() mcp.Tool {
	return mcp.NewTool("gleann_search_multi",
		mcp.WithDescription("Search across multiple Gleann indexes simultaneously. Returns merged results sorted by score, each tagged with the source index."),
		mcp.WithString("query",
			mcp.Required(),
			mcp.Description("Search query text"),
		),
		mcp.WithString("indexes",
			mcp.Description("Comma-separated index names to search. Omit to search all available indexes."),
		),
		mcp.WithNumber("top_k",
			mcp.Description("Maximum number of results to return (default: 10)"),
		),
		mcp.WithBoolean("include_tests",
			mcp.Description("If true, includes test files and test functions without score demotion. Default is false."),
		),
		mcp.WithString("kind",
			mcp.Description("Filter by content type: 'code' (source code), 'docs' (documentation and markdown), or 'all'. Default is 'all'."),
		),
		mcp.WithBoolean("one_per_file",
			mcp.Description("If true, return at most one result per source file (retrieval widens first so the survivors stay relevant). Default is false."),
		),
		mcp.WithNumber("max_tokens",
			mcp.Description("Optional strict token budget for the response (minimum 32). When exceeded, subsequent results degrade to locators (citations only) and extra results are dropped to guarantee context limit."),
		),
	)
}

func (s *Server) handleSearchMulti(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	query, _ := args["query"].(string)
	if query == "" {
		return mcp.NewToolResultError("query is required"), nil
	}

	var names []string
	if indexes, ok := args["indexes"].(string); ok && indexes != "" {
		for _, name := range strings.Split(indexes, ",") {
			name = strings.TrimSpace(name)
			if name != "" {
				names = append(names, name)
			}
		}
	}

	var opts []gleann.SearchOption
	if topK, ok := args["top_k"].(float64); ok && topK > 0 {
		opts = append(opts, gleann.WithTopK(int(topK)))
	}
	if incTests, ok := args["include_tests"].(bool); ok {
		opts = append(opts, gleann.WithIncludeTests(incTests))
	}
	if kind, ok := args["kind"].(string); ok && kind != "" {
		opts = append(opts, gleann.WithKind(kind))
	}
	if opf, ok := args["one_per_file"].(bool); ok && opf {
		opts = append(opts, gleann.WithOnePerFile(true))
	}

	results, err := gleann.SearchMultiple(ctx, s.currentConfig(), s.currentEmbedder(), names, query, opts...)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("multi-search failed: %v", err)), nil
	}

	if len(results) == 0 {
		return mcp.NewToolResultText("No results found across indexes."), nil
	}

	maxTokens := 0
	if mt, ok := args["max_tokens"].(float64); ok && mt > 0 {
		maxTokens = int(mt)
	}

	if maxTokens > 0 {
		searchResults := make([]gleann.SearchResult, len(results))
		for i, r := range results {
			sr := r.SearchResult
			if sr.Metadata == nil {
				sr.Metadata = make(map[string]any)
			}
			sr.Metadata["_index"] = r.Index
			searchResults[i] = sr
		}
		output, _ := gleann.FormatSearchResultsWithBudget(searchResults, gleann.TokenBudgetOptions{
			MaxTokens:  maxTokens,
			IncludeTip: true,
		})
		return mcp.NewToolResultText(output), nil
	}

	var sb strings.Builder
	for i, r := range results {
		text := r.Text
		if len(text) > 300 {
			text = text[:300] + "..."
		}
		source, _ := r.Metadata["source"].(string)
		fmt.Fprintf(&sb, "[%d] (index: %s, score: %.4f", i+1, r.Index, r.Score)
		if source != "" {
			fmt.Fprintf(&sb, ", file: %s", source)
		}
		fmt.Fprintf(&sb, ")\n%s\n\n", text)
	}

	return mcp.NewToolResultText(sb.String()), nil
}
