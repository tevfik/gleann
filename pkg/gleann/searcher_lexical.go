package gleann

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// SearchBM25 performs pure lexical retrieval using the configured BM25 scorer across the entire corpus.
// It directly retrieves the top-K matching passages without requiring vector embeddings.
func (s *LeannSearcher) SearchBM25(ctx context.Context, query string, topK int) ([]SearchResult, error) {
	if s.scorer == nil {
		if s.meta.LexicalOnly {
			return nil, fmt.Errorf("BM25 scorer is not configured, and index %q is lexical-only: without vectors it cannot be searched another way (drop --no-hybrid)", s.meta.Name)
		}
		return nil, fmt.Errorf("BM25 scorer is not configured")
	}

	topKScorer, ok := s.scorer.(TopKScorer)
	if !ok {
		return nil, fmt.Errorf("configured scorer does not support direct TopK corpus retrieval")
	}

	ids, scores := topKScorer.TopK(query, topK)
	results := make([]SearchResult, 0, len(ids))
	for i, id := range ids {
		p, err := s.passages.Get(id)
		if err != nil {
			continue
		}
		bm25 := scores[i]
		results = append(results, SearchResult{
			ID:        id,
			Score:     scores[i],
			Text:      p.Text,
			Metadata:  p.Metadata,
			BM25Score: &bm25,
			pid:       p.PID,
		})
	}
	if s.storeFormat == 2 {
		// RFC 003 section 3.4 (IDX-06): order by score, then stable pid.
		// Format 1 keeps the scorer's order unchanged.
		sort.Slice(results, func(i, j int) bool {
			if results[i].Score != results[j].Score {
				return results[i].Score > results[j].Score
			}
			return results[i].pid < results[j].pid
		})
	}
	return results, nil
}

// searchLexicalFiltered is the widen-until-k loop of the pure lexical leg
// (WP-2.5): no vector backend, HybridAlpha 0, or an embedder that is absent or
// failed. It grows the candidate pool geometrically until k results pass the
// metadata filter, every pre-selected match has been examined, the scorer
// returns fewer than requested (corpus exhausted) or the pool reaches
// filterPoolCap, then applies the same onePerFile/rerank/topK tail as the
// unfiltered lexical path.
func (s *LeannSearcher) searchLexicalFiltered(ctx context.Context, query, rq string, searchOpts SearchConfig, topK, retrieveK int, activeReranker Reranker, engine *MetadataFilterEngine) ([]SearchResult, error) {
	pool := retrieveK
	var results []SearchResult
	hitCap := false
	for {
		raw, err := s.SearchBM25(ctx, rq, pool)
		if err != nil {
			return nil, err
		}
		results = mergeCopies(query, engine.FilterResults(raw), searchOpts)
		if searchOpts.OnePerFile {
			results = onePerFile(results)
		}
		if len(results) >= topK {
			break
		}
		if len(raw) < pool {
			break // the scorer returned fewer than requested: corpus exhausted
		}
		next := nextFilterPool(pool, len(results), len(raw), topK)
		if next <= pool {
			hitCap = true
			break
		}
		pool = next
	}
	// Exact pre-selection fallback (WP-2.5): the loop hit the cap with fewer
	// than k results on a format-2 index. The lexical leg has no query vector,
	// so the pre-selected matches are scored lexically.
	if hitCap && len(results) < topK && s.storeFormat == 2 {
		if pre, _, ok := s.searchPreselected(ctx, query, rq, nil, searchOpts, topK, engine, 0); ok {
			results = pre
		}
	}
	results = filterLexicalResults(results, searchOpts)
	preferDated(rq, results)
	results = s.rankTables(ctx, rq, results, func(more []SearchResult) []SearchResult {
		return filterLexicalResults(engine.FilterResults(more), searchOpts)
	})
	if activeReranker != nil && searchOpts.UseReranker && len(results) > 0 {
		var rerr error
		results, rerr = rerankStage(ctx, activeReranker, query, results, topK, searchOpts)
		if rerr != nil {
			return nil, rerr
		}
	} else if len(results) > topK {
		results = results[:topK]
	}
	if searchOpts.UseGraphContext && s.graphDB != nil && len(results) > 0 {
		s.enrichWithGraphContext(results)
	}
	return results, nil
}

// isDocumentPassage reports whether a passage's metadata marks it as a
// document (as opposed to source code).
func isDocumentPassage(meta map[string]any) bool {
	if meta == nil {
		return false
	}
	if k, ok := meta["kind"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "doc", "docs", "documentation":
			return true
		case "code":
			return false
		}
	}
	if df, ok := meta["doc_format"].(string); ok && strings.TrimSpace(df) != "" {
		return true
	}
	if ext, ok := meta["ext"].(string); ok && isDocumentExt(ext) {
		return true
	}
	for _, key := range []string{"source", "file"} {
		if path, ok := meta[key].(string); ok && isDocumentExt(filepath.Ext(path)) {
			return true
		}
	}
	return false
}

func isDocumentExt(ext string) bool {
	ext = strings.ToLower(strings.TrimSpace(ext))
	switch ext {
	case ".md", ".txt", ".rst", ".markdown", ".html", ".htm", ".csv":
		return true
	}
	category := DocumentCategory("x" + ext)
	return category == DocCategoryPDF || category == DocCategoryOffice
}

// mergeLexicalFill keeps the widen loop's results (vector or hybrid scored)
// and fills up to topK with lexical pre-selection hits it does not already
// hold, in their BM25 order. The fill is ranked strictly below the weakest
// loop result and carries no vector distance; its raw BM25 scores are not
// comparable with the loop's, so they are mapped onto evenly spaced scores
// under that floor. With a MinScore the mapped scores are held to it too.
func mergeLexicalFill(results, lexical []SearchResult, topK int, minScore float32) []SearchResult {
	if len(results) >= topK || len(lexical) == 0 {
		return results
	}
	seen := make(map[int64]bool, len(results))
	for _, r := range results {
		seen[r.ID] = true
	}
	floor := float32(1)
	if len(results) > 0 {
		floor = results[len(results)-1].Score
	}
	var fill []SearchResult
	for _, r := range lexical {
		if len(results)+len(fill) >= topK {
			break
		}
		if seen[r.ID] {
			continue
		}
		fill = append(fill, r)
	}
	out := results
	for i, r := range fill {
		var sc float32
		if floor > 0 {
			sc = floor * float32(len(fill)-i) / float32(len(fill)+1)
		} else {
			sc = floor - float32(i+1)*1e-3
		}
		if minScore > 0 && sc < minScore {
			break
		}
		r.Score = sc
		r.VectorDistance = nil
		out = append(out, r)
	}
	return out
}

// lexicalOnly answers a search from the lexical index alone (the vector leg is
// unavailable, switched off, or its embedder failed), with the same one-per-file
// and reranking stages as a hybrid search.
func (s *LeannSearcher) lexicalOnly(ctx context.Context, query, rq string, searchOpts SearchConfig, topK, retrieveK int, activeReranker Reranker, filterEngine *MetadataFilterEngine) ([]SearchResult, error) {
	if filterEngine != nil {
		return s.searchLexicalFiltered(ctx, query, rq, searchOpts, topK, retrieveK, activeReranker, filterEngine)
	}
	var results []SearchResult
	for pool := retrieveK; ; pool *= 4 {
		found, err := s.SearchBM25(ctx, rq, pool)
		if err != nil {
			return nil, err
		}
		// Apply the same kind, min_score, include_tests, and graph-context stages
		// as hybrid search so lexical-only and degraded searches honor every option.
		found = filterLexicalResults(found, searchOpts)
		results = mergeCopies(query, found, searchOpts)
		// Look further only when copies left too few results.
		if len(results) == len(found) || len(results) >= topK || len(found) < pool || pool*4 > filterPoolCap {
			break
		}
	}
	if searchOpts.OnePerFile {
		results = onePerFile(results)
	}
	preferDated(rq, results)
	results = s.rankTables(ctx, rq, results, func(more []SearchResult) []SearchResult { return filterLexicalResults(more, searchOpts) })
	if activeReranker != nil && searchOpts.UseReranker && len(results) > 0 {
		var rerr error
		results, rerr = rerankStage(ctx, activeReranker, query, results, topK, searchOpts)
		if rerr != nil {
			return nil, rerr
		}
	} else if len(results) > topK {
		results = results[:topK]
	}
	if searchOpts.UseGraphContext && s.graphDB != nil && len(results) > 0 {
		s.enrichWithGraphContext(results)
	}
	return results, nil
}

// filterLexicalResults applies kind, min_score, and test-file demotion to
// lexical-only / degraded BM25 results.
func filterLexicalResults(results []SearchResult, opts SearchConfig) []SearchResult {
	if opts.Kind == "" && opts.MinScore <= 0 && opts.IncludeTests {
		return results
	}
	out := make([]SearchResult, 0, len(results))
	for _, r := range results {
		if opts.Kind != "" && opts.Kind != "all" {
			isDoc := isDocumentPassage(r.Metadata)
			if opts.Kind == "docs" && !isDoc {
				continue
			}
			if opts.Kind == "code" && isDoc {
				continue
			}
		}
		if opts.MinScore > 0 && r.Score < opts.MinScore {
			continue
		}
		if !opts.IncludeTests {
			if isTest, _ := r.Metadata["is_test"].(bool); isTest {
				r.Score *= 0.7
			}
		}
		out = append(out, r)
	}
	if !opts.IncludeTests {
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].Score > out[j].Score
		})
	}
	return out
}
