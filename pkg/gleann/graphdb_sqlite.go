package gleann

import (
	"slices"
	"sort"
	"strings"

	"github.com/tevfik/gleann/internal/graphstore"
)

// sqliteGraphDB adapts the format-2 code graph (internal/graphstore, RFC 003
// docs/plans/003-storage.md sections 3.4 and 3.7) to the GraphDB interface.
// It is untagged: graph queries work in every build, including CGO_ENABLED=0
// and windows, because the graph lives in the index's own SQLite database
// rather than a Kùzu sidecar (RFC 003 section 5). It shares the passage
// store's connection pools, so Close is a no-op: the store is owned by the
// passage store and must not be closed twice.
type sqliteGraphDB struct {
	g *graphstore.SQLite
}

var _ GraphDB = (*sqliteGraphDB)(nil)
var _ SectionContextQuerier = (*sqliteGraphDB)(nil)

// hopToCallee maps a traversal hop to the Callee consumers see. The kuzu
// Callee carries no depth, so the hop's Depth is dropped.
func hopToCallee(h graphstore.Hop) Callee {
	return Callee{FQN: h.FQN, Name: h.Name, Kind: h.Kind, File: h.File, Line: h.Line, IsTest: h.IsTest}
}

// symbolToCallee maps a declaration to a Callee, using the anchor's start
// line as the line number (kuzu's Symbol.line).
func symbolToCallee(s graphstore.Symbol) Callee {
	return Callee{FQN: s.FQN, Name: s.Name, Kind: s.Kind, File: s.File, Line: s.StartLine, IsTest: s.IsTest}
}

// symbolToInfo maps a declaration to the detailed SymbolInfo.
func symbolToInfo(s graphstore.Symbol) SymbolInfo {
	return SymbolInfo{FQN: s.FQN, Kind: s.Kind, File: s.File, Name: s.Name, Line: s.StartLine, Weight: s.Weight, IsTest: s.IsTest}
}

// headingToItem converts the graphstore heading tree (single-parent schema)
// to the DocumentHeadingItem tree consumers see.
func headingToItem(h graphstore.Heading) DocumentHeadingItem {
	item := DocumentHeadingItem{
		ID:      h.ID,
		Title:   h.Title,
		Level:   h.Level,
		Summary: h.Summary,
		Tokens:  h.Tokens,
	}
	if len(h.Children) > 0 {
		item.Children = make([]DocumentHeadingItem, 0, len(h.Children))
		for _, c := range h.Children {
			item.Children = append(item.Children, headingToItem(c))
		}
	}
	return item
}

// resolvedHops resolves a user-supplied symbol reference (a short name, a
// Type.Method, or a full FQN) to its direct neighbours, using graphstore's
// three-step lookup and merging the hops of every resolved seed the way
// kuzu.Callees/Callers return the union of a base name that matches several
// symbols. The result is deduplicated by FQN and ordered production-first
// then FQN (depth 1, matching kuzu's single hop).
func (d *sqliteGraphDB) resolvedHops(q string, dir graphstore.Direction, exact func(string, int) ([]graphstore.Hop, error)) ([]graphstore.Hop, error) {
	seeds, err := d.g.ResolveSymbols(q, dir)
	if err != nil {
		return nil, err
	}
	if len(seeds) == 0 {
		return nil, nil
	}
	seen := make(map[string]graphstore.Hop)
	for _, seed := range seeds {
		hops, err := exact(seed, 1)
		if err != nil {
			return nil, err
		}
		for _, h := range hops {
			if _, ok := seen[h.FQN]; !ok {
				seen[h.FQN] = h
			}
		}
	}
	out := make([]graphstore.Hop, 0, len(seen))
	for _, h := range seen {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsTest != out[j].IsTest {
			return !out[i].IsTest
		}
		return out[i].FQN < out[j].FQN
	})
	return out, nil
}

// Callees returns the symbols directly called by callerFQN, production first
// then FQN. callerFQN is resolved the way kuzu.Callees resolves it: exact FQN,
// then a qualified suffix, then the base name (the union when it is ambiguous).
func (d *sqliteGraphDB) Callees(callerFQN string) ([]Callee, error) {
	hops, err := d.resolvedHops(callerFQN, graphstore.DirectionCallees, d.g.Callees)
	if err != nil {
		return nil, err
	}
	out := make([]Callee, 0, len(hops))
	for _, h := range hops {
		out = append(out, hopToCallee(h))
	}
	return out, nil
}

// Callers returns the symbols that directly call calleeFQN, production first
// then FQN. calleeFQN is resolved the way kuzu.Callers resolves it: exact FQN,
// then a qualified suffix, then the base name (the union when it is ambiguous).
func (d *sqliteGraphDB) Callers(calleeFQN string) ([]Callee, error) {
	hops, err := d.resolvedHops(calleeFQN, graphstore.DirectionCallers, d.g.Callers)
	if err != nil {
		return nil, err
	}
	out := make([]Callee, 0, len(hops))
	for _, h := range hops {
		out = append(out, hopToCallee(h))
	}
	return out, nil
}

// CallerCounts returns the number of callers of each reference that has any,
// as len(Callers(ref)) would.
func (d *sqliteGraphDB) CallerCounts(refs []string) (map[string]int, error) {
	return d.g.CallerCounts(refs)
}

// SymbolsInFile returns every symbol declared in filePath, ordered by FQN.
func (d *sqliteGraphDB) SymbolsInFile(filePath string) ([]Callee, error) {
	syms, err := d.g.SymbolsInFile(filePath)
	if err != nil {
		return nil, err
	}
	out := make([]Callee, 0, len(syms))
	for _, s := range syms {
		out = append(out, symbolToCallee(s))
	}
	return out, nil
}

// DocumentSymbols returns the symbols explained by docPath's chunks.
func (d *sqliteGraphDB) DocumentSymbols(docPath string) ([]SymbolInfo, error) {
	syms, err := d.g.DocumentSymbols(docPath)
	if err != nil {
		return nil, err
	}
	out := make([]SymbolInfo, 0, len(syms))
	for _, s := range syms {
		out = append(out, symbolToInfo(s))
	}
	return out, nil
}

// SymbolDocuments returns the document chunks that explain fqn.
func (d *sqliteGraphDB) SymbolDocuments(fqn string) ([]SymbolDocRef, error) {
	refs, err := d.g.SymbolDocuments(fqn)
	if err != nil {
		return nil, err
	}
	out := make([]SymbolDocRef, 0, len(refs))
	for _, r := range refs {
		out = append(out, SymbolDocRef{
			RPath:   r.RPath,
			Title:   r.Title,
			ChunkID: r.ChunkID,
			Snippet: r.Snippet,
		})
	}
	return out, nil
}

// SectionContextForPassage resolves the passage's section heading from
// doc_nodes and walks its parent chain to folder > document > headings.
func (d *sqliteGraphDB) SectionContextForPassage(source, sectionID, sectionNodeID string) (*SectionContext, error) {
	c, err := d.g.SectionContext(source, sectionID, sectionNodeID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, nil
	}
	return &SectionContext{
		Source:      c.Source,
		SectionID:   c.SectionID,
		NodeID:      c.NodeID,
		Title:       c.Title,
		Summary:     c.Summary,
		Breadcrumb:  c.Breadcrumb,
		SectionPath: c.SectionPath,
		Level:       c.Level,
		StartChar:   c.StartChar,
		EndChar:     c.EndChar,
	}, nil
}

// DocumentContext returns the structural metadata and breadcrumb of a
// document. The format-2 schema stores only the physical rpath, so VPath is
// filled with it — the value kuzu's vpath would have shown for a document
// without an explicit virtual-path override.
func (d *sqliteGraphDB) DocumentContext(vpath string) (*DocumentContextData, error) {
	c, err := d.g.DocumentContext(vpath)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, nil
	}
	return &DocumentContextData{
		VPath:      c.RPath,
		RPath:      c.RPath,
		Name:       c.Name,
		Summary:    c.Summary,
		FolderName: c.FolderName,
		Breadcrumb: c.Breadcrumb,
		Headings:   c.Headings,
	}, nil
}

// DocumentTOC returns the document's heading tree. VPath is filled with the
// physical rpath (the format-2 schema has no separate virtual path), matching
// the vpath kuzu would have shown without a virtual-path override.
func (d *sqliteGraphDB) DocumentTOC(vpath string) (*DocumentTOCInfo, error) {
	t, err := d.g.DocumentTOC(vpath)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, nil
	}
	out := &DocumentTOCInfo{
		VPath:      t.RPath,
		RPath:      t.RPath,
		Title:      t.Title,
		Summary:    t.Summary,
		Folder:     t.Folder,
		TotalNodes: t.TotalNodes,
	}
	out.Headings = make([]DocumentHeadingItem, 0, len(t.Headings)) // [] in JSON, not null
	for _, h := range t.Headings {
		out.Headings = append(out.Headings, headingToItem(h))
	}
	return out, nil
}

// ListDocuments lists every indexed document with its folder, summary and
// direct heading count, ordered by physical path. VPath is filled with the
// physical rpath, as DocumentTOC does.
func (d *sqliteGraphDB) ListDocuments() ([]DocumentTOCInfo, error) {
	docs, err := d.g.ListDocuments()
	if err != nil {
		return nil, err
	}
	out := make([]DocumentTOCInfo, 0, len(docs))
	for _, doc := range docs {
		out = append(out, DocumentTOCInfo{
			VPath:      doc.RPath,
			RPath:      doc.RPath,
			Title:      doc.Title,
			Summary:    doc.Summary,
			Folder:     doc.Folder,
			Headings:   []DocumentHeadingItem{},
			TotalNodes: doc.HeadingCount,
		})
	}
	return out, nil
}

// FullDocument returns the complete text of a document.
func (d *sqliteGraphDB) FullDocument(vpath string) (string, error) {
	return d.g.FullDocument(vpath)
}

// Impact reports the blast radius of changing fqn. fqn is resolved the way
// kuzu.Impact resolves it (through Callers' three-step lookup), and the blast
// radius of every resolved symbol is merged, so a base name that matches
// several symbols reports their union.
func (d *sqliteGraphDB) Impact(fqn string, maxDepth int) (*ImpactResult, error) {
	seeds, err := d.g.ResolveSymbols(fqn, graphstore.DirectionCallers)
	if err != nil {
		return nil, err
	}
	// Normalise the depth the way kuzu.Impact does (graphstore normalises the
	// same way, so each seed's result agrees).
	depth := maxDepth
	if depth <= 0 || depth > 10 {
		depth = 5
	}
	res := &ImpactResult{Symbol: fqn, Depth: depth}
	if len(seeds) == 0 {
		return res, nil
	}
	// Two passes over the seeds mirror the former kuzu.Impact:
	// kuzu.Callers(fqn) returns the union of every resolved seed's direct
	// callers, all of which are enqueued in `visited` before the BFS expands.
	// A symbol that is a direct caller of any seed therefore never reappears
	// in TransitiveCallers, even when it is also a transitive caller of
	// another seed. The first pass collects every seed's direct (and test)
	// callers; the second adds a transitive caller only when it is not already
	// direct.
	type seedResult struct {
		direct, transitive, test, files []string
	}
	rs := make([]seedResult, 0, len(seeds))
	for _, seed := range seeds {
		r, err := d.g.Impact(seed, maxDepth)
		if err != nil {
			return nil, err
		}
		rs = append(rs, seedResult{
			direct: r.DirectCallers, transitive: r.TransitiveCallers,
			test: r.TestCallers, files: r.AffectedFiles,
		})
	}
	directSet := make(map[string]bool)
	testSet := make(map[string]bool)
	transSet := make(map[string]bool)
	fileSet := make(map[string]bool)
	for _, r := range rs {
		for _, c := range r.direct {
			if !directSet[c] {
				directSet[c] = true
				res.DirectCallers = append(res.DirectCallers, c)
			}
		}
		for _, c := range r.test {
			if !testSet[c] {
				testSet[c] = true
				res.TestCallers = append(res.TestCallers, c)
			}
		}
	}
	for _, r := range rs {
		for _, c := range r.transitive {
			if !directSet[c] && !transSet[c] {
				transSet[c] = true
				res.TransitiveCallers = append(res.TransitiveCallers, c)
			}
		}
		// AffectedFiles already holds each seed's direct+transitive callers'
		// files (a dropped transitive caller is still a direct caller of some
		// other seed, so its file is covered by that seed's direct set).
		for _, f := range r.files {
			fileSet[f] = true
		}
	}
	for f := range fileSet {
		res.AffectedFiles = append(res.AffectedFiles, f)
	}
	sort.Strings(res.DirectCallers)
	sort.Strings(res.TransitiveCallers)
	sort.Strings(res.TestCallers)
	sort.Strings(res.AffectedFiles)
	return res, nil
}

// Neighbors returns the edges around fqn within maxDepth hops.
func (d *sqliteGraphDB) Neighbors(fqn string, maxDepth int) ([]GraphEdge, error) {
	es, err := d.g.Neighbors(fqn, maxDepth)
	if err != nil {
		return nil, err
	}
	out := make([]GraphEdge, 0, len(es))
	for _, e := range es {
		out = append(out, GraphEdge{
			From:       e.From,
			To:         e.To,
			Relation:   e.Relation,
			TargetKind: e.TargetKind,
			Confidence: e.Confidence,
		})
	}
	return out, nil
}

// maxPathSeeds bounds how many symbols an ambiguous short name stands for in
// ShortestPath: every pair of candidates costs one path search.
const maxPathSeeds = 5

// ShortestPath returns a shortest path between two symbols: the calls that lead
// from the first to the second, else those from the second to the first, and
// only when neither reaches the other a connection in any direction. (Nearly
// every pair is connected through a helper both of them call.) A name that is
// not an exact FQN is resolved like the argument of Callees and Callers; when
// it is ambiguous, the shortest path between any two candidates wins.
func (d *sqliteGraphDB) ShortestPath(fromFQN, toFQN string) ([]PathStep, error) {
	backward := func(from, to string) ([]graphstore.Step, error) {
		steps, err := d.g.CallPath(to, from)
		slices.Reverse(steps)
		for i, s := range steps {
			steps[i] = graphstore.Step{From: s.To, To: s.From, Relation: "CALLED_BY"}
			if s.Relation == "IMPLEMENTS" {
				steps[i].Relation = "IMPLEMENTED_BY"
			}
		}
		return steps, err
	}
	var steps []graphstore.Step
	var err error
	for _, find := range []func(from, to string) ([]graphstore.Step, error){d.g.CallPath, backward, d.g.Path} {
		if steps, err = find(fromFQN, toFQN); err == nil {
			break
		}
		if steps = d.resolvedPath(fromFQN, toFQN, find); steps != nil {
			err = nil
			break
		}
	}
	if err != nil {
		return nil, err
	}
	out := make([]PathStep, 0, len(steps))
	for _, s := range steps {
		out = append(out, PathStep{From: s.From, To: s.To, Relation: s.Relation})
	}
	return out, nil
}

// resolvedPath is the path search of ShortestPath for short names; nil when no
// candidates are connected.
func (d *sqliteGraphDB) resolvedPath(from, to string, find func(from, to string) ([]graphstore.Step, error)) []graphstore.Step {
	fromSeeds, err := d.resolvedSeeds(from, DirectionBoth)
	if err != nil {
		return nil
	}
	toSeeds, err := d.resolvedSeeds(to, DirectionBoth)
	if err != nil {
		return nil
	}
	var best []graphstore.Step
	for _, f := range fromSeeds[:min(len(fromSeeds), maxPathSeeds)] {
		for _, t := range toSeeds[:min(len(toSeeds), maxPathSeeds)] {
			if f == from && t == to {
				continue // the exact pair, already searched
			}
			steps, err := find(f, t)
			if err == nil && len(steps) > 0 && (best == nil || len(steps) < len(best)) {
				best = steps
			}
		}
	}
	return best
}

// SymbolSearch finds symbols whose FQN or name contains pattern
// (case-insensitive substring), capped at 50.
func (d *sqliteGraphDB) SymbolSearch(pattern string) ([]Callee, error) {
	syms, err := d.g.Symbols(pattern)
	if err != nil {
		return nil, err
	}
	out := make([]Callee, 0, len(syms))
	for _, s := range syms {
		out = append(out, symbolToCallee(s))
	}
	return out, nil
}

// SymbolsNamed returns the declared symbols a name stands for.
func (d *sqliteGraphDB) SymbolsNamed(name string) ([]Callee, error) {
	syms, err := d.g.SymbolsNamed(name)
	if err != nil {
		return nil, err
	}
	out := make([]Callee, 0, len(syms))
	for _, s := range syms {
		out = append(out, symbolToCallee(s))
	}
	return out, nil
}

// SymbolsNamed returns the declared symbols of db that name stands for: the
// one with that FQN, else those whose FQN ends in the name (a function, or a
// method with or without its type). SymbolSearch matches any substring.
func SymbolsNamed(db GraphDB, name string) ([]Callee, error) {
	if w, ok := db.(interface{ Unwrap() GraphDB }); ok {
		db = w.Unwrap()
	}
	if n, ok := db.(interface {
		SymbolsNamed(string) ([]Callee, error)
	}); ok {
		return n.SymbolsNamed(name)
	}
	found, err := db.SymbolSearch(name)
	if err != nil {
		return nil, err
	}
	var out []Callee
	for _, c := range found {
		rest, ok := strings.CutSuffix(c.FQN, name)
		if ok && rest == "" {
			return []Callee{c}, nil
		}
		if ok && strings.ContainsAny(rest[len(rest)-1:], ".:/") {
			out = append(out, c)
		}
	}
	return out, nil
}

// SimilarSymbols returns the declared symbols whose name differs from name by a
// typing mistake or two.
func (d *sqliteGraphDB) SimilarSymbols(name string) ([]Callee, error) {
	syms, err := d.g.SimilarSymbols(name)
	if err != nil {
		return nil, err
	}
	out := make([]Callee, 0, len(syms))
	for _, s := range syms {
		out = append(out, symbolToCallee(s))
	}
	return out, nil
}

// SimilarSymbols returns the symbols of db that a mistyped name may stand for,
// the closest first; none when db cannot say.
func SimilarSymbols(db GraphDB, name string) []Callee {
	if w, ok := db.(interface{ Unwrap() GraphDB }); ok {
		db = w.Unwrap()
	}
	if s, ok := db.(interface {
		SimilarSymbols(string) ([]Callee, error)
	}); ok {
		found, _ := s.SimilarSymbols(name)
		return found
	}
	return nil
}

// Stats returns basic graph statistics. Stats.Health is never filled here —
// SQLite.Stats stays counters-only — so health-aware consumers of this view
// call GraphHealth (below) and attach the record themselves.
func (d *sqliteGraphDB) Stats() (*GraphStats, error) {
	st, err := d.g.Stats()
	if err != nil {
		return nil, err
	}
	return &GraphStats{
		Files:           st.Files,
		Symbols:         st.Symbols,
		CallEdges:       st.CallEdges,
		DeclareEdges:    st.DeclareEdges,
		ImplementsEdges: st.ImplementsEdges,
		Health:          st.Health,
	}, nil
}

// GraphHealth reports how this graph was built (v1.22 T3): the record lives
// outside Stats() because reading it scans graph_edges, and Stats must stay a
// handful of point lookups (v1.22 M1).
func (d *sqliteGraphDB) GraphHealth() (*GraphHealth, error) {
	return d.g.GraphHealth()
}

// ResolveSymbolFiles resolves a symbol to its source files, prioritizing symbols
// with CALLS edges matching the requested query direction and falling back
// to the declaration resolution hierarchy. DirectionBoth unions the callers
// and callees seeds, so a surface that answers both sides (MCP neighbors) does
// not fall through to the direction-agnostic declaration fallback when the
// symbol only has edges on one side.
func (d *sqliteGraphDB) ResolveSymbolFiles(symbol string, dir int) ([]string, error) {
	seeds, err := d.resolvedSeeds(symbol, dir)
	if err == nil && len(seeds) > 0 {
		m, err := d.g.DeclaredFQNs(seeds)
		if err == nil && len(m) > 0 {
			files := make([]string, 0, len(m))
			for _, f := range m {
				files = append(files, f)
			}
			sort.Strings(files) // map iteration order must not leak into results
			return files, nil
		}
	}
	return d.g.ResolveDeclarationFiles(symbol)
}

// resolvedSeeds resolves symbol on the requested side of the CALLS graph.
// DirectionBoth returns the deduplicated union of the callers-side and
// callees-side seeds, sorted by FQN.
func (d *sqliteGraphDB) resolvedSeeds(symbol string, dir int) ([]string, error) {
	if dir != DirectionBoth {
		return d.g.ResolveSymbols(symbol, graphstore.Direction(dir))
	}
	callers, err := d.g.ResolveSymbols(symbol, graphstore.DirectionCallers)
	if err != nil {
		return nil, err
	}
	callees, err := d.g.ResolveSymbols(symbol, graphstore.DirectionCallees)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(callers)+len(callees))
	seen := make(map[string]bool, len(callers)+len(callees))
	for _, fqn := range append(callers, callees...) {
		if !seen[fqn] {
			seen[fqn] = true
			out = append(out, fqn)
		}
	}
	sort.Strings(out)
	return out, nil
}

// HasTreeSitterEdges reports whether the code graph contains tree-sitter CALLS edges
// for non-Go source files.
func (d *sqliteGraphDB) HasTreeSitterEdges() bool {
	return d.g.HasTreeSitterEdges()
}

// Close is a no-op: the underlying store is owned by the passage store and is
// closed with it (RFC 003 section 8 step 7: Close must not double-close the
// shared store).
func (d *sqliteGraphDB) Close() {}
