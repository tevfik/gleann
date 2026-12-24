package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

// promptName strips the "gleann-" prefix when --clean-names is active so
// OpenCode does not render double-prefixed commands like gleann:gleann-bug-hunter.
func (s *Server) promptName(canonical string) string {
	if s.cleanToolNames {
		return strings.TrimPrefix(canonical, "gleann-")
	}
	return canonical
}

// registerPrompts adds the predefined prompt templates to the MCP server.
func (s *Server) registerPrompts() {
	// 1. Deep Refactor Prompt
	s.mcpServer.AddPrompt(mcp.Prompt{
		Name:        s.promptName("gleann-deep-refactor"),
		Description: "Generate a comprehensive refactoring plan for a specific component using Gleann's codebase knowledge and AST graph.",
		Arguments: []mcp.PromptArgument{
			{
				Name:        "index",
				Description: "Name of the Gleann index to search (optional — auto-resolves from the active workspace)",
				Required:    false,
			},
			{
				Name:        "component",
				Description: "The name of the component or module to refactor (e.g. 'chat system', 'embedding cache')",
				Required:    true,
			},
		},
	}, s.handleDeepRefactorPrompt)

	// 2. Bug Hunter Prompt
	s.mcpServer.AddPrompt(mcp.Prompt{
		Name:        s.promptName("gleann-bug-hunter"),
		Description: "Analyze a specific error or bug using Gleann's search, AST call graph, blast radius, and failure memory.",
		Arguments: []mcp.PromptArgument{
			{
				Name:        "index",
				Description: "Name of the Gleann index to search (optional — auto-resolves from the active workspace)",
				Required:    false,
			},
			{
				Name:        "error_description",
				Description: "Description of the error, log output, or stack trace",
				Required:    true,
			},
		},
	}, s.handleBugHunterPrompt)
}

func (s *Server) resolvePromptIndex(ctx context.Context, request mcp.GetPromptRequest) (string, error) {
	if indexName := strings.TrimSpace(request.Params.Arguments["index"]); indexName != "" {
		return indexName, nil
	}
	if resolved := s.resolveIndexNameCtx(ctx); resolved != "" {
		return resolved, nil
	}
	hint := s.listIndexHint()
	if hint != "" {
		return "", fmt.Errorf("index argument is required (%s)", hint)
	}
	return "", fmt.Errorf("index argument is required")
}

// summarizeGraphForResults appends a compact AST caller / blast-radius summary
// for up to maxSymbols unique symbols found in search results. Best-effort:
// returns "" when no graph exists or no symbols match.
func (s *Server) summarizeGraphForResults(indexName string, results []gleann.SearchResult, maxSymbols int) string {
	if s.gPool == nil || maxSymbols <= 0 {
		return ""
	}
	ag, release, err := s.gPool.borrow(indexName)
	if err != nil {
		return ""
	}
	defer release()
	db := ag.DB()
	if db == nil {
		return ""
	}

	seen := make(map[string]bool)
	var b strings.Builder
	count := 0
	for _, r := range results {
		if count >= maxSymbols {
			break
		}
		var fqns []string
		if r.GraphContext != nil {
			for _, sym := range r.GraphContext.Symbols {
				if sym.FQN != "" {
					fqns = append(fqns, sym.FQN)
				}
			}
		}
		if len(fqns) == 0 {
			if fqn, _ := r.Metadata["fqn"].(string); fqn != "" {
				fqns = append(fqns, fqn)
			}
		}
		for _, fqn := range fqns {
			if seen[fqn] || count >= maxSymbols {
				continue
			}
			seen[fqn] = true
			// Resolve short metadata FQNs like "file.go:Func" via SymbolSearch when direct Impact is empty.
			target := fqn
			imp, ierr := db.Impact(target, 3)
			if ierr != nil || (imp != nil && len(imp.DirectCallers) == 0 && len(imp.TestCallers) == 0) {
				name := fqn
				if idx := strings.LastIndexAny(name, ".:/"); idx >= 0 {
					name = name[idx+1:]
				}
				if matches, merr := db.SymbolSearch(name); merr == nil && len(matches) > 0 {
					target = matches[0].FQN
					imp, ierr = db.Impact(target, 3)
				}
			}
			if ierr != nil || imp == nil {
				continue
			}
			if len(imp.DirectCallers) == 0 && len(imp.TestCallers) == 0 && len(imp.AffectedFiles) == 0 {
				continue
			}
			count++
			fmt.Fprintf(&b, "- `%s`: direct callers=%d, transitive=%d, test callers=%d, affected files=%d\n",
				target, len(imp.DirectCallers), len(imp.TransitiveCallers), len(imp.TestCallers), len(imp.AffectedFiles))
			if len(imp.DirectCallers) > 0 {
				limit := len(imp.DirectCallers)
				if limit > 5 {
					limit = 5
				}
				fmt.Fprintf(&b, "  ← callers: %s\n", strings.Join(imp.DirectCallers[:limit], ", "))
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// lookupFailureMemoryContext returns matching repo-scoped failure memory entries
// for an error description, command, or stack trace. Best-effort: returns ""
// when unavailable or empty.
func (s *Server) lookupFailureMemoryContext(errorDesc string) string {
	if s.blockMem == nil || strings.TrimSpace(errorDesc) == "" {
		return ""
	}
	mgr, err := s.blockMem.get()
	if err != nil {
		return ""
	}
	scope := memory.DetectRepoScopeAt(s.workspaceDir())
	if cw, err := mgr.BuildTaskContextFor(scope, errorDesc, nil, nil); err == nil && cw != nil {
		rendered := strings.TrimSpace(cw.Render())
		if rendered != "" && strings.Contains(strings.ToLower(rendered), "failure_memory") {
			if len(rendered) > 1500 {
				rendered = rendered[:1500]
			}
			return rendered
		}
	}
	// Fallback: match error text tokens against recorded failure blocks so
	// error descriptions / stack traces (not only command strings) hit.
	blocks, err := mgr.ListScoped(scope, "")
	if err != nil || len(blocks) == 0 {
		return ""
	}
	qLower := strings.ToLower(errorDesc)
	qWords := strings.Fields(qLower)
	var b strings.Builder
	hits := 0
	for _, blk := range blocks {
		if blk.Label != "failure" && blk.Source != "failure" {
			continue
		}
		hay := strings.ToLower(strings.Join([]string{
			blk.Content,
			blk.Metadata["failure.command"],
			blk.Metadata["failure.error"],
			blk.Metadata["failure.fix"],
			strings.Join(blk.Paths, " "),
		}, " "))
		matched := false
		for _, w := range qWords {
			if len(w) >= 4 && strings.Contains(hay, w) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		hits++
		fmt.Fprintf(&b, "- [failure] %s — %s (fix: %s)\n",
			blk.Metadata["failure.command"],
			blk.Metadata["failure.error"],
			blk.Metadata["failure.fix"])
		if hits >= 5 {
			break
		}
	}
	if hits == 0 {
		return ""
	}
	out := strings.TrimSpace(b.String())
	if len(out) > 1500 {
		out = out[:1500]
	}
	return out
}

func (s *Server) handleDeepRefactorPrompt(ctx context.Context, request mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	component, ok := request.Params.Arguments["component"]
	if !ok || component == "" {
		return nil, fmt.Errorf("component argument is required")
	}
	indexName, err := s.resolvePromptIndex(ctx, request)
	if err != nil {
		return nil, err
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return nil, fmt.Errorf("failed to load index %q: %v", indexName, err)
	}
	defer release()

	// Retrieve context about the component
	query := fmt.Sprintf("architecture and implementation of %s", component)
	results, err := searcher.Search(ctx, query, gleann.WithTopK(10), gleann.WithGraphContext(true))
	if err != nil {
		return nil, fmt.Errorf("failed to search for component: %v", err)
	}

	var contextBuilder strings.Builder
	for _, r := range results {
		source, _ := r.Metadata["source"].(string)
		contextBuilder.WriteString(fmt.Sprintf("\n--- Source: %s ---\n%s\n", source, r.Text))
	}

	graphSection := ""
	if summary := s.summarizeGraphForResults(indexName, results, 5); summary != "" {
		graphSection = "\nAST Call Graph / Blast Radius Summary:\n" + summary + "\n"
	}

	promptText := fmt.Sprintf(`You are an expert Software Architect.
The user wants to refactor the following component: "%s" (index: %q).
%s
Below is the retrieved context from the codebase regarding this component:
%s

Please analyze this context and provide a step-by-step refactoring plan.
Use gleann_impact and gleann_graph_neighbors to verify transitive callers before editing, keep breaking changes explicit, and call gleann_sync after modifying files.
Consider SOLID principles, Clean Code, performance implications, and potential breaking changes.`, component, indexName, graphSection, contextBuilder.String())

	return &mcp.GetPromptResult{
		Description: "Deep Refactor Plan",
		Messages: []mcp.PromptMessage{
			{
				Role: mcp.RoleUser,
				Content: mcp.TextContent{
					Type: "text",
					Text: promptText,
				},
			},
		},
	}, nil
}

func (s *Server) handleBugHunterPrompt(ctx context.Context, request mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	errorDesc, ok := request.Params.Arguments["error_description"]
	if !ok || errorDesc == "" {
		return nil, fmt.Errorf("error_description argument is required")
	}
	indexName, err := s.resolvePromptIndex(ctx, request)
	if err != nil {
		return nil, err
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return nil, fmt.Errorf("failed to load index %q: %v", indexName, err)
	}
	defer release()

	// Retrieve context about the error
	results, err := searcher.Search(ctx, errorDesc, gleann.WithTopK(10), gleann.WithGraphContext(true))
	if err != nil {
		return nil, fmt.Errorf("failed to search for error context: %v", err)
	}

	var contextBuilder strings.Builder
	for _, r := range results {
		source, _ := r.Metadata["source"].(string)
		contextBuilder.WriteString(fmt.Sprintf("\n--- Source: %s ---\n%s\n", source, r.Text))
	}

	extraSections := ""
	if failCtx := s.lookupFailureMemoryContext(errorDesc); failCtx != "" {
		extraSections += "\nRelevant Past Failure Memory:\n" + failCtx + "\n"
	}
	if summary := s.summarizeGraphForResults(indexName, results, 5); summary != "" {
		extraSections += "\nAST Call Graph / Blast Radius Summary:\n" + summary + "\n"
	}

	promptText := fmt.Sprintf(`You are an expert Debugging Assistant.
The user is encountering the following error/bug (index: %q):
"%s"
%s
Below is the retrieved context from the codebase that might be related to this error:
%s

Please investigate actively:
1. Verify exact symbol definitions and callers with gleann_def, gleann_impact, and gleann_read (mode="lines").
2. Identify the root cause and explain why the error occurs.
3. Suggest a minimal, safe code fix (respecting affected callers above).
4. Once verified, record non-obvious root causes via %s so future sessions avoid them.`, indexName, errorDesc, extraSections, contextBuilder.String(), s.toolDisplayName("memory_failure_add"))

	return &mcp.GetPromptResult{
		Description: "Bug Hunter Analysis",
		Messages: []mcp.PromptMessage{
			{
				Role: mcp.RoleUser,
				Content: mcp.TextContent{
					Type: "text",
					Text: promptText,
				},
			},
		},
	}, nil
}
