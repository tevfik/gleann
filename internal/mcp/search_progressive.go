package mcp

// Progressive Disclosure search tools:
//
//   gleann_search_ids — compact search; returns only IDs + metadata, no full text.
//                       Use this first to find relevant passages cheaply (5-10x fewer tokens).
//
//   gleann_fetch      — hydrate a batch of IDs from a previous gleann_search_ids call.
//                       Returns full passage text for the IDs you actually need.
//
//   gleann_get        — citation lookup: resolve a stable reference "{index}:{id}"
//                       to its full passage text.  References survive as long as the
//                       index is not rebuilt.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ── gleann_search_ids ─────────────────────────────────────────────────────────

func (s *Server) buildSearchIDsTool() mcp.Tool {
	return mcp.Tool{
		Name: "gleann_search_ids",
		Description: "Compact semantic search for the progressive-disclosure workflow — returns " +
			"only passage IDs, scores, and metadata (no full text). Use this instead of " +
			"gleann_search when a large index would flood context: discover relevant passages " +
			"cheaply, then call gleann_fetch with only the IDs you need. Prefer this over grep " +
			"for conceptual/cross-file discovery. 5-10x fewer tokens than gleann_search.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to search",
				},
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Search query",
				},
				"top_k": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of results to return (default 10)",
				},
				"filters": map[string]interface{}{
					"type":        "array",
					"description": "Optional metadata filters (same format as gleann_search)",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"field":    map[string]interface{}{"type": "string"},
							"operator": map[string]interface{}{"type": "string"},
							"value":    map[string]interface{}{},
						},
						"required": []string{"field", "operator", "value"},
					},
				},
				"filter_logic": map[string]interface{}{
					"type": "string",
					"enum": []string{"and", "or"},
				},
				"include_tests": map[string]interface{}{
					"type":        "boolean",
					"description": "If true, includes test files and test functions without score demotion. Default is false (test code is demoted in favor of production code).",
				},
				"kind": map[string]interface{}{
					"type":        "string",
					"description": "Filter by content type: 'code' (source code), 'docs' (documentation and markdown), or 'all'. Default is 'all'.",
					"enum":        []string{"all", "code", "docs"},
				},
				"date_from": dateFromProperty,
				"date_to":   dateToProperty,
				"order":     orderProperty,
				"one_per_file": map[string]interface{}{
					"type":        "boolean",
					"description": "If true, return at most one result per source file (retrieval widens first so the survivors stay relevant). Default is false.",
				},
				"rerank": map[string]interface{}{
					"type":        "boolean",
					"description": "If true, re-score candidates using a cross-encoder reranker for higher precision.",
				},
			},
			Required: []string{"index", "query"},
		},
	}
}

// compactResult is the slim representation returned by gleann_search_ids.
type compactResult struct {
	Ref    string  `json:"ref"` // citation reference: "{index}:{id}"
	ID     int64   `json:"id"`
	Score  float32 `json:"score"`
	Source string  `json:"source,omitempty"`
	Ext    string  `json:"ext,omitempty"`
	Type   string  `json:"type,omitempty"`
	Title  string  `json:"title,omitempty"`
	Date   string  `json:"date,omitempty"`
	Peek   string  `json:"peek"` // first 120 chars of text
}

func (s *Server) handleSearchIDs(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	if indexName == "" {
		indexName = s.resolveIndexNameCtx(ctx)
	}
	query, _ := args["query"].(string)
	topK := 10
	if limit, ok := args["top_k"].(float64); ok {
		topK = int(limit)
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	searchOpts := []gleann.SearchOption{gleann.WithTopK(topK)}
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
	if incTests, ok := args["include_tests"].(bool); ok {
		searchOpts = append(searchOpts, gleann.WithIncludeTests(incTests))
	}
	if kind, ok := args["kind"].(string); ok && kind != "" {
		if err := gleann.ValidateKind(kind); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		searchOpts = append(searchOpts, gleann.WithKind(kind))
	}
	if opf, ok := args["one_per_file"].(bool); ok && opf {
		searchOpts = append(searchOpts, gleann.WithOnePerFile(true))
	}
	if rerank, ok := args["rerank"].(bool); ok && rerank {
		rc := gleann.ResolveRerankerConfig(s.currentConfig(), "")
		searchOpts = append(searchOpts, gleann.WithCustomReranker(gleann.NewReranker(rc)))
	}

	results, err := s.search(ctx, indexName, searcher, query, searchOpts...)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("search error: %v", err)), nil
	}
	if len(results) == 0 {
		return mcp.NewToolResultText("[]"), nil
	}

	compact := make([]compactResult, 0, len(results))
	for _, r := range results {
		cr := compactResult{
			Ref:   fmt.Sprintf("%s:%d", indexName, r.ID),
			ID:    r.ID,
			Score: r.Score,
		}
		if v, ok := r.Metadata["source"].(string); ok {
			cr.Source = v
		}
		if v, ok := r.Metadata["ext"].(string); ok {
			cr.Ext = v
		}
		if v, ok := r.Metadata["type"].(string); ok {
			cr.Type = v
		}
		if v, ok := r.Metadata["title"].(string); ok {
			cr.Title = v
		}
		if v, ok := r.Metadata[gleann.MetaDate].(string); ok {
			cr.Date = v
		}
		// Include a short peek so the LLM can decide without fetching.
		cr.Peek = cutPreview(r.Text, 120)
		compact = append(compact, cr)
	}

	// Log to active session if one is running.
	s.sessionLog(ctx, "search_ids", indexName, query, len(results))

	b, _ := json.MarshalIndent(compact, "", "  ")
	return mcp.NewToolResultText(string(b)), nil
}

// ── gleann_fetch ──────────────────────────────────────────────────────────────

func (s *Server) buildFetchTool() mcp.Tool {
	return mcp.Tool{
		Name: "gleann_fetch",
		Description: "Fetch full passage text for a list of IDs returned by gleann_search_ids. " +
			"Only fetches the passages you actually need, keeping token usage low.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Index name (must match the index used in gleann_search_ids)",
				},
				"ids": map[string]interface{}{
					"type":        "array",
					"description": "List of passage IDs to fetch",
					"items":       map[string]interface{}{"type": "integer"},
				},
			},
			Required: []string{"index", "ids"},
		},
	}
}

func (s *Server) handleFetch(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	rawIDs, ok := args["ids"].([]interface{})
	if !ok || len(rawIDs) == 0 {
		return mcp.NewToolResultError("ids must be a non-empty array of integers"), nil
	}

	ids := make([]int64, 0, len(rawIDs))
	for _, v := range rawIDs {
		switch n := v.(type) {
		case float64:
			ids = append(ids, int64(n))
		case int64:
			ids = append(ids, n)
		}
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	pm := searcher.PassageManager()
	passages, err := pm.GetBatch(ids)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("fetch error: %v", err)), nil
	}
	if len(passages) == 0 {
		return mcp.NewToolResultText("No passages found for the given IDs."), nil
	}

	var sb strings.Builder
	for _, p := range passages {
		source := ""
		if v, ok := p.Metadata["source"]; ok {
			source = fmt.Sprintf(" [%v]", v)
		}
		sb.WriteString(fmt.Sprintf("--- ID:%d%s ---\n%s\n\n", p.ID, source, p.Text))
	}
	return mcp.NewToolResultText(sb.String()), nil
}

// ── gleann_get (citation lookup) ──────────────────────────────────────────────

func (s *Server) buildGetTool() mcp.Tool {
	return mcp.Tool{
		Name: "gleann_get",
		Description: "Resolve a citation reference of the form \"{index}:{id}\" to its full " +
			"passage text.  References are stable as long as the index is not rebuilt.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"ref": map[string]interface{}{
					"type":        "string",
					"description": "Citation reference in the form \"{index}:{id}\", e.g. \"myproject:42\"",
				},
			},
			Required: []string{"ref"},
		},
	}
}

func (s *Server) handleGet(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	ref, _ := args["ref"].(string)
	sep := strings.LastIndex(ref, ":")
	if sep <= 0 {
		return mcp.NewToolResultError("ref must be in the form \"{index}:{id}\""), nil
	}

	indexName := ref[:sep]
	passageID, err := strconv.ParseInt(strings.TrimSpace(ref[sep+1:]), 10, 64)
	if err != nil || passageID < 0 {
		return mcp.NewToolResultError("invalid passage ID in ref: " + ref), nil
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	p, err := searcher.PassageManager().Get(passageID)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("passage not found: %v", err)), nil
	}

	source := ""
	if v, ok := p.Metadata["source"]; ok {
		source = fmt.Sprintf(" [%v]", v)
	}
	return mcp.NewToolResultText(fmt.Sprintf("Ref: %s%s\n\n%s", ref, source, p.Text)), nil
}

// cutPreview cuts s after n letters (runes, not bytes).
func cutPreview(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
