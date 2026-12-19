package indexing

import (
	"testing"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestPluginDocToDeltaChunkParents(t *testing.T) {
	pd := &PluginDoc{SourcePath: "docs/guide.md", Result: &gleann.PluginResult{
		Nodes: []gleann.PluginNode{
			{Type: "Document", Data: map[string]any{"title": "Guide", "vpath": "docs/guide.md"}},
			{Type: "Section", Data: map[string]any{"id": "s1", "heading": "Intro", "level": 1.0, "content": "intro body"}},
			{Type: "Section", Data: map[string]any{"id": "s2", "heading": "Details", "level": 2.0, "content": "detail body"}},
		},
		Edges: []gleann.PluginEdge{{Type: "HAS_SUBSECTION", From: "s1", To: "s2"}},
	}}
	d := pluginDocToDelta(pd)
	parents := make(map[string]string)
	for _, n := range d.Nodes {
		if n.Type == "chunk" {
			parents[n.ID] = n.Parent
		}
	}
	if len(parents) != 2 {
		t.Fatalf("materialised chunks = %v, want 2", parents)
	}
	if parents["s1:chunk"] != "s1" || parents["s2:chunk"] != "s2" {
		t.Fatalf("materialised chunk parents = %v, want each chunk under its heading", parents)
	}

	// Explicit chunk nodes use HAS_CHUNK or metadata pointing at a heading;
	// an unassociated chunk keeps the document parent.
	explicit := &PluginDoc{SourcePath: "docs/explicit.md", Result: &gleann.PluginResult{
		Nodes: []gleann.PluginNode{
			{Type: "Document", Data: map[string]any{"title": "Explicit", "vpath": "docs/explicit.md"}},
			{Type: "Section", Data: map[string]any{"id": "h1", "heading": "One", "level": 1.0}},
			{Type: "Section", Data: map[string]any{"id": "h2", "heading": "Two", "level": 2.0}},
			{Type: "Chunk", Data: map[string]any{"id": "c-edge", "text": "by edge"}},
			{Type: "Chunk", Data: map[string]any{"id": "c-meta", "text": "by meta", "section_id": "h2"}},
			{Type: "Chunk", Data: map[string]any{"id": "c-free", "text": "free"}},
		},
		Edges: []gleann.PluginEdge{
			{Type: "HAS_SUBSECTION", From: "h1", To: "h2"},
			{Type: "HAS_CHUNK", From: "h1", To: "c-edge"},
		},
	}}
	d = pluginDocToDelta(explicit)
	parents = make(map[string]string)
	for _, n := range d.Nodes {
		if n.Type == "chunk" {
			parents[n.ID] = n.Parent
		}
	}
	docID := "doc:docs/explicit.md"
	if parents["c-edge"] != "h1" || parents["c-meta"] != "h2" || parents["c-free"] != docID {
		t.Fatalf("explicit chunk parents = %v, want c-edge->h1, c-meta->h2, c-free->%s", parents, docID)
	}

	// A markdown result without sections still materialises its chunk under
	// the document.
	md := &PluginDoc{SourcePath: "docs/plain.md", Result: &gleann.PluginResult{
		Nodes:    []gleann.PluginNode{{Type: "Document", Data: map[string]any{"title": "Plain", "vpath": "docs/plain.md"}}},
		Markdown: "plain body",
	}}
	d = pluginDocToDelta(md)
	var mdChunk *graphstore.DocNode
	for i := range d.Nodes {
		if d.Nodes[i].Type == "chunk" {
			mdChunk = &d.Nodes[i]
		}
	}
	if mdChunk == nil || mdChunk.ID != "doc:docs/plain.md:c0" || mdChunk.Parent != "doc:docs/plain.md" || mdChunk.Text != "plain body" {
		t.Fatalf("headingless markdown chunk = %+v, want parent doc:docs/plain.md", d.Nodes)
	}
}
