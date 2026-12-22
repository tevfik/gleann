package gleann

import (
	"context"
	"fmt"
	"strings"
)

// enrichWithGraphContext enriches search results with bounded, chunk-specific
// graph-derived context: one document context plus the passage's real section
// breadcrumb/locator, capped symbol neighbours (at most 5 symbols
// with at most 5 callers and 5 callees each) and up to two related sections
// explaining the file's symbols. Lookups are cached per query so repeated
// sources/sections are queried once.
func (s *LeannSearcher) enrichWithGraphContext(results []SearchResult) {
	if s.graphDB == nil {
		return
	}
	const (
		maxSymbolsPerResult = 5
		maxNeighborsPerSym  = 5
		maxRelatedSections  = 2
	)

	// Per-query caches: one query per distinct source/section instead of one
	// per result.
	fileSymbolCache := make(map[string][]Callee)
	docContextCache := make(map[string]*DocumentContextData)
	sectionCache := make(map[string]*SectionContext)
	relatedCache := make(map[string][]SymbolDocRef)
	symDocQuerier, _ := s.graphDB.(SymbolDocQuerier)

	for i := range results {
		source, _ := results[i].Metadata["source"].(string)
		if source == "" {
			continue
		}

		// 1. Document hierarchy context (cached, copied per result so a
		// chunk-specific breadcrumb never mutates the shared entry).
		docCtx, ok := docContextCache[source]
		if !ok {
			var err error
			docCtx, err = s.graphDB.DocumentContext(source)
			if err != nil {
				docCtx = nil // graceful degradation
			}
			docContextCache[source] = docCtx
		}
		var docCopy *DocumentContextData
		if docCtx != nil {
			dc := *docCtx
			docCopy = &dc
		}

		graphCtx := &GraphContextInfo{}
		hasContext := false

		// 2. Chunk-specific section context: real heading breadcrumb/locator
		// from doc_nodes, with passages.meta.section_path fallback.
		sectionCtx := s.sectionContextForResult(results[i], source, docCtx, sectionCache)
		if sectionCtx != nil {
			graphCtx.SectionContext = sectionCtx
			hasContext = true
			if docCopy != nil && sectionCtx.Breadcrumb != "" {
				docCopy.Breadcrumb = sectionCtx.Breadcrumb
			}
		}
		if docCopy != nil {
			graphCtx.DocumentContext = docCopy
			hasContext = true
		}

		// 3. Symbol/code context (cached per file, bounded).
		symbols, ok := fileSymbolCache[source]
		if !ok {
			var err error
			symbols, err = s.graphDB.SymbolsInFile(source)
			if err != nil {
				symbols = nil // graceful degradation
			}
			fileSymbolCache[source] = symbols
		}
		cappedSymbols := symbols
		if len(cappedSymbols) > maxSymbolsPerResult {
			cappedSymbols = cappedSymbols[:maxSymbolsPerResult]
		}
		if len(cappedSymbols) > 0 {
			graphCtx.Symbols = make([]SymbolNeighbors, 0, len(cappedSymbols))
			for _, sym := range cappedSymbols {
				sn := SymbolNeighbors{FQN: sym.FQN, Kind: sym.Kind}
				if callees, err := s.graphDB.Callees(sym.FQN); err == nil {
					sn.Callees = calleeFQNsCapped(callees, maxNeighborsPerSym)
				}
				if callers, err := s.graphDB.Callers(sym.FQN); err == nil {
					sn.Callers = calleeFQNsCapped(callers, maxNeighborsPerSym)
				}
				if len(sn.Callers) > 0 || len(sn.Callees) > 0 {
					graphCtx.Symbols = append(graphCtx.Symbols, sn)
				}
			}
			if len(graphCtx.Symbols) > 0 {
				hasContext = true
			}
		}

		// 4. Sections explaining this file/symbol (doc_explains reverse), at
		// most two with locators, cached per source.
		if symDocQuerier != nil && len(cappedSymbols) > 0 {
			related, ok := relatedCache[source]
			if !ok {
				related = relatedSectionsForSymbols(cappedSymbols, symDocQuerier, maxRelatedSections)
				relatedCache[source] = related
			}
			if len(related) > 0 {
				graphCtx.RelatedSections = related
				hasContext = true
			}
		}

		if hasContext {
			results[i].GraphContext = graphCtx
		}
	}
}

func calleeFQNsCapped(cs []Callee, max int) []string {
	if max <= 0 || len(cs) == 0 {
		return nil
	}
	n := len(cs)
	if n > max {
		n = max
	}
	out := make([]string, 0, n)
	for _, c := range cs[:n] {
		out = append(out, c.FQN)
	}
	return out
}

func relatedSectionsForSymbols(symbols []Callee, q SymbolDocQuerier, max int) []SymbolDocRef {
	if max <= 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []SymbolDocRef
	for _, sym := range symbols {
		refs, err := q.SymbolDocuments(sym.FQN)
		if err != nil {
			continue
		}
		for _, ref := range refs {
			key := ref.RPath + "\x00" + ref.ChunkID
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, ref)
			if len(out) >= max {
				return out
			}
		}
	}
	return out
}

// SearchGraphRAG performs graph-augmented hybrid retrieval. If a knowledge graph is available,
// it enriches seed retrieval candidates with caller/callee neighborhood context.
func (s *LeannSearcher) SearchGraphRAG(ctx context.Context, query string, topK int) ([]SearchResult, error) {
	// First retrieve hybrid candidates
	baseResults, err := s.Search(ctx, query, WithTopK(topK), WithHybridAlpha(0.5))
	if err != nil {
		return nil, err
	}

	if s.graphDB == nil {
		return baseResults, nil
	}

	// Extract candidate file paths and symbol names to probe graph neighbors
	seenPaths := make(map[string]bool)
	for _, r := range baseResults {
		if path, ok := r.Metadata["file"].(string); ok && path != "" {
			seenPaths[path] = true
		} else if path, ok := r.Metadata["source"].(string); ok && path != "" {
			seenPaths[path] = true
		}
	}

	// Look up graph callers and callees for terms in query
	words := strings.Fields(query)
	for _, w := range words {
		w = strings.Trim(w, `",':;()[]{}*`)
		if len(w) < 3 {
			continue
		}
		// Probe callees / callers for potential symbol matches
		callees, err := s.graphDB.Callees(w)
		if err == nil {
			for _, c := range callees {
				if c.File != "" && !seenPaths[c.File] {
					seenPaths[c.File] = true
					// Inject graph-discovered file context
					baseResults = append(baseResults, SearchResult{
						ID:    -1,
						Score: 0.85,
						Text:  fmt.Sprintf("// Graph relation: %s calls %s (line %d in %s)", w, c.Name, c.Line, c.File),
						Metadata: map[string]any{
							"file":   c.File,
							"source": c.File,
							"graph":  true,
						},
					})
				}
			}
		}
		callers, err := s.graphDB.Callers(w)
		if err == nil {
			for _, c := range callers {
				if c.File != "" && !seenPaths[c.File] {
					seenPaths[c.File] = true
					baseResults = append(baseResults, SearchResult{
						ID:    -1,
						Score: 0.80,
						Text:  fmt.Sprintf("// Graph relation: %s called by %s (line %d in %s)", w, c.Name, c.Line, c.File),
						Metadata: map[string]any{
							"file":   c.File,
							"source": c.File,
							"graph":  true,
						},
					})
				}
			}
		}
	}

	if len(baseResults) > topK {
		baseResults = baseResults[:topK]
	}
	return baseResults, nil
}
