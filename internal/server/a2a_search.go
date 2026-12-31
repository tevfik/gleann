package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"sync"

	"github.com/tevfik/gleann/pkg/gleann"
)

// a2aIndexes returns the indexes a skill works on when none is named: all the
// client may see.
func (s *Server) a2aIndexes() ([]string, error) {
	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err != nil || len(indexes) == 0 {
		return nil, errors.New("no indexes available; build one with 'gleann index build'")
	}
	var names []string
	for i := range indexes {
		if s.isIndexAccessibleMeta(&indexes[i]) {
			names = append(names, indexes[i].Name)
		}
	}
	return names, nil
}

// indexesSearcher searches several indexes of the server as one. An index that
// cannot be searched is left out, with a line in the log; when that goes for
// all of them, the search fails.
type indexesSearcher struct {
	s     *Server
	names []string
}

func (m indexesSearcher) Close() error { return nil }

func (m indexesSearcher) Search(ctx context.Context, query string, opts ...gleann.SearchOption) ([]gleann.SearchResult, error) {
	parts := make([][]gleann.SearchResult, len(m.names))
	errs := make([]error, len(m.names))
	var wg sync.WaitGroup
	for i, name := range m.names {
		wg.Go(func() { parts[i], errs[i] = m.searchOne(ctx, name, query, opts) })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cfg := m.s.cfg().SearchConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	var all []gleann.SearchResult
	searched := 0
	for i, name := range m.names {
		if errs[i] != nil {
			log.Printf("a2a: search of index %q left out: %v", name, errs[i])
			continue
		}
		searched++
		for _, r := range parts[i] {
			r.Metadata = maps.Clone(r.Metadata)
			if r.Metadata == nil {
				r.Metadata = map[string]any{}
			}
			r.Metadata["_index"] = name // as gleann.MultiSearcher does
			all = append(all, r)
		}
	}
	if searched == 0 {
		return nil, fmt.Errorf("none of %d indexes could be searched: %w", len(m.names), errors.Join(errs...))
	}
	all = gleann.OrderAcrossIndexes(cfg.Order, gleann.FuseAcrossIndexes(all, searched, cfg.HybridAlpha))
	ranked := make([]gleann.MultiSearchResult, len(all))
	for i, r := range all {
		name, _ := r.Metadata["_index"].(string)
		ranked[i] = gleann.MultiSearchResult{SearchResult: r, Index: name}
	}
	if !cfg.SeparateCopies {
		ranked = gleann.MergeMultiSearchCopies(ranked)
	}
	topK := cfg.TopK
	if topK <= 0 {
		topK = 10
	}
	topK = gleann.FilledTopK(opts, len(ranked), topK, func(i int) int { return len(ranked[i].Text) })
	out := make([]gleann.SearchResult, 0, min(topK, len(ranked)))
	for _, r := range ranked[:min(topK, len(ranked))] {
		out = append(out, r.SearchResult)
	}
	return out, nil
}

func (m indexesSearcher) searchOne(ctx context.Context, name, query string, opts []gleann.SearchOption) ([]gleann.SearchResult, error) {
	for attempt := 0; ; attempt++ {
		searcher, release, err := m.s.acquireSearcher(ctx, name)
		if err != nil {
			return nil, err
		}
		results, err := searcher.Search(ctx, query, opts...)
		release()
		if attempt == 0 && errors.Is(err, gleann.ErrIndexChanged) {
			continue
		}
		return results, err
	}
}
