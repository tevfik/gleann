package gleann

import (
	"context"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sync/errgroup"
)

// MultiSearchResult wraps a SearchResult with the index it came from.
type MultiSearchResult struct {
	SearchResult
	Index string `json:"index"`
}

// RankMultiSearch ranks the results of several indexes together, best first, or by
// date for a search with an order (RankAcrossIndexes).
func RankMultiSearch(order string, results []MultiSearchResult, indexes int, alpha float32) []MultiSearchResult {
	return RankAcrossIndexes(order, results, func(r *MultiSearchResult) *SearchResult { return &r.SearchResult },
		func(r MultiSearchResult) string { return r.Index }, indexes, alpha)
}

// SearchMultiple searches across multiple indexes concurrently and merges
// results by score. Each result is tagged with the originating index name.
// If names is nil, all indexes in indexDir are searched; a name starting with
// "@" stands for every index with that tag. GLEANN_TAGS limits all three.
//
// This is the search of the machine's owner (`gleann search --all`), so an
// index hidden from MCP agents (`gleann index set <name> --mcp=false`) is
// searched too. The MCP server applies its own visibility check.
func SearchMultiple(ctx context.Context, config Config, embedder EmbeddingComputer, names []string, query string, opts ...SearchOption) ([]MultiSearchResult, error) {
	tagEnv := os.Getenv("GLEANN_TAGS")
	var allowedTags []string
	if tagEnv != "" {
		for _, t := range strings.Split(tagEnv, ",") {
			t = strings.TrimSpace(t)
			if t != "" {
				allowedTags = append(allowedTags, t)
			}
		}
	}

	if len(names) == 0 {
		indexes, err := ListIndexes(config.IndexDir)
		if err != nil {
			return nil, fmt.Errorf("list indexes: %w", err)
		}
		for _, idx := range indexes {
			if len(allowedTags) > 0 && !idx.HasAnyTag(allowedTags) {
				continue
			}
			names = append(names, idx.Name)
		}
	} else {
		var expanded []string
		seen := make(map[string]bool)
		for _, name := range names {
			name = strings.TrimSpace(name)
			if strings.HasPrefix(name, "@") {
				tagName := strings.TrimPrefix(name, "@")
				tagged, err := ListIndexesByTag(config.IndexDir, tagName)
				if err != nil {
					continue
				}
				for _, idx := range tagged {
					if len(allowedTags) > 0 && !idx.HasAnyTag(allowedTags) {
						continue
					}
					if !seen[idx.Name] {
						seen[idx.Name] = true
						expanded = append(expanded, idx.Name)
					}
				}
			} else {
				if meta, err := GetIndexMeta(config.IndexDir, name); err == nil {
					if len(allowedTags) > 0 && !meta.HasAnyTag(allowedTags) {
						continue
					}
				}
				if !seen[name] {
					seen[name] = true
					expanded = append(expanded, name)
				}
			}
		}
		names = expanded
	}

	if len(names) == 0 {
		return nil, nil
	}

	// Fan out searches concurrently.
	type indexResults struct {
		name    string
		results []SearchResult
	}

	// In the order of the names, not in the order the searches end: results
	// with the same score keep their places from one search to the next.
	allParts := make([]indexResults, len(names))

	g, gctx := errgroup.WithContext(ctx)

	for i, name := range names {
		g.Go(func() error {
			searcher := NewSearcher(config, embedder)
			if err := searcher.Load(gctx, name); err != nil {
				return fmt.Errorf("load index %q: %w", name, err)
			}
			defer searcher.Close()

			results, err := searcher.Search(gctx, query, opts...)
			if err != nil {
				return fmt.Errorf("search index %q: %w", name, err)
			}

			allParts[i] = indexResults{name: name, results: results}
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	// Merge and sort by score.
	var merged []MultiSearchResult
	for _, part := range allParts {
		for _, r := range part.results {
			merged = append(merged, MultiSearchResult{
				SearchResult: r,
				Index:        part.name,
			})
		}
	}

	// Apply topK from opts if configured.
	searchOpts := config.SearchConfig
	for _, opt := range opts {
		opt(&searchOpts)
	}
	merged = RankMultiSearch(searchOpts.Order, merged, len(allParts), searchOpts.HybridAlpha)
	if !searchOpts.SeparateCopies {
		merged = MergeMultiSearchCopies(merged)
	}
	topK := searchOpts.TopK
	if topK <= 0 {
		topK = 10
	}
	if len(merged) > topK {
		merged = merged[:topK]
	}

	return merged, nil
}
