package mcp

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"
)

// maxCachedSearchers is the maximum number of searchers to keep in memory.
// When exceeded, the least recently used searcher is evicted.
const maxCachedSearchers = 16

// acquireSearcher returns the cached searcher for name (loading it when
// needed) and a release func the caller must call exactly once when done. A
// searcher replaced or evicted while borrowed stays open until its last
// borrower releases it.
func (s *Server) acquireSearcher(name string) (*gleann.LeannSearcher, func(), error) {
	return s.acquireSearcherCtx(context.Background(), name)
}

// acquireSearcherCtx is acquireSearcher bound to a request context so an
// embedding host can abort a load or leave the request while waiting.
func (s *Server) acquireSearcherCtx(ctx context.Context, name string) (*gleann.LeannSearcher, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Auto-resolve index name if empty using the single SourceDir-aware helper.
	if name == "" {
		name = s.resolveIndexName()
	}
	if name == "" {
		return nil, nil, fmt.Errorf("index name required (%s)", s.listIndexHint())
	}
	if err := gleann.ValidateName(name); err != nil {
		return nil, nil, err
	}

	// Verify index is exposed to MCP
	meta, err := gleann.GetIndexMeta(s.config.IndexDir, name)
	if err == nil {
		if !meta.IsMCPExposed() {
			return nil, nil, fmt.Errorf("access denied: index %q is private and not exposed to MCP", name)
		}
		if tagEnv := os.Getenv("GLEANN_TAGS"); tagEnv != "" {
			matched := false
			for _, t := range strings.Split(tagEnv, ",") {
				if meta.HasTag(t) {
					matched = true
					break
				}
			}
			if !matched {
				return nil, nil, fmt.Errorf("access denied: index %q does not match required tags (%s)", name, tagEnv)
			}
		}
	}
	if s.runtime != nil {
		return s.runtime.AcquireSearcher(ctx, name)
	}

	s.searcherMu.Lock()
	if searcher, ok := s.searchers[name]; ok {
		s.touchLRU(name)
		release := s.retainSearcherLocked(searcher)
		s.searcherMu.Unlock()
		// Another process (a CLI sync or build) may have written to the index
		// since this searcher loaded: one small read decides. A delta-only
		// change (an incremental sync) is absorbed in place; anything else
		// replaces the searcher, which closes when its last borrower releases
		// it.
		change, serr := searcher.Change(ctx)
		if change == gleann.IndexDeltaChanged && serr == nil {
			if rerr := searcher.RefreshDelta(ctx); rerr == nil {
				return searcher, release, nil
			} else {
				serr = rerr
			}
		}
		if change == gleann.IndexUnchanged && serr == nil {
			return searcher, release, nil
		}
		if serr != nil && ctx.Err() != nil {
			release()
			return nil, nil, ctx.Err()
		}
		if serr != nil {
			log.Printf("ℹ️  Index %q freshness check failed (%v); reloading", name, serr)
		}
		release()
		s.retireStale(name, searcher)
	} else {
		s.searcherMu.Unlock()
	}

	curCfg := s.currentConfig()
	embedder := s.currentEmbedder()
	if meta, err := gleann.GetIndexMeta(curCfg.IndexDir, name); err == nil && meta.EmbeddingModel != "" {
		if curCfg.EmbedderResolver != nil {
			if resolved, rerr := curCfg.EmbedderResolver.ResolveEmbedder(ctx, meta.EmbeddingModel, meta.Dimensions); rerr == nil && resolved != nil {
				embedder = resolved
			}
		} else if embedder == nil || embedder.ModelName() != meta.EmbeddingModel {
			// Auto-adapt to the index's embedding model using the configured provider
			embedder = embedding.NewComputer(embedding.OptionsFromConfig(curCfg, meta.EmbeddingModel))
		}
	}

	searcher := gleann.NewSearcher(curCfg, embedder)

	// Configure reranker if enabled via config or environment
	if s.config.SearchConfig.UseReranker || os.Getenv("GLEANN_RERANK") == "1" || os.Getenv("GLEANN_RERANK") == "true" {
		cfg := s.config
		if s.config.SearchConfig.RerankerConfig.Model == "" {
			cfg.SearchConfig.RerankerConfig.Model = os.Getenv("GLEANN_RERANK_MODEL")
		}
		if pEnv := os.Getenv("GLEANN_RERANK_PROVIDER"); pEnv != "" {
			cfg.SearchConfig.RerankerConfig.Provider = gleann.RerankerProvider(pEnv)
		}
		searcher.SetReranker(gleann.NewReranker(gleann.ResolveRerankerConfig(cfg, "")))
	}

	if err := searcher.Load(ctx, name); err != nil {
		return nil, nil, err
	}

	s.searcherMu.Lock()
	// Double-check in case another goroutine loaded the same index concurrently
	if existing, ok := s.searchers[name]; ok {
		s.touchLRU(name)
		release := s.retainSearcherLocked(existing)
		s.searcherMu.Unlock()
		searcher.Close()
		return existing, release, nil
	}

	s.searchers[name] = searcher
	s.searcherLRU = append(s.searcherLRU, name)
	release := s.retainSearcherLocked(searcher)
	toClose := s.enforceCacheBudgetLocked()
	s.searcherMu.Unlock()
	for _, sr := range toClose {
		sr.Close()
	}
	return searcher, release, nil
}

// searcherRef counts the borrowers of a cached searcher. Guarded by
// Server.searcherMu.
type searcherRef struct {
	refs    int
	retired bool // out of the cache: close when refs drops to 0
}

// retainSearcherLocked counts one more borrower of sr and returns the func that
// releases it (extra calls are no-ops). Caller holds s.searcherMu.
func (s *Server) retainSearcherLocked(sr *gleann.LeannSearcher) func() {
	if s.searcherRefs == nil {
		s.searcherRefs = make(map[*gleann.LeannSearcher]*searcherRef)
	}
	ref := s.searcherRefs[sr]
	if ref == nil {
		ref = &searcherRef{}
		s.searcherRefs[sr] = ref
	}
	ref.refs++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.searcherMu.Lock()
			ref.refs--
			closeNow := ref.retired && ref.refs <= 0
			if ref.refs <= 0 {
				delete(s.searcherRefs, sr)
			}
			s.searcherMu.Unlock()
			if closeNow {
				sr.Close()
			}
		})
	}
}

// retireSearcherLocked takes sr out of use: it returns sr when it can be
// closed right away, or nil when a borrower still holds it (the last release
// closes it). Caller holds s.searcherMu and closes the result after unlocking.
func (s *Server) retireSearcherLocked(sr *gleann.LeannSearcher) *gleann.LeannSearcher {
	if sr == nil {
		return nil
	}
	if ref := s.searcherRefs[sr]; ref != nil && ref.refs > 0 {
		ref.retired = true
		return nil
	}
	delete(s.searcherRefs, sr)
	return sr
}

// retireStale removes sr from the cache when it is still the cached searcher
// for name. It closes as soon as its last borrower releases it.
func (s *Server) retireStale(name string, sr *gleann.LeannSearcher) {
	s.searcherMu.Lock()
	var toClose *gleann.LeannSearcher
	if cur, ok := s.searchers[name]; ok && cur == sr {
		delete(s.searchers, name)
		for i, n := range s.searcherLRU {
			if n == name {
				s.searcherLRU = append(s.searcherLRU[:i], s.searcherLRU[i+1:]...)
				break
			}
		}
		toClose = s.retireSearcherLocked(sr)
	}
	s.searcherMu.Unlock()
	if toClose != nil {
		toClose.Close()
	}
}

func (s *Server) searcherBudget() int64 {
	if env := os.Getenv("GLEANN_SEARCHER_CACHE_BUDGET"); env != "" {
		if b, err := gleann.ParseByteSize(env); err == nil {
			return b
		}
	}
	return s.config.SearcherCacheBudget
}

func (s *Server) enforceCacheBudgetLocked() []*gleann.LeannSearcher {
	var toClose []*gleann.LeannSearcher
	for len(s.searchers) > maxCachedSearchers && len(s.searcherLRU) > 1 {
		if sr := s.evictOldest(); sr != nil {
			toClose = append(toClose, sr)
		}
	}

	budget := s.searcherBudget()
	if budget <= 0 {
		return toClose
	}

	totalSize := int64(0)
	for _, sr := range s.searchers {
		if sr != nil {
			totalSize += sr.EstimatedSize()
		}
	}

	for totalSize > budget && len(s.searcherLRU) > 1 {
		oldest := s.searcherLRU[0]
		var size int64
		if sr, ok := s.searchers[oldest]; ok && sr != nil {
			size = sr.EstimatedSize()
		}
		if sr := s.evictOldest(); sr != nil {
			toClose = append(toClose, sr)
		}
		totalSize -= size
	}
	return toClose
}

// touchLRU moves name to the end of the LRU list (most recently used).
// Caller must hold s.searcherMu.
func (s *Server) touchLRU(name string) {
	for i, n := range s.searcherLRU {
		if n == name {
			s.searcherLRU = append(s.searcherLRU[:i], s.searcherLRU[i+1:]...)
			s.searcherLRU = append(s.searcherLRU, name)
			return
		}
	}
}

// evictOldest removes the least recently used searcher from the cache and
// returns it when it can be closed right away (no borrower). Caller must hold
// s.searcherMu and close the result after unlocking.
func (s *Server) evictOldest() *gleann.LeannSearcher {
	if len(s.searcherLRU) == 0 {
		return nil
	}
	oldest := s.searcherLRU[0]
	s.searcherLRU = s.searcherLRU[1:]
	searcher, ok := s.searchers[oldest]
	if !ok {
		return nil
	}
	delete(s.searchers, oldest)
	return s.retireSearcherLocked(searcher)
}

// evictIndex closes and removes any cached searcher and graph database handle for the given index.
func (s *Server) evictIndex(name string) {
	// Always drop MCP's own graph handle even when delegating searchers to a host runtime.
	s.evictGraph(name)
	if s.runtime != nil {
		s.runtime.InvalidateIndex(name)
		return
	}
	s.searcherMu.Lock()
	var toClose *gleann.LeannSearcher
	if searcher, ok := s.searchers[name]; ok {
		toClose = s.retireSearcherLocked(searcher)
		delete(s.searchers, name)
		for i, n := range s.searcherLRU {
			if n == name {
				s.searcherLRU = append(s.searcherLRU[:i], s.searcherLRU[i+1:]...)
				break
			}
		}
	}
	s.searcherMu.Unlock()
	if toClose != nil {
		toClose.Close()
	}
	s.evictGraph(name)
}
