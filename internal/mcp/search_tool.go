package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/gleann"
)

// --- Search Tool ---

func (s *Server) buildSearchTool() mcp.Tool {
	searchDesc := "Hybrid semantic + lexical search across indexed code, documents and user-curated indexes (notes, ADRs, decision logs, histories), including the text gleann extracted from PDFs, scanned pages, DOCX/PPTX/XLSX files and audio/video recordings (OCR, speech-to-text), which grep cannot see. Pass index=\"<name>\" or index=\"@<tag>\" to target a specific index listed in the server instructions. PREFER this over grep/ripgrep for conceptual, behavioral or cross-file questions (\"how does auth work\", \"where are failed charges retried\", \"what did the call say about the budget\", \"which contract mentions the notice period\"): it matches meaning, spans files and returns ranked passages with Source: paths. Use grep only for exact literal/regex occurrences. Returns ranked passages with source paths; follow with gleann_def for a symbol, gleann_graph_neighbors/gleann_impact for callers, or gleann_read (mode=signatures|map|task) for the full file."
	if s.isToolEnabled("gleann_search_ids") && s.isToolEnabled("gleann_fetch") {
		searchDesc += " For large indexes use gleann_search_ids -> gleann_fetch to keep tokens low."
	}
	return mcp.Tool{
		Name:        "gleann_search",
		Description: searchDesc,
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to search, or a tag collection starting with '@' (e.g. '@work') to search across all indexes with that tag. Auto-resolves from GLEANN_INDEX or the workspace directory if omitted.",
				},
				"query": map[string]interface{}{
					"type":        "string",
					"description": "The search query, question, or context to find related material for. Write it in the language of the indexed text, for source code usually English, whatever language the user writes in. Words about time ('latest', 'last month') are not understood: express them with order, date_from and date_to and leave them out of the query. May be \"\" with order, to list documents by date.",
				},
				"top_k": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum number of results to return (default 5).",
				},
				"filters": map[string]interface{}{
					"type":        "array",
					"description": "Optional list of metadata filters to narrow down the search. Example: [{'field': 'ext', 'operator': 'eq', 'value': '.go'}, {'field': 'type', 'operator': 'in', 'value': ['function', 'class']}]",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"field":    map[string]interface{}{"type": "string", "description": "The metadata field to filter on (e.g. ext, type, source)"},
							"operator": map[string]interface{}{"type": "string", "description": "Operator (eq, ne, gt, gte, lt, lte, in, nin, contains, startswith, endswith, exists)"},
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
					"description": "If true, enrich results with graph context (callers/callees from the AST-based code graph).",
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
				"one_per_file": map[string]interface{}{
					"type":        "boolean",
					"description": "If true, return at most one result per source file (retrieval widens first so the surviving hits stay relevant). Useful for 'which files mention X' questions. Default is false.",
				},
				"rerank": map[string]interface{}{
					"type":        "boolean",
					"description": "If true, re-score candidates using a cross-encoder reranker for higher precision.",
				},
				"expand": map[string]interface{}{
					"type":        "boolean",
					"description": "If true, an LLM first sketches code that would answer the query and the search uses it too (HyDE). Much better for natural-language 'how/where is X done' questions (benchmark question MRR 0.49 -> 0.63 with a 9B model); adds 1-3 s. A query in another language than the index is translated instead. Ignored for identifier queries.",
				},
				"focus": map[string]interface{}{
					"type":        "boolean",
					"description": "If true, each result shows only its most query-relevant lines (about a quarter of the passage, chosen by occlusion with the embedding model) instead of the head of the passage. Uses ~4x fewer tokens; adds ~70 ms per result.",
				},
				"max_tokens": map[string]interface{}{
					"type":        "integer",
					"description": "Optional strict token budget for the response (minimum 32). When exceeded, subsequent results degrade to locators (citations only) and extra results are dropped to guarantee context limit.",
				},
			},
			Required: []string{"query"},
		},
	}
}

// The properties of a tool that searches by date.
var (
	dateFromProperty = map[string]interface{}{
		"type":        "string",
		"description": "Only documents dated from this time on: a year, a month, a day or a minute (2026, 2026-11, 2026-11-03, 2026-11-03T09:30). The date of a document is the one stated for it (when a mail was sent, an event starts, an invoice was issued), else the one in its file name, else the one in the properties of a PDF, an Office file, a photo or a recording, else when the file was last written; results show it. For 'last month', 'in 2023' or 'this week' work out the dates yourself.",
	}
	dateToProperty = map[string]interface{}{
		"type":        "string",
		"description": "Only documents dated up to this time, in the same forms; a year or a month includes all of it (date_from 2026-11 with date_to 2026-11 is November).",
	}
	orderProperty = map[string]interface{}{
		"type":        "string",
		"description": "'newest' or 'oldest': return the documents that hold the words of the query by their dates instead of the best match first. Use it for 'the latest internet invoice', 'the last mail from Ayla', 'the first contract', with only the topic in the query ('internet invoice').",
		"enum":        []string{"newest", "oldest"},
	}
)

// dateArgs reads date_from, date_to and order of a tool call.
func dateArgs(args map[string]interface{}) ([]gleann.SearchOption, error) {
	from, _ := args["date_from"].(string)
	to, _ := args["date_to"].(string)
	order, _ := args["order"].(string)
	return gleann.DateOptions(from, to, order)
}

// parseFilters extracts metadata filters from MCP tool arguments and refuses
// malformed ones: a filter that is not an object, has a key other than field,
// operator and value, or lacks a field or a valid operator (the same rule as
// REST). value is optional: exists needs none.
func parseFilters(args map[string]interface{}) ([]gleann.MetadataFilter, string, error) {
	var filters []gleann.MetadataFilter
	logic, _ := args["filter_logic"].(string)
	logic, err := gleann.ParseFilterLogic(logic)
	if err != nil {
		return nil, "", err
	}

	rawVal, present := args["filters"]
	if !present || rawVal == nil {
		return nil, logic, nil
	}
	rawFilters, ok := rawVal.([]interface{})
	if !ok {
		return nil, logic, fmt.Errorf("filters must be an array of {field, operator, value} objects")
	}

	for i, rf := range rawFilters {
		fMap, ok := rf.(map[string]interface{})
		if !ok {
			return nil, logic, fmt.Errorf("filters[%d] must be an object with field, operator and value", i)
		}
		for k := range fMap {
			if k != "field" && k != "operator" && k != "value" {
				return nil, logic, fmt.Errorf("filters[%d]: unknown key %q (keys are field, operator, value)", i, k)
			}
		}
		field, _ := fMap["field"].(string)
		opStr, _ := fMap["operator"].(string)
		filters = append(filters, gleann.MetadataFilter{
			Field:    field,
			Operator: gleann.FilterOperator(opStr),
			Value:    fMap["value"],
		})
	}
	if err := gleann.ValidateMetadataFilters(filters); err != nil {
		return nil, logic, err
	}
	return filters, logic, nil
}

func (s *Server) handleSearch(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	query, _ := args["query"].(string)

	dateOpts, derr := dateArgs(args)
	if derr != nil {
		return mcp.NewToolResultError(derr.Error()), nil
	}
	if query == "" && gleann.OrderOf(dateOpts) == "" {
		return mcp.NewToolResultError("query is required"), nil
	}

	// Auto-resolve index if empty (never implicitly expand to @all across unrelated projects).
	if indexName == "" {
		indexName = s.resolveIndexNameCtx(ctx)
		if indexName == "" {
			return mcp.NewToolResultError("index is required (no matching workspace index found; pass an explicit index name or \"@all\" to search all exposed indexes)"), nil
		}
	}

	topK := 5
	if limit, ok := args["top_k"].(float64); ok {
		topK = int(limit)
	}

	searchOpts := append([]gleann.SearchOption{gleann.WithTopK(topK)}, dateOpts...)
	filters, logic, ferr := parseFilters(args)
	if ferr != nil {
		return mcp.NewToolResultError("invalid filters: " + ferr.Error()), nil
	}
	if len(filters) > 0 {
		searchOpts = append(searchOpts, gleann.WithMetadataFilter(filters...))
		searchOpts = append(searchOpts, gleann.WithFilterLogic(logic))
	}
	if gc, ok := args["graph_context"].(bool); ok && gc {
		searchOpts = append(searchOpts, gleann.WithGraphContext(true))
	}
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
	// A search that reranks, by the tool argument or by the saved setting,
	// reports a reranker that failed or skipped candidates in its output.
	var rerankWarn []string
	searchOpts = append(searchOpts, gleann.WithRerankWarnings(func(m string) { rerankWarn = append(rerankWarn, "rerank: "+m) }))
	if rerank, ok := args["rerank"].(bool); ok && rerank {
		rc := gleann.ResolveRerankerConfig(s.currentConfig(), "")
		searchOpts = append(searchOpts, gleann.WithCustomReranker(gleann.NewReranker(rc)))
	}
	if expand, ok := args["expand"].(bool); ok && expand {
		searchOpts = append(searchOpts, gleann.WithQueryExpander(s.queryExpander()))
	}

	var results []gleann.SearchResult
	var warnings []string // index problems that make the results unreliable

	// Support federated search across tag collections (e.g. index="@work" or "@all")
	if strings.HasPrefix(indexName, "@") {
		tagName := strings.TrimPrefix(indexName, "@")
		var matchingIndexes []gleann.IndexMeta
		var err error
		if tagName == "all" || tagName == "" {
			matchingIndexes, err = gleann.ListIndexes(s.config.IndexDir)
		} else {
			matchingIndexes, err = gleann.ListIndexesByTag(s.config.IndexDir, tagName)
		}
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error listing indexes: %v", err)), nil
		}
		if len(matchingIndexes) == 0 && len(indexadmin.AllowedTags()) == 0 {
			return mcp.NewToolResultText("No indexes found. Create an index first with: gleann index build <name> --docs <dir>"), nil
		}

		var targetNames []string
		for _, idx := range matchingIndexes {
			if docIndexAllowed(ctx, &idx) != nil {
				continue
			}
			targetNames = append(targetNames, idx.Name)
		}

		if len(targetNames) == 0 {
			return mcp.NewToolResultText(fmt.Sprintf("No accessible indexes found with tag %q.", tagName)), nil
		}

		for _, name := range targetNames {
			searcher, release, err := s.acquireSearcherCtx(ctx, name)
			if err != nil {
				continue
			}
			var status gleann.SearchStatus
			res, err := s.search(ctx, name, searcher, query, append(searchOpts[:len(searchOpts):len(searchOpts)], gleann.WithSearchStatus(&status))...)
			// Read after the search: it is this search that tells whether it fell back.
			warnings = append(warnings, searcher.Warnings()...)
			if lw := status.LexicalWarning(); lw != "" {
				warnings = append(warnings, name+": "+lw)
			}
			release()
			if errors.Is(err, gleann.ErrNoDates) {
				warnings = append(warnings, err.Error())
			}
			if err != nil {
				continue
			}
			for _, r := range res {
				if r.Metadata == nil {
					r.Metadata = make(map[string]any)
				}
				r.Metadata["_index"] = name
				results = append(results, r)
			}
		}

		// Ranked together, so that no index dominates by the scale of its scores.
		results = gleann.OrderAcrossIndexes(gleann.OrderOf(searchOpts), gleann.FuseAcrossIndexes(results, len(targetNames), s.currentConfig().SearchConfig.HybridAlpha))
		if len(results) > topK {
			results = results[:topK]
		}
	} else {
		searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
		if err != nil {
			return s.indexBusyError(indexName, err), nil
		}
		defer release()

		var status gleann.SearchStatus
		res, err := s.search(ctx, indexName, searcher, query, append(searchOpts[:len(searchOpts):len(searchOpts)], gleann.WithSearchStatus(&status))...)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Error searching memory: %v", err)), nil
		}
		warnings = searcher.Warnings()
		if lw := status.LexicalWarning(); lw != "" {
			warnings = append(warnings, lw)
		}
		warnings = append(warnings, status.Notices()...)
		results = res
	}

	if len(results) == 0 {
		return mcp.NewToolResultText("No relevant memory fragments found."), nil
	}

	// Apply Context Field Theory (Φ) re-ranking when graph context is requested.
	// Build lightweight signals from graph structure data if available.
	if gc, ok := args["graph_context"].(bool); ok && gc {
		cft := gleann.DefaultContextField()
		signalMap := make(map[string]gleann.ContextSignal, len(results))
		for _, r := range results {
			source, _ := r.Metadata["source"].(string)
			structScore := 0.0
			if gc := r.GraphContext; gc != nil {
				// Measured structural signals of the chunk context: a resolved
				// section locator, a real document breadcrumb, a related
				// explaining section, or neighbour context. This replaces the
				// old coarse symbol-count/10 proxy.
				if gc.SectionContext != nil {
					structScore += 0.5
				}
				if gc.DocumentContext != nil && gc.DocumentContext.Breadcrumb != "" {
					structScore += 0.25
				}
				if len(gc.RelatedSections) > 0 {
					structScore += 0.25
				}
				if len(gc.Symbols) > 0 {
					structScore += 0.25
				}
				if structScore > 1 {
					structScore = 1
				}
			}
			signalMap[source] = gleann.ContextSignal{
				SemanticScore:  float64(r.Score),
				StructureScore: structScore,
			}
		}
		results = cft.EnrichSearchResults(results, signalMap)
	}

	if focus, ok := args["focus"].(bool); ok && focus {
		results = s.focusResults(ctx, indexName, query, results)
	}

	maxTokens := 0
	if mt, ok := args["max_tokens"].(float64); ok && mt > 0 {
		maxTokens = int(mt)
	}

	budgetOpts := gleann.TokenBudgetOptions{
		MaxTokens:    maxTokens,
		IncludeTip:   s.isToolEnabled("gleann_read"),
		ReadToolName: s.toolDisplayName("gleann_read"),
	}
	if indexName != s.resolveIndexNameCtx(ctx) {
		budgetOpts.ReadIndex = indexName
	}
	output, _ := gleann.FormatSearchResultsWithBudget(results, budgetOpts)

	// An agent reading this cannot see the server's log: tell it here when the
	// index is known to be damaged, so it does not trust the results blindly.
	warnings = append(warnings, rerankWarn...)
	if len(warnings) > 0 {
		output = "⚠ " + strings.Join(dedupStrings(warnings), "\n⚠ ") + "\n\n" + output
	}

	// Log to active session if one is running.
	s.sessionLog(ctx, "search", indexName, query, len(results))

	return mcp.NewToolResultText(output), nil
}

// focusResults replaces each result's text with its most query-relevant
// segments (see gleann.ExplainResult). Results that cannot be explained
// (lexical-only index, embedder error) keep their full text.
func (s *Server) focusResults(ctx context.Context, indexName, query string, results []gleann.SearchResult) []gleann.SearchResult {
	out := make([]gleann.SearchResult, len(results))
	for i, r := range results {
		out[i] = r
		name := indexName
		if idx, ok := r.Metadata["_index"].(string); ok && idx != "" {
			name = idx
		}
		searcher, release, err := s.acquireSearcherCtx(ctx, name)
		if err != nil {
			continue
		}
		exp, err := searcher.ExplainResult(ctx, query, r, gleann.ExplainOptions{})
		release()
		if err != nil || len(exp.Segments) < 4 {
			continue
		}
		if snip := exp.Snippet(max(1, len(exp.Segments)/4)); snip != "" {
			out[i].Text = snip
		}
	}
	return out
}
