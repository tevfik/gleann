package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

// --- Graph Tools ---

func (s *Server) buildGraphNeighborsTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_graph_neighbors",
		Description: "Find caller/callee relationships for a code symbol in the AST graph. PREFER this over grep \"symbol(\" to find call sites or dependencies: graph edges are language-aware and span files without matching comments or strings. Input a fully-qualified name (e.g. 'MyClass::method') or partial name. Returns who calls this symbol and what it calls. Use gleann_def or gleann_search first to discover the exact FQN, then gleann_impact for transitive blast radius.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query. Auto-resolves from GLEANN_INDEX or the workspace directory if omitted.",
				},
				"node_fqn": map[string]interface{}{
					"type":        "string",
					"description": "The Fully Qualified Name of the symbol to query (e.g. 'pkg.MyStruct.MyMethod')",
				},
			},
			Required: []string{"node_fqn"},
		},
	}
}

func (s *Server) handleGraphNeighbors(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	nodeFqn, _ := args["node_fqn"].(string)
	if nodeFqn == "" {
		nodeFqn, _ = args["symbol"].(string)
	}

	if indexName == "" {
		indexName = s.resolveIndexName()
	}
	if indexName == "" || nodeFqn == "" {
		return mcp.NewToolResultError("index and node_fqn are required"), nil
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	db := searcher.GraphDB()
	if db == nil {
		return mcp.NewToolResultError(fmt.Sprintf("Graph database not found or not initialized for index %q", indexName)), nil
	}

	callees, err := db.Callees(nodeFqn)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Error querying callees: %v", err)), nil
	}

	callers, err := db.Callers(nodeFqn)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Error querying callers: %v", err)), nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Graph Neighbors for %s:\n\n", nodeFqn))

	const maxNeighbors = 25
	var prodCallers, testCallers []gleann.Callee
	for _, c := range callers {
		if c.IsTest {
			testCallers = append(testCallers, c)
		} else {
			prodCallers = append(prodCallers, c)
		}
	}

	sb.WriteString(fmt.Sprintf("=== Callers (%d production, %d test) ===\n", len(prodCallers), len(testCallers)))
	if len(prodCallers) == 0 {
		sb.WriteString("No production callers found.\n")
	} else {
		for i, c := range prodCallers {
			if i >= maxNeighbors {
				sb.WriteString(fmt.Sprintf("... and %d more production callers\n", len(prodCallers)-maxNeighbors))
				break
			}
			loc := ""
			if c.File != "" {
				if c.Line > 0 {
					loc = fmt.Sprintf(" [%s:%d]", c.File, c.Line)
				} else {
					loc = fmt.Sprintf(" [%s]", c.File)
				}
			}
			sb.WriteString(fmt.Sprintf("- %s (%s)%s\n", c.FQN, c.Kind, loc))
		}
	}
	if len(testCallers) > 0 {
		sb.WriteString(fmt.Sprintf("\nTest Callers (%d total):\n", len(testCallers)))
		for i, c := range testCallers {
			if i >= 10 {
				sb.WriteString(fmt.Sprintf("... and %d more test callers\n", len(testCallers)-10))
				break
			}
			loc := ""
			if c.File != "" {
				if c.Line > 0 {
					loc = fmt.Sprintf(" [%s:%d]", c.File, c.Line)
				} else {
					loc = fmt.Sprintf(" [%s]", c.File)
				}
			}
			sb.WriteString(fmt.Sprintf("  [test] %s (%s)%s\n", c.FQN, c.Kind, loc))
		}
	}

	sb.WriteString(fmt.Sprintf("\n=== Callees (Symbols this node calls - %d total) ===\n", len(callees)))
	if len(callees) == 0 {
		sb.WriteString("None found.\n")
	} else {
		for i, c := range callees {
			if i >= maxNeighbors {
				sb.WriteString(fmt.Sprintf("... and %d more callees\n", len(callees)-maxNeighbors))
				break
			}
			loc := ""
			if c.File != "" {
				if c.Line > 0 {
					loc = fmt.Sprintf(" [%s:%d]", c.File, c.Line)
				} else {
					loc = fmt.Sprintf(" [%s]", c.File)
				}
			}
			sb.WriteString(fmt.Sprintf("- %s (%s)%s\n", c.FQN, c.Kind, loc))
		}
	}

	if len(callers) == 0 && len(callees) == 0 {
		if matches, err := db.SymbolSearch(nodeFqn); err == nil && len(matches) > 0 {
			sb.WriteString("\nTip: No direct relationships found for this exact name. Did you mean one of these symbols?\n")
			limit := len(matches)
			if limit > 5 {
				limit = 5
			}
			for _, m := range matches[:limit] {
				sb.WriteString(fmt.Sprintf("  - %s (%s)\n", m.FQN, m.Kind))
			}
		}
	}

	if notice := indexing.NonGoSymbolNotice(nodeFqn, db, gleann.DirectionBoth); notice != "" {
		sb.WriteString(fmt.Sprintf("\n%s\n", notice))
	}

	return mcp.NewToolResultText(sb.String()), nil
}

// --- Impact Analysis Tool ---

func (s *Server) buildImpactTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_impact",
		Description: "Analyze the blast radius of changing a code symbol. PREFER this over grepping every reference: it walks transitive callers in the AST graph and ranks affected files (core files first, submodules last). Returns direct callers, transitive callers (BFS), the test callers that exercise the symbol (listed separately and never counted in the blast radius), and affected files. Use gleann_def or gleann_search first to find the exact symbol FQN, then gleann_graph_neighbors for one-hop detail.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query. Auto-resolves from GLEANN_INDEX or the workspace directory if omitted.",
				},
				"symbol": map[string]interface{}{
					"type":        "string",
					"description": "The Fully Qualified Name of the symbol to analyze (e.g. 'pkg.MyStruct.MyMethod')",
				},
				"max_depth": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum traversal depth for transitive callers (default 5, max 10)",
				},
			},
			Required: []string{"symbol"},
		},
	}
}

func (s *Server) handleImpact(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	symbol, _ := args["symbol"].(string)
	maxDepth := 5
	if d, ok := args["max_depth"].(float64); ok && d > 0 {
		maxDepth = int(d)
	}

	if indexName == "" {
		indexName = s.resolveIndexName()
	}
	if indexName == "" || symbol == "" {
		return mcp.NewToolResultError("index and symbol are required"), nil
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	db := searcher.GraphDB()
	if db == nil {
		return mcp.NewToolResultError(fmt.Sprintf("Graph database not found or not initialized for index %q", indexName)), nil
	}

	impact, err := db.Impact(symbol, maxDepth)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Impact analysis failed: %v", err)), nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Impact Analysis for %s (depth: %d):\n\n", symbol, impact.Depth))

	const maxItems = 20

	sb.WriteString(fmt.Sprintf("=== Direct Callers (%d total) ===\n", len(impact.DirectCallers)))
	if len(impact.DirectCallers) == 0 {
		sb.WriteString("None found.\n")
	} else {
		for i, c := range impact.DirectCallers {
			if i >= maxItems {
				sb.WriteString(fmt.Sprintf("... and %d more direct callers\n", len(impact.DirectCallers)-maxItems))
				break
			}
			sb.WriteString(fmt.Sprintf("- %s\n", c))
		}
	}

	sb.WriteString(fmt.Sprintf("\n=== Transitive Callers (%d total) ===\n", len(impact.TransitiveCallers)))
	if len(impact.TransitiveCallers) == 0 {
		sb.WriteString("None found.\n")
	} else {
		for i, c := range impact.TransitiveCallers {
			if i >= maxItems {
				sb.WriteString(fmt.Sprintf("... and %d more transitive callers\n", len(impact.TransitiveCallers)-maxItems))
				break
			}
			sb.WriteString(fmt.Sprintf("- %s\n", c))
		}
	}

	// Test callers are reported but never counted in the blast radius below:
	// changing the symbol breaks its tests, not the shipped call graph.
	sb.WriteString(fmt.Sprintf("\n=== Test Callers (%d total) ===\n", len(impact.TestCallers)))
	if len(impact.TestCallers) == 0 {
		sb.WriteString("None found.\n")
	} else {
		for i, c := range impact.TestCallers {
			if i >= maxItems {
				sb.WriteString(fmt.Sprintf("... and %d more test callers\n", len(impact.TestCallers)-maxItems))
				break
			}
			sb.WriteString(fmt.Sprintf("- %s\n", c))
		}
	}

	// Partition affected files so core project files appear before noise/submodule files
	var cleanFiles, noiseFiles []string
	for _, f := range impact.AffectedFiles {
		if isNoisePath(f) {
			noiseFiles = append(noiseFiles, f)
		} else {
			cleanFiles = append(cleanFiles, f)
		}
	}
	orderedFiles := append(cleanFiles, noiseFiles...)

	sb.WriteString(fmt.Sprintf("\n=== Affected Files (%d total: %d core, %d submodules/tests) ===\n",
		len(impact.AffectedFiles), len(cleanFiles), len(noiseFiles)))
	if len(orderedFiles) == 0 {
		sb.WriteString("None found.\n")
	} else {
		for i, f := range orderedFiles {
			if i >= maxItems {
				sb.WriteString(fmt.Sprintf("... and %d more affected files\n", len(orderedFiles)-maxItems))
				break
			}
			sb.WriteString(fmt.Sprintf("- %s\n", f))
		}
	}

	// Blast radius = production callers; the test callers listed above are
	// deliberately not part of it.
	total := len(impact.DirectCallers) + len(impact.TransitiveCallers)
	sb.WriteString(fmt.Sprintf("\nTotal blast radius: %d affected symbols across %d files\n", total, len(impact.AffectedFiles)))

	if notice := indexing.NonGoSymbolNotice(symbol, db, gleann.DirectionCallers); notice != "" {
		sb.WriteString(fmt.Sprintf("\n%s\n", notice))
	}

	if total == 0 && len(impact.TestCallers) == 0 {
		if matches, err := db.SymbolSearch(symbol); err == nil && len(matches) > 0 {
			sb.WriteString("\nTip: No callers found for this exact name. Did you mean one of these symbols in the graph?\n")
			limit := len(matches)
			if limit > 5 {
				limit = 5
			}
			for _, m := range matches[:limit] {
				sb.WriteString(fmt.Sprintf("  - %s (%s)\n", m.FQN, m.Kind))
			}
		}
	}

	return mcp.NewToolResultText(sb.String()), nil
}

// --- Graph Stats Tool ---

func (s *Server) buildGraphStatsTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_graph_stats",
		Description: "Code graph statistics for an index: file count, symbol count, edge counts by type, and the health record (which graph extractor wrote it, exact or syntactic Go resolution and why, tree-sitter, when, dirty files, edges by confidence) with a rebuild hint when the graph is older.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query",
				},
			},
			Required: []string{"index"},
		},
	}
}

func (s *Server) handleGraphStats(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	if indexName == "" {
		return mcp.NewToolResultError("index is required"), nil
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	db := searcher.GraphDB()
	if db == nil {
		return mcp.NewToolResultError(fmt.Sprintf("Graph database not available for index %q", indexName)), nil
	}

	stats, err := db.Stats()
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed to get graph stats: %v", err)), nil
	}
	// Stats() stays counters-only (v1.22 M1), so this health-aware tool fetches
	// the record explicitly through the SQLite view's GraphHealth method.
	var health *graphstore.GraphHealth
	if hq, ok := db.(interface {
		GraphHealth() (*graphstore.GraphHealth, error)
	}); ok {
		if h, err := hq.GraphHealth(); err == nil {
			health = h
		}
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Graph Statistics — %s\n\n", indexName))
	sb.WriteString(fmt.Sprintf("  Files:           %d\n", stats.Files))
	sb.WriteString(fmt.Sprintf("  Symbols:         %d\n", stats.Symbols))
	sb.WriteString(fmt.Sprintf("  Call edges:      %d\n", stats.CallEdges))
	sb.WriteString(fmt.Sprintf("  Declare edges:   %d\n", stats.DeclareEdges))
	sb.WriteString(fmt.Sprintf("  Implements edges: %d\n", stats.ImplementsEdges))
	// Graph health (T3): how the graph was built, and the rebuild command when
	// the stored graph extractor is older than this binary.
	if lines := graphstore.HealthLines(health); len(lines) > 0 {
		sb.WriteString("\n  Graph health:\n")
		for _, line := range lines {
			sb.WriteString("    " + line + "\n")
		}
	}
	if hint := graphstore.VersionDriftHint(indexName, health); hint != "" {
		sb.WriteString("    ⚠️  " + hint + "\n")
	}

	return mcp.NewToolResultText(sb.String()), nil
}

// --- Symbols In File Tool ---

func (s *Server) buildSymbolsInFileTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_symbols_in_file",
		Description: "List all symbols (functions, methods, types) defined in a specific source file. Useful for understanding file contents without reading the full source.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query",
				},
				"file_path": map[string]interface{}{
					"type":        "string",
					"description": "Path to the source file (relative to project root)",
				},
			},
			Required: []string{"index", "file_path"},
		},
	}
}

func (s *Server) handleSymbolsInFile(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	filePath, _ := args["file_path"].(string)

	if indexName == "" || filePath == "" {
		return mcp.NewToolResultError("index and file_path are required"), nil
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}
	defer release()

	db := searcher.GraphDB()
	if db == nil {
		return mcp.NewToolResultError(fmt.Sprintf("Graph database not available for index %q", indexName)), nil
	}

	symbols, err := db.SymbolsInFile(filePath)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Error querying symbols: %v", err)), nil
	}

	if len(symbols) == 0 {
		return mcp.NewToolResultText(fmt.Sprintf("No symbols found in file %q (index: %s)", filePath, indexName)), nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Symbols in %s (%d found):\n\n", filePath, len(symbols)))
	for _, sym := range symbols {
		sb.WriteString(fmt.Sprintf("  [%s] %s\n", sym.Kind, sym.FQN))
	}

	return mcp.NewToolResultText(sb.String()), nil
}
