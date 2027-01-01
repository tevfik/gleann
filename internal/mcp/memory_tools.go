// Package mcp — Memory Engine MCP tool definitions.
//
// These three tools allow autonomous AI agents that speak the Model Context
// Protocol (MCP) to manipulate gleann's generic Knowledge Graph directly,
// bypassing the RAG pipeline entirely.  Useful for:
//
//   - Injecting structured knowledge captured during a chat session.
//   - Linking requirements, code symbols, and concepts in a graph.
//   - Exploring multi-hop relationships (e.g. "which code is affected by req-42?").
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	mcpsdk "github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

// ── Memory service pool ───────────────────────────────────────────────────────

// mcpMemoryPool caches MemoryService instances per index name within an MCP
// server session, backed by the global SQLite memory database (RFC 003 section 3.5).
type mcpMemoryPool struct {
	mu            sync.RWMutex
	services      map[string]gleann.MemoryService
	store         *memory.Store
	dir           string
	syncerFactory func(name string) gleann.VectorSyncer // optional
}

func newMCPMemoryPool(indexDir string) *mcpMemoryPool {
	return &mcpMemoryPool{
		services: make(map[string]gleann.MemoryService),
		dir:      indexDir,
	}
}

// get returns a cached MemoryService for name, opening it lazily on first access.
func (p *mcpMemoryPool) get(name string) (gleann.MemoryService, error) {
	p.mu.RLock()
	svc, ok := p.services[name]
	p.mu.RUnlock()
	if ok {
		return svc, nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if svc, ok := p.services[name]; ok {
		return svc, nil // won the race
	}

	if err := gleann.ValidateName(name); err != nil {
		return nil, err
	}

	if p.store == nil {
		s, err := memory.OpenStore(memory.DefaultStorePath())
		if err != nil {
			return nil, fmt.Errorf("open memory store: %w", err)
		}
		p.store = s
	}

	// Entities of gleann v1.9 live in an old Kùzu store until imported.
	p.store.WarnLegacyKuzuOnce(p.dir, name)

	var syncer gleann.VectorSyncer
	if p.syncerFactory != nil {
		syncer = p.syncerFactory(name)
	}
	entitySvc := p.store.EntityService(name, syncer)
	p.services[name] = entitySvc
	return entitySvc, nil
}

// closeAll releases the memory store handle and clears cached services.
func (p *mcpMemoryPool) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.store != nil {
		_ = p.store.Close()
		p.store = nil
	}
	p.services = make(map[string]gleann.MemoryService)
}

// ── Tool: inject_knowledge_graph ─────────────────────────────────────────────

func (s *Server) buildInjectKGTool() mcpsdk.Tool {
	return mcpsdk.Tool{
		Name: "inject_knowledge_graph",
		Description: "Inject Entity nodes and RELATES_TO edges into gleann's generic " +
			"Knowledge Graph Memory Engine. Entity and relation rows are merged (no duplicate " +
			"rows), but each call archives the previous node versions and re-embeds node " +
			"content in the vector store, so repeating a payload has additional side effects. " +
			"Nodes with non-empty 'content' are also indexed in the HNSW vector store.",
		InputSchema: mcpsdk.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the gleann index / memory store to write into",
				},
				"nodes": map[string]interface{}{
					"type":        "array",
					"description": "List of entity nodes to upsert",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"id":         map[string]interface{}{"type": "string"},
							"type":       map[string]interface{}{"type": "string"},
							"content":    map[string]interface{}{"type": "string"},
							"attributes": map[string]interface{}{"type": "object"},
						},
						"required": []string{"id", "type"},
					},
				},
				"edges": map[string]interface{}{
					"type":        "array",
					"description": "List of directed relationships to upsert",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"from":          map[string]interface{}{"type": "string"},
							"to":            map[string]interface{}{"type": "string"},
							"relation_type": map[string]interface{}{"type": "string"},
							"weight":        map[string]interface{}{"type": "number"},
							"attributes":    map[string]interface{}{"type": "object"},
						},
						"required": []string{"from", "to", "relation_type"},
					},
				},
			},
			Required: []string{"index"},
		},
	}
}

// authorizeMemoryWrite checks the index whose memory store a tool writes and
// the index that mirrors its entities, which the write changes as well.
func (s *Server) authorizeMemoryWrite(ctx context.Context, indexName string) error {
	if err := s.authorizeIndexIfPresent(ctx, indexName); err != nil {
		return err
	}
	return indexadmin.CheckMemoryVectorsAccess(s.currentConfig().IndexDir, indexName)
}

func (s *Server) handleInjectKG(ctx context.Context, req mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcpsdk.NewToolResultError("invalid arguments"), nil
	}

	indexName, _ := args["index"].(string)
	if indexName == "" {
		return mcpsdk.NewToolResultError("index is required"), nil
	}
	if err := s.authorizeMemoryWrite(ctx, indexName); err != nil {
		return mcpsdk.NewToolResultError(err.Error()), nil
	}

	// Decode nodes.
	var nodes []gleann.MemoryGraphNode
	if raw, ok := args["nodes"]; ok && raw != nil {
		b, err := json.Marshal(raw)
		if err != nil {
			return mcpsdk.NewToolResultError("invalid nodes: " + err.Error()), nil
		}
		if err := json.Unmarshal(b, &nodes); err != nil {
			return mcpsdk.NewToolResultError("invalid nodes: " + err.Error()), nil
		}
	}

	// Decode edges.
	var edges []gleann.MemoryGraphEdge
	if raw, ok := args["edges"]; ok && raw != nil {
		b, err := json.Marshal(raw)
		if err != nil {
			return mcpsdk.NewToolResultError("invalid edges: " + err.Error()), nil
		}
		if err := json.Unmarshal(b, &edges); err != nil {
			return mcpsdk.NewToolResultError("invalid edges: " + err.Error()), nil
		}
	}

	svc, err := s.memPool.get(indexName)
	if err != nil {
		return mcpsdk.NewToolResultError(fmt.Sprintf("open memory store %q: %v", indexName, err)), nil
	}

	payload := gleann.GraphInjectionPayload{Nodes: nodes, Edges: edges}
	if err := svc.InjectEntities(ctx, payload); err != nil {
		return mcpsdk.NewToolResultError("inject failed: " + err.Error()), nil
	}

	return mcpsdk.NewToolResultText(fmt.Sprintf(
		"OK — injected %d nodes and %d edges into memory store %q.",
		len(nodes), len(edges), indexName,
	)), nil
}

// ── Tool: delete_graph_entity ─────────────────────────────────────────────────

func (s *Server) buildDeleteEntityTool() mcpsdk.Tool {
	return mcpsdk.Tool{
		Name:        "delete_graph_entity",
		Description: "Remove an Entity node and all of its incident RELATES_TO edges from the Knowledge Graph Memory Engine.",
		InputSchema: mcpsdk.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the gleann index / memory store",
				},
				"id": map[string]interface{}{
					"type":        "string",
					"description": "ID of the entity node to delete",
				},
			},
			Required: []string{"index", "id"},
		},
	}
}

func (s *Server) handleDeleteEntity(ctx context.Context, req mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcpsdk.NewToolResultError("invalid arguments"), nil
	}

	indexName, _ := args["index"].(string)
	entityID, _ := args["id"].(string)
	if indexName == "" || entityID == "" {
		return mcpsdk.NewToolResultError("index and id are required"), nil
	}
	if err := s.authorizeMemoryWrite(ctx, indexName); err != nil {
		return mcpsdk.NewToolResultError(err.Error()), nil
	}

	svc, err := s.memPool.get(indexName)
	if err != nil {
		return mcpsdk.NewToolResultError(fmt.Sprintf("open memory store %q: %v", indexName, err)), nil
	}

	found, _, findErr := svc.Traverse(ctx, entityID, 0)
	if err := svc.DeleteEntity(ctx, entityID); err != nil {
		return mcpsdk.NewToolResultError("delete entity: " + err.Error()), nil
	}
	if findErr == nil && len(found) == 0 {
		return mcpsdk.NewToolResultText(fmt.Sprintf("memory store %q has no entity %q: nothing was deleted", indexName, entityID)), nil
	}

	return mcpsdk.NewToolResultText(fmt.Sprintf("OK — entity %q deleted from memory store %q.", entityID, indexName)), nil
}

// ── Tool: traverse_knowledge_graph ────────────────────────────────────────────

func (s *Server) buildTraverseKGTool() mcpsdk.Tool {
	return mcpsdk.Tool{
		Name: "traverse_knowledge_graph",
		Description: "Walk the Knowledge Graph Memory Engine starting from a given entity and " +
			"return all reachable nodes and the edges connecting them up to the requested depth. " +
			"Use this to explore requirement chains, dependency graphs, or semantic concept clusters. " +
			"Example: 'Which code symbols are linked to requirement req-42?' → start_id=req-42, depth=3.",
		InputSchema: mcpsdk.ToolInputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"index": map[string]interface{}{
					"type":        "string",
					"description": "Name of the gleann index / memory store",
				},
				"start_id": map[string]interface{}{
					"type":        "string",
					"description": "ID of the starting Entity node",
				},
				"depth": map[string]interface{}{
					"type":        "integer",
					"description": "Maximum traversal depth (hops, 1–10, default 2)",
					"default":     2,
					"minimum":     1,
					"maximum":     10,
				},
			},
			Required: []string{"index", "start_id"},
		},
	}
}

func (s *Server) handleTraverseKG(ctx context.Context, req mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcpsdk.NewToolResultError("invalid arguments"), nil
	}

	indexName, _ := args["index"].(string)
	startID, _ := args["start_id"].(string)
	if indexName == "" || startID == "" {
		return mcpsdk.NewToolResultError("index and start_id are required"), nil
	}
	if err := s.authorizeIndexIfPresent(ctx, indexName); err != nil {
		return mcpsdk.NewToolResultError(err.Error()), nil
	}

	depth := 2
	if d, ok := args["depth"].(float64); ok && d >= 1 {
		depth = int(d)
	}

	svc, err := s.memPool.get(indexName)
	if err != nil {
		return mcpsdk.NewToolResultError(fmt.Sprintf("open memory store %q: %v", indexName, err)), nil
	}

	nodes, edges, err := svc.Traverse(ctx, startID, depth)
	if err != nil {
		return mcpsdk.NewToolResultError("traverse: " + err.Error()), nil
	}

	if len(nodes) == 0 { // the start itself is the first node
		return mcpsdk.NewToolResultText(fmt.Sprintf("memory store %q has no entity %q: there is nothing to walk from", indexName, startID)), nil
	}

	// Format output as readable text for agent consumption.
	out := &strings.Builder{}

	fmt.Fprintf(out, "Traversal from %q (depth %d) — %d nodes, %d edges\n\n", startID, depth, len(nodes), len(edges))

	fmt.Fprintln(out, "=== Nodes ===")
	for _, n := range nodes {
		fmt.Fprintf(out, "  [%s] id=%q type=%q", markStart(n.ID, startID), n.ID, n.Type)
		if n.Content != "" {
			fmt.Fprintf(out, " content=%q", cutPreview(n.Content, 120))
		}
		if len(n.Attributes) > 0 {
			b, _ := json.Marshal(n.Attributes)
			fmt.Fprintf(out, " attrs=%s", b)
		}
		fmt.Fprintln(out)
	}

	if len(edges) > 0 {
		fmt.Fprintln(out, "\n=== Edges ===")
		for _, e := range edges {
			fmt.Fprintf(out, "  %q -[%s]-> %q (weight=%.2f)\n", e.From, e.RelationType, e.To, e.Weight)
		}
	}

	return mcpsdk.NewToolResultText(out.String()), nil
}

// markStart returns "*" for the start node and " " for others, to visually
// highlight the traversal origin in the text output.
func markStart(id, startID string) string {
	if id == startID {
		return "*"
	}
	return " "
}
