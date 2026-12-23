package graphstore

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrSectionNotFound is wrapped when a document has no heading/section matching
// a requested id or title.
var ErrSectionNotFound = errors.New("section not found")

// SectionContext is the structural document-graph location of a section
// heading: its breadcrumb from folder through document and ancestor headings,
// heading metadata and the canonical node id.
type SectionContext struct {
	Source        string // slash-form document path (rpath)
	SectionID     string // canonical passage section_id when known
	NodeID        string // doc_nodes heading node id
	Title         string // heading name
	Summary       string // heading summary
	Level         int
	StartChar     int64
	EndChar       int64
	SectionPath   string // heading titles, root to leaf, " > " separated
	Breadcrumb    string // folder > document > headings
	FolderName    string
	DocumentName  string
	DocumentRPath string
}

// DocumentSection is one section (heading plus its descendant headings and
// their chunk body text) reconstructed from doc_nodes.
type DocumentSection struct {
	NodeID    string
	ID        string // short section id (e.g. s0.1)
	Title     string
	Level     int
	Summary   string
	StartChar int64
	EndChar   int64
	Text      string
	Tokens    int
}

// sectionNode is the in-memory tree shape of one heading row and the chunks
// parented to it.
type sectionNode struct {
	node      DocNode
	chunks    []DocNode
	children  []*sectionNode
	order     int64
	hasOrder  bool
	shortID   string
	parentIdx string
}

func sectionShortID(id string) string {
	if !strings.HasPrefix(id, "doc:") {
		return id
	}
	if idx := strings.LastIndexByte(id, ':'); idx >= 0 && idx+1 < len(id) {
		return id[idx+1:]
	}
	return id
}

// getDocNode reads one node by primary key. An absent row returns sql.ErrNoRows.
func (g *SQLite) getDocNode(id string) (DocNode, error) {
	return scanDocNode(g.reader.QueryRowContext(readCtx(), `SELECT `+docNodeCols+` FROM doc_nodes WHERE id = ?`, id))
}

// headingByIDs returns the first node id that names a heading or a chunk whose
// parent is a heading. A chunk id resolves to its heading parent so callers
// may pass either a section node id or a chunk node id.
func (g *SQLite) headingByIDs(ids ...string) (DocNode, bool, error) {
	for _, id := range ids {
		if id == "" {
			continue
		}
		n, err := g.getDocNode(id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return DocNode{}, false, err
		}
		switch n.Type {
		case "heading":
			return n, true, nil
		case "chunk":
			if n.Parent == "" {
				continue
			}
			p, pErr := g.getDocNode(n.Parent)
			if pErr == nil && p.Type == "heading" {
				return p, true, nil
			}
			if pErr != nil && !errors.Is(pErr, sql.ErrNoRows) {
				return DocNode{}, false, pErr
			}
		}
	}
	return DocNode{}, false, nil
}

// loadSectionTree loads every heading under doc and the chunks parented to
// those headings. It returns the heading tree and a flat id->node map.
func (g *SQLite) loadSectionTree(doc DocNode) (*sectionNode, map[string]*sectionNode, error) {
	rows, err := g.reader.QueryContext(readCtx(), tocTreeSQL, doc.ID, maxDocTreeDepth)
	if err != nil {
		return nil, nil, fmt.Errorf("loading headings: %w", err)
	}
	byID := make(map[string]*sectionNode)
	var order []*sectionNode
	for rows.Next() {
		var id, parent string
		var name, summary sql.NullString
		var level, startChar, endChar sql.NullInt64
		if err := rows.Scan(&id, &parent, &name, &level, &summary, &startChar, &endChar); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("scanning headings: %w", err)
		}
		n := &sectionNode{
			node: DocNode{
				ID: id, Type: "heading", Parent: parent, Name: name.String,
				Level: int(level.Int64), Summary: summary.String,
				StartChar: startChar.Int64, EndChar: endChar.Int64,
			},
			shortID:   sectionShortID(id),
			parentIdx: parent,
		}
		byID[id] = n
		order = append(order, n)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, fmt.Errorf("reading headings: %w", err)
	}
	rows.Close()

	// Chunks under the document, grouped by their heading parent. Chunk
	// parents not in byID (legacy direct document chunks) are ignored.
	crow, err := g.reader.QueryContext(readCtx(), docChunksCTE+`
SELECT id, parent, text, start_char, end_char FROM doc_nodes
WHERE +type = 'chunk' AND id IN (SELECT id FROM chunks)
ORDER BY start_char, id`, doc.ID, maxDocTreeDepth, doc.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("loading section chunks: %w", err)
	}
	for crow.Next() {
		var id string
		var parent, text sql.NullString
		var startChar, endChar sql.NullInt64
		if err := crow.Scan(&id, &parent, &text, &startChar, &endChar); err != nil {
			crow.Close()
			return nil, nil, fmt.Errorf("scanning section chunks: %w", err)
		}
		if parent.String == "" {
			continue
		}
		if n := byID[parent.String]; n != nil {
			n.chunks = append(n.chunks, DocNode{
				ID: id, Type: "chunk", Parent: parent.String, Text: text.String,
				StartChar: startChar.Int64, EndChar: endChar.Int64,
			})
		}
	}
	if err := crow.Err(); err != nil {
		crow.Close()
		return nil, nil, fmt.Errorf("reading section chunks: %w", err)
	}
	crow.Close()

	for _, n := range order {
		sort.Slice(n.chunks, func(i, j int) bool {
			if n.chunks[i].StartChar != n.chunks[j].StartChar {
				return n.chunks[i].StartChar < n.chunks[j].StartChar
			}
			return n.chunks[i].ID < n.chunks[j].ID
		})
		if p := byID[n.parentIdx]; p != nil {
			p.children = append(p.children, n)
		}
	}

	// Compute a document-order key for every heading (own chunk offset first,
	// then heading start_char, then the earliest descendant key).
	var computeOrder func(n *sectionNode) (int64, bool)
	computeOrder = func(n *sectionNode) (int64, bool) {
		var key int64
		ok := false
		if len(n.chunks) > 0 {
			key, ok = n.chunks[0].StartChar, true
		} else if n.node.StartChar > 0 {
			key, ok = n.node.StartChar, true
		}
		for _, c := range n.children {
			ck, cok := computeOrder(c)
			if cok && (!ok || ck < key) {
				key, ok = ck, true
			}
		}
		n.order, n.hasOrder = key, ok
		return key, ok
	}
	var sortTree func(n *sectionNode)
	sortTree = func(n *sectionNode) {
		sort.SliceStable(n.children, func(i, j int) bool {
			a, b := n.children[i], n.children[j]
			if a.hasOrder != b.hasOrder {
				return a.hasOrder
			}
			if a.hasOrder && a.order != b.order {
				return a.order < b.order
			}
			if a.node.Level != b.node.Level {
				return a.node.Level < b.node.Level
			}
			if a.node.Name != b.node.Name {
				return a.node.Name < b.node.Name
			}
			return a.node.ID < b.node.ID
		})
		for _, c := range n.children {
			sortTree(c)
		}
	}
	for _, n := range order {
		if byID[n.parentIdx] == nil {
			computeOrder(n)
			sortTree(n)
		}
	}
	// Synthetic root keeps a single tree handle for lookup roots.
	root := &sectionNode{node: doc, hasOrder: true}
	for _, n := range order {
		if byID[n.parentIdx] == nil {
			root.children = append(root.children, n)
		}
	}
	sort.SliceStable(root.children, func(i, j int) bool {
		a, b := root.children[i], root.children[j]
		if a.hasOrder != b.hasOrder {
			return a.hasOrder
		}
		if a.hasOrder && a.order != b.order {
			return a.order < b.order
		}
		if a.node.Name != b.node.Name {
			return a.node.Name < b.node.Name
		}
		return a.node.ID < b.node.ID
	})
	return root, byID, nil
}

func (g *SQLite) findSectionNode(doc DocNode, source, ref string, byID map[string]*sectionNode) (*sectionNode, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("section reference is empty")
	}
	shortRef := ref
	if strings.HasPrefix(shortRef, "doc:") {
		if idx := strings.LastIndexByte(shortRef, ':'); idx >= 0 && idx+1 < len(shortRef) {
			shortRef = shortRef[idx+1:]
		}
	}
	// 1. Exact node id or canonical doc:<source>:<id> match.
	if n := byID[ref]; n != nil {
		return n, nil
	}
	for _, cand := range []string{
		"doc:" + source + ":" + ref,
		"doc:" + source + ":" + shortRef,
		doc.ID + ":" + ref,
		doc.ID + ":" + shortRef,
	} {
		if n := byID[cand]; n != nil {
			return n, nil
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		n := byID[id]
		if n.node.ID == ref || n.shortID == ref || n.shortID == shortRef {
			return n, nil
		}
	}
	// 2. Exact case-insensitive title (first in id order, like
	// ExtractMarkdownSection), then unambiguous substring title.
	for _, id := range ids {
		n := byID[id]
		if strings.EqualFold(n.node.Name, ref) {
			return n, nil
		}
	}
	var hits []*sectionNode
	lower := strings.ToLower(ref)
	for _, id := range ids {
		n := byID[id]
		if strings.Contains(strings.ToLower(n.node.Name), lower) {
			hits = append(hits, n)
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].node.ID < hits[j].node.ID })
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) > 1 {
		var names []string
		for _, h := range hits {
			names = append(names, fmt.Sprintf("%s (%s)", h.shortID, h.node.Name))
		}
		return nil, fmt.Errorf("section %q matches multiple headings: %s: %w", ref, strings.Join(names, ", "), ErrSectionNotFound)
	}
	return nil, fmt.Errorf("section %q not found: %w", ref, ErrSectionNotFound)
}

func (g *SQLite) findHeadingForContext(doc DocNode, source, sectionID, sectionNodeID string) (DocNode, bool, error) {
	var ids []string
	if sectionNodeID != "" {
		ids = append(ids, sectionNodeID)
		if !strings.HasPrefix(sectionNodeID, "doc:") && source != "" {
			ids = append(ids, "doc:"+source+":"+sectionNodeID)
		}
	}
	if sectionID != "" {
		ids = append(ids, sectionID)
		if !strings.HasPrefix(sectionID, "doc:") && source != "" {
			ids = append(ids, "doc:"+source+":"+sectionID)
		}
		if doc.ID != "" && !strings.HasPrefix(sectionID, "doc:") {
			ids = append(ids, doc.ID+":"+sectionID)
		}
	}
	if n, ok, err := g.headingByIDs(ids...); err != nil || ok {
		return n, ok, err
	}
	// Slow path: resolve by short id/title among the document's headings.
	_, byID, err := g.loadSectionTree(doc)
	if err != nil {
		return DocNode{}, false, err
	}
	ref := sectionNodeID
	if ref == "" {
		ref = sectionID
	}
	if ref == "" {
		return DocNode{}, false, nil
	}
	n, err := g.findSectionNode(doc, source, ref, byID)
	if err != nil {
		return DocNode{}, false, err
	}
	return n.node, true, nil
}

// SectionContext resolves a passage's section heading in doc_nodes and walks
// its parent chain up to folder > document > headings. It wraps
// ErrSectionNotFound when the document has no matching heading.
func (g *SQLite) SectionContext(source, sectionID, sectionNodeID string) (*SectionContext, error) {
	source = slashPath(source)
	doc, err := g.findDocument(source)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, fmt.Errorf("section context for %q: %w", source, ErrSectionNotFound)
		}
		return nil, fmt.Errorf("section context for %q: %w", source, err)
	}
	heading, ok, err := g.findHeadingForContext(doc, source, sectionID, sectionNodeID)
	if err != nil {
		return nil, fmt.Errorf("section context for %q: %w", source, err)
	}
	if !ok {
		return nil, fmt.Errorf("section context for %q: %w", source, ErrSectionNotFound)
	}

	// Walk heading parents up to the document node.
	var headings []DocNode
	cur := heading
	docNode := doc
	for depth := 0; depth <= maxDocTreeDepth && cur.Parent != ""; depth++ {
		parent, pErr := g.getDocNode(cur.Parent)
		if errors.Is(pErr, sql.ErrNoRows) {
			break
		}
		if pErr != nil {
			return nil, fmt.Errorf("section context for %q: walking parents: %w", source, pErr)
		}
		switch parent.Type {
		case "document":
			docNode = parent
			depth = maxDocTreeDepth // stop after the document
		case "heading":
			headings = append([]DocNode{parent}, headings...)
			cur = parent
		default:
			cur = parent
		}
	}
	headings = append(headings, heading)

	folder, err := g.folderName(docNode.Parent)
	if err != nil {
		return nil, fmt.Errorf("section context for %q: %w", source, err)
	}
	docName := docNode.Name
	if docName == "" {
		docName = docNode.RPath
	}
	docRPath := docNode.RPath
	if docRPath == "" {
		docRPath = source
	}
	var sectionTitles []string
	for _, h := range headings {
		if h.Name != "" {
			sectionTitles = append(sectionTitles, h.Name)
		}
	}
	var parts []string
	if folder != "" {
		parts = append(parts, folder)
	}
	if docName != "" {
		parts = append(parts, docName)
	}
	parts = append(parts, sectionTitles...)

	return &SectionContext{
		Source:        docRPath,
		SectionID:     sectionID,
		NodeID:        heading.ID,
		Title:         heading.Name,
		Summary:       heading.Summary,
		Level:         heading.Level,
		StartChar:     heading.StartChar,
		EndChar:       heading.EndChar,
		SectionPath:   strings.Join(sectionTitles, " > "),
		Breadcrumb:    strings.Join(parts, " > "),
		FolderName:    folder,
		DocumentName:  docName,
		DocumentRPath: docRPath,
	}, nil
}

func hasSplitChildren(root *sectionNode) bool {
	for _, c := range root.children {
		if strings.HasPrefix(c.node.ID, root.node.ID+".p") ||
			strings.HasPrefix(c.shortID, root.shortID+".p") {
			return true
		}
	}
	return false
}

func sectionNodeBody(n *sectionNode) string {
	var bodies []string
	for _, ch := range n.chunks {
		text := strings.TrimSpace(ch.Text)
		if text == "" {
			continue
		}
		if heading := n.node.Name; heading != "" {
			switch {
			case strings.HasPrefix(text, heading+"\n"):
				text = strings.TrimSpace(strings.TrimPrefix(text, heading+"\n"))
			case text == heading:
				text = ""
			}
		}
		if text != "" {
			bodies = append(bodies, text)
		}
	}
	return strings.Join(bodies, "\n\n")
}

// SectionText reconstructs one section (root heading plus all descendant
// headings and their chunk body text) from doc_nodes, using the same section
// lookup rules (short ID, canonical ID or heading title) as
// ExtractMarkdownSection. It returns ErrSectionNotFound for an unknown ref.
func (g *SQLite) SectionText(source, ref string) (*DocumentSection, error) {
	source = slashPath(source)
	doc, err := g.findDocument(source)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, fmt.Errorf("section %q of %q: %w", ref, source, ErrSectionNotFound)
		}
		return nil, fmt.Errorf("section %q of %q: %w", ref, source, err)
	}
	_, byID, err := g.loadSectionTree(doc)
	if err != nil {
		return nil, fmt.Errorf("section %q of %q: %w", ref, source, err)
	}
	root, err := g.findSectionNode(doc, source, ref, byID)
	if err != nil {
		return nil, err
	}

	var parts []string
	var appendNode func(n *sectionNode, body bool)
	appendNode = func(n *sectionNode, body bool) {
		var sb strings.Builder
		if n.node.Level >= 1 && n.node.Level <= 6 {
			sb.WriteString(strings.Repeat("#", n.node.Level))
			sb.WriteByte(' ')
		}
		sb.WriteString(n.node.Name)
		if body {
			if b := sectionNodeBody(n); b != "" {
				sb.WriteString("\n\n")
				sb.WriteString(b)
			}
		}
		parts = append(parts, sb.String())
		for _, c := range n.children {
			appendNode(c, true)
		}
	}
	appendNode(root, !hasSplitChildren(root))
	joined := strings.Join(parts, "\n\n")
	return &DocumentSection{
		NodeID:    root.node.ID,
		ID:        root.shortID,
		Title:     root.node.Name,
		Level:     root.node.Level,
		Summary:   root.node.Summary,
		StartChar: root.node.StartChar,
		EndChar:   root.node.EndChar,
		Text:      joined,
		Tokens:    (len(joined) + 3) / 4,
	}, nil
}
