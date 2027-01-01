package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/textcut"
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
		mcp.WithString("date_from", mcp.Description(dateFromProperty["description"].(string))),
		mcp.WithString("date_to", mcp.Description(dateToProperty["description"].(string))),
		mcp.WithString("order", mcp.Description(orderProperty["description"].(string)), mcp.Enum("newest", "oldest")),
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

	topK := 10
	if tk, ok := args["top_k"].(float64); ok && tk > 0 {
		topK = int(tk)
	}
	opts := []gleann.SearchOption{gleann.WithTopK(topK)}
	if incTests, ok := args["include_tests"].(bool); ok {
		opts = append(opts, gleann.WithIncludeTests(incTests))
	}
	if kind, ok := args["kind"].(string); ok && kind != "" {
		if err := gleann.ValidateKind(kind); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		opts = append(opts, gleann.WithKind(kind))
	}
	if opf, ok := args["one_per_file"].(bool); ok && opf {
		opts = append(opts, gleann.WithOnePerFile(true))
	}
	dateOpts, derr := dateArgs(args)
	if derr != nil {
		return mcp.NewToolResultError(derr.Error()), nil
	}
	opts = append(opts, dateOpts...)

	if len(names) == 0 {
		all, err := gleann.ListIndexes(s.currentConfig().IndexDir)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("multi-search failed: %v", err)), nil
		}
		for i := range all {
			if docIndexAllowed(ctx, &all[i]) == nil {
				names = append(names, all[i].Name)
			}
		}
	}

	var results []gleann.MultiSearchResult
	// An index that cannot be searched is named in the answer: leaving it out
	// silently reads as "nothing about this in there".
	var failed []string
	skip := func(name string, err error) {
		if errors.Is(err, gleann.ErrIndexNotFound) {
			failed = append(failed, err.Error())
			return
		}
		failed = append(failed, fmt.Sprintf("index %q: %v", name, err))
	}
	for _, name := range names {
		searcher, release, err := s.acquireSearcherCtx(ctx, name)
		if err != nil {
			skip(name, err)
			continue
		}
		res, err := s.search(ctx, name, searcher, query, opts...)
		release()
		if err != nil {
			skip(name, err)
			continue
		}
		for _, r := range res {
			results = append(results, gleann.MultiSearchResult{Index: name, SearchResult: r})
		}
	}
	results = gleann.MergeMultiSearchCopies(gleann.RankMultiSearch(gleann.OrderOf(opts), results, len(names), s.currentConfig().SearchConfig.HybridAlpha))
	if len(results) > topK {
		results = results[:topK]
	}

	note := ""
	if len(failed) > 0 {
		note = "\nNot searched: " + strings.Join(failed, "; ") + "\n"
	}
	if len(names) > 0 && len(failed) == len(names) {
		return mcp.NewToolResultError("multi-search failed: " + strings.Join(failed, "; ")), nil
	}
	if len(results) == 0 {
		return mcp.NewToolResultText("No results found across indexes." + note), nil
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
			MaxTokens:    maxTokens,
			IncludeTip:   s.isToolEnabled("gleann_read"),
			ReadToolName: s.toolDisplayName("gleann_read"),
		})
		return mcp.NewToolResultText(output + note), nil
	}

	var sb strings.Builder
	for i, r := range results {
		text := r.Text
		text = textcut.Clip(text, 300)
		source, _ := r.Metadata["source"].(string)
		fmt.Fprintf(&sb, "[%d] (index: %s, score: %s", i+1, r.Index, gleann.FormatScore(r.Score))
		if source != "" {
			fmt.Fprintf(&sb, ", file: %s", source)
		}
		if also := r.CopiesNote(); also != "" {
			text = also + "\n" + text
		}
		fmt.Fprintf(&sb, ")\n%s\n\n", text)
	}

	return mcp.NewToolResultText(sb.String() + note), nil
}
