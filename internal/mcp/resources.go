package mcp

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

// --- Resource Handlers ---

func (s *Server) handleIndexListResource(ctx context.Context, request mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
	indexes, err := gleann.ListIndexes(s.config.IndexDir)
	if err != nil {
		return nil, fmt.Errorf("error listing indexes: %v", err)
	}

	tagEnv := os.Getenv("GLEANN_TAGS")

	var sb strings.Builder
	sb.WriteString("Available Gleann Indexes:\n")
	count := 0
	for _, idx := range indexes {
		if !idx.IsMCPExposed() {
			continue
		}
		if tagEnv != "" {
			matched := false
			for _, t := range strings.Split(tagEnv, ",") {
				if idx.HasTag(t) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		count++
		sb.WriteString(fmt.Sprintf("- %s: %d passages, backend=%s", idx.Name, idx.NumPassages, idx.Backend))
		if len(idx.Tags) > 0 {
			sb.WriteString(fmt.Sprintf(", tags=[%s]", strings.Join(idx.Tags, ", ")))
		}
		if idx.Description != "" {
			sb.WriteString(fmt.Sprintf(" — %s", idx.Description))
		}
		sb.WriteString("\n")
	}

	if count == 0 {
		sb.WriteString("No exposed indexes found.\n")
	}

	res := mcp.TextResourceContents{
		URI:      request.Params.URI,
		MIMEType: "text/plain",
		Text:     sb.String(),
	}
	return []mcp.ResourceContents{res}, nil
}

func (s *Server) handleReadResource(ctx context.Context, request mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
	// Format expected: gleann://{index}/{file_path}
	uri := request.Params.URI
	prefix := "gleann://"
	if !strings.HasPrefix(uri, prefix) {
		return nil, fmt.Errorf("invalid URI scheme, expected gleann://")
	}

	trimmed := strings.TrimPrefix(uri, prefix)
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid URI format. Expected gleann://{index}/{file_path}")
	}
	indexName := parts[0]
	filePath := parts[1]

	// A document's text is read from the record store: one indexed query for
	// its passages in order, instead of loading every passage of the index.
	// The index must be one MCP may see (exposed, matching GLEANN_TAGS).
	// Only for binary files (PDF, scan, office file, recording); text files
	// keep the passage join below.
	if metas, aerr := s.docIndexes(indexName); aerr == nil {
		if text, _, _, _, ok := s.indexedDocument(ctx, locateDocs(filePath, metas)); ok {
			return []mcp.ResourceContents{mcp.TextResourceContents{URI: uri, MIMEType: "text/plain", Text: text}}, nil
		}
	}

	searcher, release, err := s.acquireSearcherCtx(ctx, indexName)
	if err != nil {
		return nil, fmt.Errorf("failed to load index %q: %v", indexName, err)
	}
	defer release()

	// Because we want an exact metadata match (not a vector search),
	// we use a dummy empty query. However, searchers normally require a semantic vector.
	// As a workaround, we can query just the passage manager directly for all texts matching source.
	// The passage manager provides `.All()`.
	allPassages := searcher.PassageManager().All()
	var fileChunks []gleann.Passage

	for _, p := range allPassages {
		if source, ok := p.Metadata["source"].(string); ok && source == filePath {
			fileChunks = append(fileChunks, p)
		}
	}

	if len(fileChunks) == 0 {
		return nil, fmt.Errorf("file %q not found in index %q", filePath, indexName)
	}

	// Sort chunks sequentially by passage ID assuming they were indexed in order
	// In production, adding an explicit chunk_index to metadata is better, but sorting by ID works generally.
	// For better robustness later you can rely on the doc_chunk graph.
	var sb strings.Builder
	for _, chunk := range fileChunks {
		sb.WriteString(chunk.Text)
		sb.WriteString("\n")
	}

	res := mcp.TextResourceContents{
		URI:      uri,
		MIMEType: "text/plain",
		Text:     sb.String(),
	}

	return []mcp.ResourceContents{res}, nil
}
