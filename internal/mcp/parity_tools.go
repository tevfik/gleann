package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/gleann"
)

type indexListPayload struct {
	Indexes []gleann.IndexMeta `json:"indexes"`
	Count   int                `json:"count"`
}

// listIndexesForMCP returns the raw index list and the MCP-visible subset.
// all skips the mcp_exposed filter; GLEANN_TAGS remains an operator boundary
// and is applied in both modes, as is what the client is pinned to.
func (s *Server) listIndexesForMCP(ctx context.Context, all bool) (raw, visible []gleann.IndexMeta, err error) {
	raw, err = gleann.ListIndexes(s.currentConfig().IndexDir)
	if err != nil {
		return nil, nil, err
	}
	allowed, pin := indexadmin.AllowedTags(), clientpin.FromContext(ctx)
	visible = make([]gleann.IndexMeta, 0, len(raw))
	for _, idx := range raw {
		if !all && !idx.IsMCPExposed() {
			continue
		}
		if len(allowed) > 0 && !idx.HasAnyTag(allowed) || !pin.Allows(idx.Name) {
			continue
		}
		visible = append(visible, idx)
	}
	return raw, visible, nil
}

// ── Health & storage ─────────────────────────────────────────────────────

func (s *Server) buildHealthTool() mcp.Tool {
	return mcp.NewTool("gleann_health",
		mcp.WithDescription("Report gleann health, version and capability features. Mirrors GET /health; returns structured health data with a JSON text fallback."),
		withOutputSchema[gleann.HealthInfo](),
	)
}

func (s *Server) handleHealth(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return structuredJSONResult(gleann.BuildHealthInfo(s.version)), nil
}

func (s *Server) buildStorageTool() mcp.Tool {
	return mcp.NewTool("gleann_storage",
		mcp.WithDescription("Report disk usage of the index directory and the gleann data folder. Mirrors GET /api/storage; returns structured storage data."),
		withOutputSchema[gleann.StorageReport](),
	)
}

func (s *Server) handleStorage(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var (
		rep gleann.StorageReport
		err error
	)
	if clientRestricted(ctx) {
		rep, err = indexadmin.VisibleStorage(s.currentConfig().IndexDir, func(m *gleann.IndexMeta) bool { return docIndexAllowed(ctx, m) == nil })
	} else if sr, ok := s.runtime.(StorageReporter); ok {
		rep, err = sr.StorageReport()
	} else {
		rep, err = gleann.MeasureStorageReport(s.currentConfig().IndexDir)
	}
	if err != nil {
		return structuredError(err, "measuring storage"), nil
	}
	return structuredJSONResult(rep), nil
}

// ── Stored passages & sections ───────────────────────────────────────────

type passageListPayload struct {
	Passages []gleann.IndexPassage `json:"passages"`
	Count    int                   `json:"count"`
	Limit    int                   `json:"limit"`
	Offset   int                   `json:"offset"`
}

type sectionListPayload struct {
	Sections []gleann.IndexSection `json:"sections"`
	Count    int                   `json:"count"`
	Limit    int                   `json:"limit"`
	Offset   int                   `json:"offset"`
}

func (s *Server) buildPassagesTool() mcp.Tool {
	return mcp.NewTool("gleann_passages",
		mcp.WithDescription("List stored passages of an index in page order (offset/limit). Mirrors GET /api/indexes/{name}/passages and reads only the record store; returns structured passages with metadata and a JSON text fallback."),
		mcp.WithString("index", mcp.Required(), mcp.Description("Index name")),
		mcp.WithNumber("limit", mcp.Description(fmt.Sprintf("Page size (1..%d, default %d)", gleann.MaxPassageListLimit, gleann.DefaultPassageListLimit))),
		mcp.WithNumber("offset", mcp.Description("Number of passages to skip (default 0)")),
		withOutputSchema[passageListPayload](),
	)
}

func (s *Server) checkIndexForMCP(ctx context.Context, index string) (*gleann.IndexMeta, *mcp.CallToolResult) {
	index = strings.TrimSpace(index)
	if index == "" {
		return nil, newStructuredError(mcpErrInvalidArgument, "index is required", 0)
	}
	if err := gleann.ValidateName(index); err != nil {
		return nil, newStructuredError(mcpErrInvalidArgument, err.Error(), 0)
	}
	meta, err := indexMetaFor(ctx, s.currentConfig().IndexDir, index)
	if errors.Is(err, indexadmin.ErrAccessDenied) {
		return nil, newStructuredError(mcpErrUnauthorized, err.Error(), 0)
	}
	if err != nil {
		what := fmt.Sprintf("index %q", index)
		if errors.Is(err, gleann.ErrIndexNotFound) {
			what = "" // the error names the index
		}
		return nil, structuredError(err, what)
	}
	return meta, nil
}

func (s *Server) handlePassages(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return newStructuredError(mcpErrInvalidArgument, "invalid arguments format", 0), nil
	}
	index, _ := args["index"].(string)
	index = strings.TrimSpace(index)
	if _, errRes := s.checkIndexForMCP(ctx, index); errRes != nil {
		return errRes, nil
	}
	limit, offset, err := parseListingArgs(args)
	if err != nil {
		return newStructuredError(mcpErrInvalidArgument, err.Error(), 0), nil
	}
	passages, err := gleann.ListStoredPassages(ctx, s.currentConfig().IndexDir, index, limit, offset)
	if err != nil {
		return structuredError(err, fmt.Sprintf("listing passages of index %q", index)), nil
	}
	if passages == nil {
		passages = []gleann.IndexPassage{}
	}
	if limit == 0 {
		limit = gleann.DefaultPassageListLimit
	}
	payload := passageListPayload{
		Passages: passages,
		Count:    len(passages),
		Limit:    limit,
		Offset:   offset,
	}
	return structuredJSONResult(payload), nil
}

func (s *Server) buildSectionsTool() mcp.Tool {
	return mcp.NewTool("gleann_sections",
		mcp.WithDescription("List stored section groups of an index in page order (limit/offset). Mirrors GET /api/indexes/{name}/sections; returns structured section metadata with a JSON text fallback."),
		mcp.WithString("index", mcp.Required(), mcp.Description("Index name")),
		mcp.WithNumber("limit", mcp.Description(fmt.Sprintf("Page size (1..%d, default %d)", gleann.MaxPassageListLimit, gleann.DefaultPassageListLimit))),
		mcp.WithNumber("offset", mcp.Description("Number of sections to skip (default 0)")),
		withOutputSchema[sectionListPayload](),
	)
}

func (s *Server) handleSections(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return newStructuredError(mcpErrInvalidArgument, "invalid arguments format", 0), nil
	}
	index, _ := args["index"].(string)
	index = strings.TrimSpace(index)
	if _, errRes := s.checkIndexForMCP(ctx, index); errRes != nil {
		return errRes, nil
	}
	limit, offset, err := parseListingArgs(args)
	if err != nil {
		return newStructuredError(mcpErrInvalidArgument, err.Error(), 0), nil
	}
	sections, err := gleann.ListStoredSections(ctx, s.currentConfig().IndexDir, index, limit, offset)
	if err != nil {
		return structuredError(err, fmt.Sprintf("listing sections of index %q", index)), nil
	}
	if sections == nil {
		sections = []gleann.IndexSection{}
	}
	if limit == 0 {
		limit = gleann.DefaultPassageListLimit
	}
	payload := sectionListPayload{
		Sections: sections,
		Count:    len(sections),
		Limit:    limit,
		Offset:   offset,
	}
	return structuredJSONResult(payload), nil
}
