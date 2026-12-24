package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/textenc"
	"github.com/tevfik/gleann/pkg/gleann"
)

func (s *Server) buildDocumentLinksTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_document_links",
		Description: "Query the code graph to find code symbols directly explained, referenced, or linked by a specific Markdown document. Useful for tying notes to implementation.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query",
				},
				"doc_path": map[string]interface{}{
					"type":        "string",
					"description": "The exact document file path (e.g. 'docs/architecture.md')",
				},
			},
			Required: []string{"index", "doc_path"},
		},
	}
}

func (s *Server) handleDocumentLinks(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	docPath, _ := args["doc_path"].(string)

	if indexName == "" || docPath == "" {
		return mcp.NewToolResultError("index and doc_path are required"), nil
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

	// We use the gleann.GraphDB interface to query document explanation links.
	symbols, err := db.DocumentSymbols(docPath)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Error executing graph query: %v", err)), nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Symbols explained by document %s:\n\n", docPath))

	found := false
	for _, sym := range symbols {
		sb.WriteString(fmt.Sprintf("- %s (%s) [File: %s]\n", sym.FQN, sym.Kind, sym.File))
		found = true
	}

	if !found {
		sb.WriteString("No symbols explicitly explained by this document in the graph.\n")
	}

	return mcp.NewToolResultText(sb.String()), nil
}

func (s *Server) buildReadFullDocumentTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_read_full_document",
		Description: "Retrieve the complete text of an indexed document (e.g. markdown docs, architecture notes) using its virtual path. For a PDF, scan, office file or recording it returns the text gleann extracted from it (never the raw bytes); a very long one is cut with a hint to continue with gleann_read mode=lines. For reading source code files, use gleann_read instead — it's faster and supports mode-aware compression.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query",
				},
				"vpath": map[string]interface{}{
					"type":        "string",
					"description": "The virtual or relative document path (e.g. 'docs/architecture.md')",
				},
			},
			Required: []string{"index", "vpath"},
		},
	}
}

func (s *Server) handleReadFullDocument(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	vpath, _ := args["vpath"].(string)

	if indexName == "" || vpath == "" {
		return mcp.NewToolResultError("index and vpath are required"), nil
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err == nil && searcher != nil {
		db := searcher.GraphDB()
		if db != nil {
			if content, err := db.FullDocument(vpath); err == nil && content != "" {
				release()
				return mcp.NewToolResultText(content), nil
			}
		}
		release()
	}

	// Fallback to the file, but only from inside the index's source directory:
	// vpath is client input and must not reach other files. A refused path
	// gets the same answer as a missing one. A binary file (PDF, scan, office
	// file, recording) is served as the text the index extracted from it, and
	// never as raw bytes.
	if meta, mErr := gleann.GetIndexMeta(s.config.IndexDir, indexName); mErr == nil && docIndexAllowed(ctx, meta) == nil {
		refs := locateDocs(vpath, []gleann.IndexMeta{*meta})
		if text, info, ref, blocked, ok := s.indexedDocument(ctx, refs); ok {
			return s.renderDocument(ref.Source, text, info, "full", "", "", 0), nil
		} else if blocked != "" {
			return mcp.NewToolResultError(blocked), nil
		}
		if full, ok := containedSourcePath(meta.SourceDir, vpath); ok && !isBinaryOnDisk(full) {
			if data, err := os.ReadFile(full); err == nil && len(data) > 0 {
				return mcp.NewToolResultText(textenc.Decode(data)), nil
			}
		}
	}

	if err != nil {
		return s.indexBusyError(indexName, err), nil
	}

	return mcp.NewToolResultError(fmt.Sprintf("document %q not found in index %q (or on disk). Do not guess markdown file paths. Use gleann_search to locate relevant passages, or check available documents using gleann_document_toc.", vpath, indexName)), nil
}

// --- Document TOC & Structure Tool ---

func (s *Server) buildDocumentTOCTool() mcp.Tool {
	return mcp.Tool{
		Name:        "gleann_document_toc",
		Description: "Inspect the hierarchical Table of Contents (TOC) and heading outline for an indexed document, or list all indexed documents. Enables AI agents to understand document structure and sections before reading full content.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the index to query",
				},
				"vpath": map[string]interface{}{
					"type":        "string",
					"description": "Virtual or relative document path (e.g. 'docs/architecture.md'). If omitted, lists all indexed documents.",
				},
				"format": map[string]interface{}{
					"type":        "string",
					"description": "Output format: 'outline' (indented markdown hierarchy) or 'json'. Defaults to 'outline'.",
					"enum":        []interface{}{"outline", "json"},
				},
			},
			Required: []string{"index"},
		},
	}
}

func (s *Server) handleDocumentTOC(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return mcp.NewToolResultError("invalid arguments format"), nil
	}

	indexName, _ := args["index"].(string)
	vpath, _ := args["vpath"].(string)
	format, _ := args["format"].(string)
	if format == "" {
		format = "outline"
	}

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
		return mcp.NewToolResultError(fmt.Sprintf("graph database not available for index %q", indexName)), nil
	}

	// 1. If vpath is empty, list all indexed documents
	if vpath == "" {
		docs, err := db.ListDocuments()
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("failed to list documents in %q: %v", indexName, err)), nil
		}
		if format == "json" {
			data, _ := json.MarshalIndent(docs, "", "  ")
			return mcp.NewToolResultText(string(data)), nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "📑 Indexed Documents in %q (%d total):\n\n", indexName, len(docs))
		if len(docs) == 0 {
			sb.WriteString("No documents found in graph index.\n")
		}
		for _, doc := range docs {
			folderInfo := ""
			if doc.Folder != "" {
				folderInfo = fmt.Sprintf(" [folder: %s]", doc.Folder)
			}
			fmt.Fprintf(&sb, "- **%s** (%d headings)%s\n", doc.VPath, doc.TotalNodes, folderInfo)
			if doc.Summary != "" {
				fmt.Fprintf(&sb, "  *Summary:* %s\n", doc.Summary)
			}
		}
		return mcp.NewToolResultText(sb.String()), nil
	}

	// 2. Specific document TOC
	toc, err := db.DocumentTOC(vpath)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("document %q not found in graph index %q: %v", vpath, indexName, err)), nil
	}

	if format == "json" {
		data, _ := json.MarshalIndent(toc, "", "  ")
		return mcp.NewToolResultText(string(data)), nil
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "# Document: %s\n", toc.Title)
	fmt.Fprintf(&sb, "- **Path:** `%s`\n", toc.VPath)
	if toc.Folder != "" {
		fmt.Fprintf(&sb, "- **Folder:** `%s`\n", toc.Folder)
	}
	if toc.Summary != "" {
		fmt.Fprintf(&sb, "- **Summary:** %s\n", toc.Summary)
	}
	fmt.Fprintf(&sb, "- **Total Headings:** %d\n\n", toc.TotalNodes)
	sb.WriteString("## Table of Contents\n\n")

	if len(toc.Headings) == 0 {
		sb.WriteString("*(No headings indexed)*\n")
	} else {
		formatHeadingsOutline(&sb, toc.Headings, 0)
		if hasEnrichedHeadings(toc.Headings) {
			fmt.Fprintf(&sb, "\n*Tip: Read any section directly with `gleann_read(path=%q, section=\"<id>\")`.*\n", toc.VPath)
		}
	}

	return mcp.NewToolResultText(sb.String()), nil
}

func hasEnrichedHeadings(headings []gleann.DocumentHeadingItem) bool {
	for _, h := range headings {
		if h.Summary != "" || h.Tokens > 0 || hasEnrichedHeadings(h.Children) {
			return true
		}
	}
	return false
}

func shortSectionID(id string) string {
	if strings.HasPrefix(id, "doc:") {
		if idx := strings.LastIndexByte(id, ':'); idx >= 0 && idx+1 < len(id) {
			return id[idx+1:]
		}
	}
	return id
}

func formatHeadingsOutline(sb *strings.Builder, headings []gleann.DocumentHeadingItem, indent int) {
	prefix := strings.Repeat("  ", indent)
	for _, h := range headings {
		if h.Summary != "" || h.Tokens > 0 {
			var meta []string
			if sid := shortSectionID(h.ID); sid != "" {
				meta = append(meta, "`"+sid+"`")
			}
			if h.Tokens > 0 {
				meta = append(meta, fmt.Sprintf("~%d tok", h.Tokens))
			}
			line := fmt.Sprintf("%s- [H%d] %s", prefix, h.Level, h.Title)
			if len(meta) > 0 {
				line += " (" + strings.Join(meta, ", ") + ")"
			}
			if h.Summary != "" {
				line += " — " + strings.ReplaceAll(h.Summary, "\n", " ")
			}
			sb.WriteString(line + "\n")
		} else {
			fmt.Fprintf(sb, "%s- [H%d] %s\n", prefix, h.Level, h.Title)
		}
		if len(h.Children) > 0 {
			formatHeadingsOutline(sb, h.Children, indent+1)
		}
	}
}
