package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/internal/textlang"
	"github.com/tevfik/gleann/pkg/retry"
)

// LeannSearcher performs search on built indexes.
// This mirrors Python LEANN's LeannSearcher.
type LeannSearcher struct {
	config   Config
	backend  BackendSearcher
	passages PassageStore
	warnings []string
	meta     IndexMeta
	embedder EmbeddingComputer
	// embBreaker skips a failing query embedder for a cool-down (embed_breaker.go).
	embBreaker embedBreaker
	// embedTimeout overrides the query embedding deadline (0 = embedding_query_timeout,
	// GLEANN_EMBEDDING_QUERY_TIMEOUT or the default); tests set it.
	embedTimeout time.Duration
	// embedCalls counts query embeddings of this searcher; the first may be a cold load.
	embedCalls atomic.Int64
	scorer     Scorer
	// customScorer is set by SetScorer: the caller's scorer (or nil, which
	// disables the lexical leg) replaces the index's own FTS5 lexical index.
	customScorer     bool
	reranker         Reranker
	embServer        EmbeddingServer
	graphDB          GraphDB
	embedderResolver EmbedderResolver
	expander         QueryExpander
	now              func() time.Time // nil: time.Now; tests set it

	langOnce sync.Once
	language string // dominant source language, for query expansion

	loaded          bool
	vectorAvailable bool
	storeFormat     int // 2 once Load opened the index (format 2 is the only format, RFC 004)
	name            string
	estimatedSize   int64

	// fresh is the published state of the format-2 database recorded at Load
	// (freshKnown false when none was recorded); see freshness.go.
	fresh      indexFreshness
	freshKnown bool
	freshMu    sync.Mutex

	// dstate is the delta file and slot counts of the loaded index (RFC 005);
	// nil for a format-1 index or an index without vectors.
	dstate atomic.Pointer[deltaState]
}

// VectorAvailable reports whether a vector index is loaded and available for search.
func (s *LeannSearcher) VectorAvailable() bool {
	return s.vectorAvailable
}

// EstimatedSize returns the estimated resident memory size of the searcher in bytes.
// If an explicit size was set via SetEstimatedSize, that value is returned.
// Otherwise, it computes the sum of the file sizes of the index artifacts on disk.
func (s *LeannSearcher) EstimatedSize() int64 {
	if s == nil {
		return 0
	}
	if s.estimatedSize > 0 {
		return s.estimatedSize
	}
	name := s.name
	if name == "" {
		name = s.meta.Name
	}
	if name == "" {
		return 0
	}
	indexDir := filepath.Join(s.config.IndexDir, name)
	basePath := filepath.Join(indexDir, name)
	var total int64
	exts := []string{".index", ".delta", ".db", ".meta.json", ".db-wal", ".db-shm"}
	for _, ext := range exts {
		if fi, err := os.Stat(basePath + ext); err == nil {
			total += fi.Size()
		}
	}
	return total
}

// SetEstimatedSize overrides the estimated size for testing.
func (s *LeannSearcher) SetEstimatedSize(size int64) {
	if s != nil {
		s.estimatedSize = size
	}
}

// NewSearcher creates a new LeannSearcher.
func NewSearcher(config Config, embedder EmbeddingComputer) *LeannSearcher {
	config = withIndexDefaults(config)
	return &LeannSearcher{
		config:           config,
		embedder:         embedder,
		embedderResolver: config.EmbedderResolver,
	}
}

// SetScorer replaces the index's own FTS5 lexical leg with a custom scorer
// for hybrid search; nil disables the lexical leg. A scorer that is not
// persisted is fed every passage at Load.
func (s *LeannSearcher) SetScorer(scorer Scorer) {
	s.scorer = scorer
	s.customScorer = true
}

// SetReranker sets a reranker for two-stage retrieval.
func (s *LeannSearcher) SetReranker(reranker Reranker) {
	s.reranker = reranker
}

// SetEmbeddingServer sets the embedding server for recomputation during search.
func (s *LeannSearcher) SetEmbeddingServer(server EmbeddingServer) {
	s.embServer = server
}

// SetEmbedderResolver sets the dynamic embedder resolver for per-index models.
func (s *LeannSearcher) SetEmbedderResolver(resolver EmbedderResolver) {
	s.embedderResolver = resolver
}

// Load loads an index for searching.
func (s *LeannSearcher) Load(ctx context.Context, name string) (retErr error) {
	if err := checkPathName(name); err != nil {
		return err
	}
	s.name = name
	// A previous Load (or a Close that already ran) leaves s.graphDB bound to
	// the store handle this Load is about to replace. Reset it up front so the
	// format-2 attachment below always re-opens, and no adapter outlives its
	// store (a stale adapter would query a closed database). Close on the
	// SQLite backend is a no-op because the graph store is owned by the
	// passage store.
	if s.graphDB != nil {
		s.graphDB.Close()
		s.graphDB = nil
	}
	// Likewise the FTS scorer of a previous Load holds its own handle.
	if fts, ok := s.scorer.(*FTSScorer); ok && !s.customScorer {
		_ = fts.Close()
		s.scorer = nil
	}
	// And the passage store of a previous Load: replacing it without a close
	// leaked the database handle (on Windows the index files then cannot be
	// removed or replaced until the process exits).
	if s.passages != nil {
		_ = s.passages.Close()
		s.passages = nil
	}
	indexDir := filepath.Join(s.config.IndexDir, name)
	basePath := filepath.Join(indexDir, name)

	// An old-format index is refused with the migration hint before anything
	// else is read, also when its meta.json is missing.
	if err := CheckStoreFormat(s.config.IndexDir, name); err != nil {
		return err
	}

	// Load metadata.
	metaPath := basePath + ".meta.json"
	metaData, err := os.ReadFile(metaPath)
	if err != nil {
		return metaReadError(name, err)
	}
	// A fresh value, not the previous index's: omitempty fields absent from
	// this JSON would otherwise keep the values of an earlier Load.
	var meta IndexMeta
	if err := json.Unmarshal(metaData, &meta); err != nil {
		return fmt.Errorf("unmarshal metadata: %w", err)
	}
	s.meta = meta

	// Schema version check for backwards compatibility
	expectedVersion := "1.0.0"
	if s.meta.Version != "" && s.meta.Version != expectedVersion {
		log.Printf("⚠  WARNING: Index %q was built with version %q but current runtime expects %q. "+
			"The system will attempt to read it, but if errors occur, please rebuild with: gleann index build %s --docs <dir>",
			name, s.meta.Version, expectedVersion, name)
	}

	// Dynamically resolve dedicated embedder if index specifies an embedding model
	if s.embedderResolver != nil && s.meta.EmbeddingModel != "" {
		needsResolve := s.embedder == nil ||
			s.embedder.ModelName() != s.meta.EmbeddingModel ||
			(s.meta.Dimensions > 0 && s.embedder.Dimensions() > 0 && s.embedder.Dimensions() != s.meta.Dimensions)
		if needsResolve {
			if resolved, err := s.embedderResolver.ResolveEmbedder(ctx, s.meta.EmbeddingModel, s.meta.Dimensions); err == nil && resolved != nil {
				s.embedder = resolved
			}
		}
	}

	// Warn if the current embedding model differs from what was used to build the index.
	if s.embedder != nil && s.meta.EmbeddingModel != "" && s.embedder.ModelName() != "" {
		if !SameEmbeddingModel(s.embedder.ModelName(), s.meta.EmbeddingModel) {
			log.Printf("⚠  WARNING: Index %q was built with embedding model %q (%d dims) "+
				"but current config uses %q — search results will be incorrect! "+
				"To migrate to the new model, run: gleann index rebuild %s --docs <dir>",
				name, s.meta.EmbeddingModel, s.meta.Dimensions, s.embedder.ModelName(), name)
		}
	}

	// EmbeddingGemma-300m vectors that eif computed before it applied the model's Dense layers are in another
	// vector space than the current eif's, and nothing else records which engine built an old index.
	if maybeOldEIFGemma(&s.meta, s.embedder) {
		warnOldEIFGemma(name)
	}

	// Strictly validate embedding dimensions to prevent backend crashes or corruption.
	if !s.meta.LexicalOnly && s.embedder != nil && s.meta.Dimensions > 0 && s.embedder.Dimensions() > 0 && s.embedder.Dimensions() != s.meta.Dimensions {
		return fmt.Errorf("embedding dimension mismatch: index %q expects %d dims (%s), but embedder provides %d dims (%s). Rebuild index: gleann index rebuild %s --docs <dir>",
			name, s.meta.Dimensions, s.meta.EmbeddingModel, s.embedder.Dimensions(), s.embedder.ModelName(), name)
	}

	// Load passages in read-only mode from the SQLite record store. An index
	// in the old store format is refused (*OldFormatError).
	s.loaded = false
	ps, err := OpenPassageStore(basePath, true)
	if err != nil {
		if errors.Is(err, ErrOldStoreFormat) {
			return err
		}
		return fmt.Errorf("load passages: %w", err)
	}
	s.passages = ps
	s.storeFormat = 2
	// Every later failure of this Load releases the store and backend again.
	defer func() {
		if retErr != nil {
			if s.backend != nil {
				_ = s.backend.Close()
				s.backend = nil
			}
			if s.passages != nil {
				_ = s.passages.Close()
				s.passages = nil
			}
			// The format-2 graph adapter shares the passage store's handle,
			// which the close above just released; clear it so a retry
			// reattaches instead of querying the closed store.
			if s.graphDB != nil {
				s.graphDB.Close()
				s.graphDB = nil
			}
			s.loaded = false
		}
	}()
	// The format-2 opener may have rolled an interrupted vector publication
	// forward and synced meta.json (recoverVectorPublication). Re-read the
	// metadata so this Load sees the published state — VectorReady, the
	// generation — instead of the pre-recovery copy read above.
	if s.storeFormat == 2 {
		if metaData, err := os.ReadFile(metaPath); err == nil {
			// Decode into a fresh value: omitempty fields such as
			// lexical_only are absent from the JSON when false, and
			// unmarshalling over the old struct would keep their old value.
			var fresh IndexMeta
			if err := json.Unmarshal(metaData, &fresh); err != nil {
				return fmt.Errorf("unmarshal metadata after recovery: %w", err)
			}
			s.meta = fresh
		}
	}
	// Record the published state before anything is read from it, so a
	// change that lands during this Load is seen as stale afterwards.
	if err := s.recordFreshness(ctx); err != nil {
		return err
	}
	if err := s.passages.Load(); err != nil {
		return fmt.Errorf("load passages: %w", err)
	}

	s.warnings = nil
	s.checkHealth(name)

	// Check if vector index exists and is ready
	indexPath := basePath + ".index"
	s.vectorAvailable = false
	s.dstate.Store(nil)
	if s.backend != nil {
		_ = s.backend.Close()
		s.backend = nil
	}
	if _, err := os.Stat(indexPath); err == nil && !s.meta.LexicalOnly {
		if err := s.loadVectorFiles(ctx, basePath); err != nil {
			return err
		}
		s.vectorAvailable = true
	}

	// The code graph lives in the index's own SQLite database
	// (symbols/edges/doc_nodes tables, RFC 003 sections 3.4 and 3.7), so a
	// format-2 index with graph data gets graph queries in every build
	// including CGO_ENABLED=0, sharing the passage store's connection pools
	// (RFC 003 section 8 step 7). A format-1 index has no code graph; an old
	// <name>_graph Kùzu directory next to it is never read (RFC 004 A3).
	if s.storeFormat == 2 {
		if sp, ok := s.passages.(*storePassages); ok && sp.st != nil {
			gs := graphstore.New(sp.st)
			gs.SetSourceDir(s.meta.SourceDir)
			has, err := gs.HasData()
			if err != nil {
				log.Printf("⚠  WARNING: Checking graph data for index %q failed: %v", name, err)
			} else if has {
				s.graphDB = &sqliteGraphDB{g: gs}
			}
		}
	}

	// The lexical leg is the index's own FTS5 table: the scorer reads
	// <name>.db directly. A custom scorer (or nil, set to disable lexical
	// search) is left untouched.
	if !s.customScorer {
		fts, err := s.openFormat2Scorer(ctx)
		if err != nil {
			return fmt.Errorf("opening the lexical index: %w", err)
		}
		s.scorer = fts
		defer func() {
			// A later step of Load failed: release the database handle, so a
			// retry starts clean.
			if retErr != nil {
				_ = fts.Close()
				s.scorer = nil
			}
		}()
	}

	// A custom scorer that is not persisted is fed every passage.
	// For large corpora, use streaming to avoid loading all passages into RAM.
	if s.scorer != nil {
		if ps, ok := s.scorer.(PersistedScorer); ok && ps.Persisted() {
			// A persisted scorer's index already lives on disk: skip the whole
			// passage scan / AddDocuments build, and MaxBM25Passages does not
			// apply to it (RFC 003 section 3.1). This is what removes the cold
			// open's tokenising pass (IDX-14).
			s.loaded = true
			return nil
		}
		numPassages := s.passages.Count()
		maxBM25 := s.config.SearchConfig.MaxBM25Passages
		if maxBM25 > 0 && numPassages > maxBM25 {
			log.Printf("ℹ️  Corpus has %d passages, BM25 limited to %d (MaxBM25Passages). Using streaming index.",
				numPassages, maxBM25)
		}

		if numPassages > 100_000 {
			// Streaming: build BM25 index without loading all passages into RAM cache.
			log.Printf("ℹ️  Large corpus (%d passages), building BM25 index via streaming...", numPassages)
			indexed := 0
			if err := s.passages.ForEachPassage(func(p Passage) error {
				if maxBM25 > 0 && indexed >= maxBM25 {
					return nil
				}
				s.scorer.AddDocuments([]Passage{p})
				indexed++
				return nil
			}); err != nil {
				return fmt.Errorf("stream passages for BM25: %w", err)
			}
			log.Printf("ℹ️  BM25 index built: %d passages indexed", indexed)
		} else {
			// Small corpus: load all into cache (fast path).
			limit := 0
			if maxBM25 > 0 {
				limit = maxBM25
			}
			if err := s.passages.LoadAllWithLimit(limit); err != nil {
				return fmt.Errorf("load all passages for BM25: %w", err)
			}
			s.scorer.AddDocuments(s.passages.All())
		}
	}

	s.loaded = true
	return nil
}

// Search performs a search and returns results. When another process
// published a new vector generation while the query ran, the result is
// discarded with ErrIndexChanged instead of returning passages resolved
// through renumbered slots (see freshness.go).
func (s *LeannSearcher) Search(ctx context.Context, query string, opts ...SearchOption) ([]SearchResult, error) {
	results, err := s.search(ctx, query, opts...)
	if err != nil {
		return nil, err
	}
	if stale, serr := s.mainChanged(ctx); stale {
		if serr != nil {
			return nil, fmt.Errorf("%w: %v", ErrIndexChanged, serr)
		}
		return nil, ErrIndexChanged
	}
	return results, nil
}

func (s *LeannSearcher) search(ctx context.Context, query string, opts ...SearchOption) ([]SearchResult, error) {
	if !s.loaded {
		return nil, fmt.Errorf("no index loaded; call Load() first")
	}

	// Apply options.
	searchOpts := s.config.SearchConfig
	for _, opt := range opts {
		opt(&searchOpts)
	}

	topK := searchOpts.TopK
	if topK <= 0 {
		topK = 10
	}
	query = s.withTurkishLetters(ctx, s.withDates(ctx, query, searchOpts))
	if f, ok := s.scorer.(*FTSScorer); ok {
		query = store.SpellQueryDates(query, f.analyzer.Language == textlang.Turkish)
	}
	if other, ok := s.otherLanguage(ctx, query, searchOpts); ok {
		rr := searchOpts.CustomReranker
		if rr == nil {
			rr = s.reranker
		}
		results, err := s.searchBoth(ctx, query, other, searchOpts, topK, rr)
		if err != nil {
			return nil, err
		}
		return s.latestFirst(ctx, query, results, searchOpts), nil
	}
	if t, _ := s.translatorFor(query, searchOpts); t == nil {
		s.noteOtherLanguage(ctx, query, searchOpts)
	}
	results, err := s.searchOne(ctx, query, searchOpts)
	if err != nil {
		return nil, err
	}
	return s.latestFirst(ctx, query, results, searchOpts), nil
}

// minCandidates is the fewest candidates of the first stage: those of a search for ten
// results. The steps after it (dates, rows, words that stand together) can only move up
// what is there, and five results were not the first five of ten.
const minCandidates = 20

// searchOne is one search with one query.
func (s *LeannSearcher) searchOne(ctx context.Context, query string, searchOpts SearchConfig) ([]SearchResult, error) {
	topK := searchOpts.TopK
	if topK <= 0 {
		topK = 10
	}

	// When reranking is enabled, fetch more candidates from stage-1
	// so the reranker has a richer pool to work with.
	activeReranker := searchOpts.CustomReranker
	if activeReranker == nil {
		activeReranker = s.reranker
	}

	retrieveK := max(topK*2, minCandidates)
	if activeReranker != nil && searchOpts.UseReranker {
		retrieveK = topK * 4
		if retrieveK < 50 {
			retrieveK = 50
		}
		// RerankPool only limits how many candidates reach the reranker;
		// the first stage keeps its wide lists. Narrowing the dense and
		// BM25 lists to the pool size lowers the quality of the pool
		// itself (gleann benchmark: MiniLM rerank of the top 20 gave MRR
		// 0.535 with 20-wide lists vs 0.58 with 50-wide lists).
		if searchOpts.RerankPool > 0 {
			retrieveK = max(retrieveK, searchOpts.RerankPool, topK)
		}
	}
	if searchOpts.OnePerFile && retrieveK < topK*4 {
		retrieveK = topK * 4
	}
	if len(searchOpts.MetadataFilters) > 0 {
		if retrieveK < topK*4 {
			retrieveK = topK * 4
		}
		if retrieveK < 50 {
			retrieveK = 50
		}
	}

	// Text used for embedding and BM25 (query + HyDE expansion when
	// enabled). Symbol boosts and the reranker keep the original query.
	// A translation replaces the query, for the reranker too.
	var rq string
	if t, ok := s.translateForeign(ctx, query, searchOpts); ok {
		searchOpts.Status.markTranslated(t)
		query, rq = t, t
	} else if rq = s.retrievalQuery(ctx, query, searchOpts); rq == query {
		rq = s.correctSpelling(ctx, query, searchOpts)
		query = rq
	}

	// Metadata filters (WP-2.5): the widen-until-k loop below runs first for
	// both store formats — it is cheap and answers the common case. Only when
	// it stops at filterPoolCap with fewer than k results does a format-2
	// index fall back to an exact SQL pre-selection (see searchPreselected).
	var filterEngine *MetadataFilterEngine
	if len(searchOpts.MetadataFilters) > 0 {
		filterEngine = NewMetadataFilterEngine(searchOpts.MetadataFilters)
		if searchOpts.FilterLogic != "" {
			filterEngine.Logic = searchOpts.FilterLogic
		}
	}

	// Fallback to pure lexical search if vector backend is not available or lexical-only search is requested
	if !s.vectorAvailable || s.backend == nil || searchOpts.HybridAlpha == 0.0 {
		return s.lexicalOnly(ctx, query, rq, searchOpts, topK, retrieveK, activeReranker, filterEngine)
	}

	// Compute query embedding.
	if s.embedder == nil {
		return s.lexicalOnly(ctx, query, rq, searchOpts, topK, retrieveK, activeReranker, filterEngine)
	}
	// degrade answers this search from the lexical index and tells the caller
	// (WithSearchStatus) that it did.
	degrade := func(reason string) ([]SearchResult, error) {
		if searchOpts.Status != nil {
			searchOpts.Status.markLexical(reason)
		}
		return s.lexicalOnly(ctx, query, rq, searchOpts, topK, retrieveK, activeReranker, filterEngine)
	}
	// A recent embedder failure: skip the embedder until the cool-down is over.
	embedOK, embedProbe := true, false
	if s.scorer != nil {
		embedOK, embedProbe = s.embBreaker.allow()
	}
	if !embedOK {
		return degrade(s.embBreaker.reason())
	}
	// The query waits for the embedder only so long: a hung or black-holed
	// server must not hold every search for its whole deadline. An in-process
	// embedder (eif, native) cannot be cancelled, so it gets no deadline.
	ectx, ecancel := ctx, context.CancelFunc(func() {})
	inProc := false
	if ip, ok := s.embedder.(interface{ InProcess() bool }); ok {
		inProc = ip.InProcess()
	}
	if !inProc {
		embedTimeout := s.embedTimeout
		if embedTimeout <= 0 {
			embedTimeout = ResolveEmbeddingQueryTimeout(s.config.EmbeddingQueryTimeout)
		}
		ectx, ecancel = context.WithTimeout(ctx, embedTimeout)
	}
	// The first query embedding of a searcher may include loading the model
	// (a cold Ollama, a big model): a deadline that fires then only makes this
	// search fall back, it does not mark the embedder down.
	cold := s.embedCalls.Add(1) == 1
	queryEmb, err := s.embedder.ComputeSingle(ectx, s.meta.QueryPrefix+rq) // the prefix the index was built for
	deadlineHit := ectx.Err() != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)
	ecancel()
	if err != nil {
		if s.scorer != nil {
			switch {
			case ctx.Err() != nil:
				// The caller gave up first: no verdict on the embedder.
				s.embBreaker.abort(embedProbe)
			case deadlineHit && cold:
				// Possibly a cold model load: this search only falls back.
				s.embBreaker.abort(embedProbe)
				log.Printf("⚠  Query embedding took longer than %s on its first call (model still loading?); this search uses pure BM25 retrieval", ResolveEmbeddingQueryTimeout(s.config.EmbeddingQueryTimeout))
			case retry.IsAvailabilityFailure(err):
				s.embBreaker.failure(err, embedProbe)
			default:
				// A request-level error (a bad query, a wrong key or model):
				// this search falls back, the embedder is not marked down.
				s.embBreaker.abort(embedProbe)
				log.Printf("⚠  Embedder error (%v); this search uses pure BM25 retrieval", err)
			}
			return degrade(fmt.Sprintf("embedder error: %v", err))
		}
		return nil, fmt.Errorf("compute query embedding: %w", err)
	}
	s.embBreaker.success()

	// A query vector of the wrong size makes DiskANN panic and HNSW return
	// meaningless results (C-07).
	if s.meta.Dimensions > 0 && len(queryEmb) != s.meta.Dimensions {
		return nil, fmt.Errorf("query embedding has %d dimensions but index was built with %d (model %q); use the index's embedding model or rebuild the index",
			len(queryEmb), s.meta.Dimensions, s.meta.EmbeddingModel)
	}

	// Widen-until-k (WP-2.5): with metadata filters a single retrieveK
	// retrieval leaves fewer than k results when the filter is selective, so
	// the candidate pool grows (nextFilterPool) until k results pass the filter, every
	// pre-selected match has been examined, both retrieval legs are
	// exhausted, or the pool reaches filterPoolCap. Without filters the loop
	// runs once with the original retrieveK; only when many of the results are
	// copies of each other does it look for more.
	pool := retrieveK
	var results []SearchResult
	var candidateCount, preFilterCount, passedCount int
	hitCap := false
	// Exact scoring of a filter's few matches (filterFewMatches) needs the
	// query vector and a backend that scores explicit IDs; without them the
	// loop widens as before.
	_, idScorer := s.backend.(VectorIDScorer)
	canScoreExact := idScorer && queryEmb != nil && searchOpts.HybridAlpha > 0
	exactTried, scoredExactly, keywords := false, false, false
	// Vector score normalizer, fixed at the first round that returned vector
	// candidates (pool == retrieveK). Widening the pool must not change a
	// passage's score, so every later round (and the pre-selection fallback)
	// reuses it instead of the wider pool's bounds.
	var normState vectorNormState
	dst := s.dstate.Load() // one state for the whole query, whatever a refresh does meanwhile
	for {
		// Vector search. With dead slots the backend is asked for more hits,
		// so that about pool remain once the dead ones are dropped.
		var ids []int64
		var distances []float32
		fetch := overfetch(pool, dst)
		for {
			ids, distances, err = s.vectorSearch(ctx, queryEmb, fetch)
			if err != nil {
				return nil, fmt.Errorf("vector search: %w", err)
			}
			returned := len(ids)
			if ids, distances, err = s.mergeDeltaHits(ctx, dst, queryEmb, ids, distances, pool, fetch); err != nil {
				return nil, fmt.Errorf("vector search: %w", err)
			}
			// The over-fetch assumes the dead slots are spread evenly. When
			// they were not and fewer than pool hits survived although the
			// backend still had more, ask for more.
			capFetch := max(pool, filterPoolCap)
			if dst == nil || dst.dead == 0 || len(ids) >= pool || returned < fetch || fetch >= capFetch {
				break
			}
			fetch = min(fetch*2, capFetch)
		}

		// Raw distances, kept on the results for ranking several indexes together (FuseAcrossIndexes).
		rawDistances := make(map[int64]float32, len(ids))
		for i, id := range ids {
			rawDistances[id] = distances[i]
		}

		// Convert distances to cosine-like scores (higher = better).
		vectorScores := make(map[int64]float32, len(ids))
		normState.init(distances, s.distanceMetric())
		for i, id := range ids {
			vectorScores[id] = normState.score(distances[i])
		}

		// Hybrid search with BM25 (RRF by default, optional convex combination)
		alpha, fusion, byKeywords := s.queryFusion(query, rq, searchOpts)
		keywords = byKeywords

		// If BM25 scorer is configured and alpha < 1.0, perform full-corpus lexical retrieval
		var bm25IDs []int64
		bm25Raw := map[int64]float32{}
		if s.scorer != nil && alpha < 1.0 {
			if topKScorer, ok := s.scorer.(TopKScorer); ok {
				var bm25Scores []float32
				bm25IDs, bm25Scores = topKScorer.TopK(rq, pool)
				for i, id := range bm25IDs {
					if i < len(bm25Scores) {
						bm25Raw[id] = bm25Scores[i]
					}
				}
			}
		}

		finalScores := fuseHybridScores(fusion, alpha, ids, rawDistances, bm25IDs, bm25Raw, vectorScores)

		results = s.buildBoostedResults(query, rq, searchOpts, finalScores, rawDistances, bm25Raw)
		results = applyDocPrior(query, results, searchOpts)

		candidateCount = len(finalScores)
		preFilterCount = len(results)

		// Apply metadata filters if configured (BEFORE topK truncation).
		if filterEngine != nil {
			results = filterEngine.FilterResults(results)
		}
		// Matches before the one-per-file collapse: the pass rate behind
		// the few-matches estimate (filterFewMatches).
		passedCount = len(results)
		results = mergeCopies(query, results, searchOpts)
		copies := len(results) < passedCount

		if searchOpts.OnePerFile {
			results = onePerFile(results)
		}

		if filterEngine == nil && !copies {
			break // unfiltered: one retrieval, unless copies left too few results
		}
		// Few matches: k approximate results from a widened pool are not
		// necessarily the true top-k among them, so score the matches
		// exactly (once). When that cannot run (pruned embeddings, more rows
		// than estimated) the loop goes on as before.
		if canScoreExact && !exactTried && filterEngine != nil {
			if few, tablePass := s.filterFewMatches(passedCount, preFilterCount); few {
				exactTried = true
				if pre, _, ok := s.searchPreselectedLimitNorm(ctx, query, rq, queryEmb, searchOpts, topK, filterEngine, normState, 2*filterExactMax, true, tablePass); ok {
					results, scoredExactly = pre, true
					break
				}
			}
		}
		if len(results) >= topK {
			break // k results pass the filter
		}
		if len(ids) < pool && len(bm25IDs) < pool {
			break // both legs returned fewer than requested: the index is exhausted
		}
		next := nextFilterPool(pool, len(results), preFilterCount, topK)
		if next <= pool {
			hitCap = true
			break // the cap bounds the work
		}
		pool = next
	}

	// Exact pre-selection fallback (WP-2.5): the loop hit the pool cap with
	// fewer than k results — a highly selective filter whose matches rank deep.
	// On a format-2 index, pre-select the matching IDs in SQL and score only
	// those; otherwise the loop's result stands.
	// (A filter whose matches are few was already scored exactly in the loop.)
	if !scoredExactly && hitCap && len(results) < topK && filterEngine != nil && s.storeFormat == 2 {
		if pre, exact, ok := s.searchPreselectedLimitNorm(ctx, query, rq, queryEmb, searchOpts, topK, filterEngine, normState, filterPreselectCap, false, true); ok {
			if exact {
				results = pre
			} else {
				results = mergeLexicalFill(results, pre, topK, searchOpts.MinScore)
			}
		}
	}

	if candidateCount > 0 && preFilterCount == 0 && searchOpts.MinScore == 0 && searchOpts.Kind == "" {
		log.Printf("⚠  WARNING: Index %q backend returned candidate vectors, but none were found in the passages database! The index is desynchronized. Run: gleann index rebuild %s", s.meta.Name, s.meta.Name)
	}

	reranking := activeReranker != nil && searchOpts.UseReranker
	size := topK
	if reranking {
		size = rerankPool(activeReranker, topK, searchOpts)
	}
	results = seatLexical(results, size)
	preferDated(rq, results)
	results = s.rankTables(ctx, rq, results, func(more []SearchResult) []SearchResult {
		if filterEngine != nil {
			more = filterEngine.FilterResults(more)
		}
		return filterLexicalResults(more, searchOpts)
	})
	if keywords {
		markKeywords(results)
	}

	// Truncate to topK if not reranking (reranker handles topK internally).
	if reranking {
		var rerr error
		results, rerr = rerankStage(ctx, activeReranker, query, results, topK, searchOpts)
		if rerr != nil {
			return nil, rerr
		}
	} else if len(results) > topK {
		results = results[:topK]
	}
	s.fillDistances(ctx, queryEmb, results)

	// Graph-augmented search: enrich results with caller/callee context.
	if searchOpts.UseGraphContext && s.graphDB != nil {
		s.enrichWithGraphContext(results)
	}

	return results, nil
}

// fillDistances adds the vector distance of the results that only the lexical leg
// found, so that they can be ranked together with those of other indexes
// (FuseAcrossIndexes). An index that cannot score single passages leaves them out.
func (s *LeannSearcher) fillDistances(ctx context.Context, queryEmb []float32, results []SearchResult) {
	vd, ok := s.backend.(VectorIDScorer)
	if !ok || queryEmb == nil {
		return
	}
	if dst := s.dstate.Load(); dst != nil && dst.delta.Len() > 0 {
		vd = deltaScorer{main: vd, delta: dst.delta}
	}
	var at []int
	var ids []int64
	for i, r := range results {
		if r.VectorDistance == nil && r.ID >= 0 {
			at, ids = append(at, i), append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	if dists, err := vd.VectorDistances(ctx, queryEmb, ids); err == nil && len(dists) == len(ids) {
		for i := range dists {
			results[at[i]].VectorDistance = &dists[i]
		}
	}
}

// vectorSearch runs the vector leg against the main file: through the
// recomputation server when one runs, through the memory-mapped graph with an
// ad-hoc recomputer otherwise, or against stored embeddings.
func (s *LeannSearcher) vectorSearch(ctx context.Context, queryEmb []float32, fetch int) ([]int64, []float32, error) {
	if s.embServer != nil && s.embServer.IsRunning() {
		// Use dedicated recomputation server if available
		return s.backend.SearchWithRecompute(ctx, queryEmb, fetch, s.embServer.ComputeEmbeddings)
	}
	if _, isMmap := s.backend.(MmapBackendSearcher); isMmap {
		// If using Mmap Searcher but no dedicated embServer, create an ad-hoc recomputer
		// so that the graph can traverse locally.
		adHocRecompute := func(ctx context.Context, targetIDs []int64) ([][]float32, error) {
			// A dead slot (its passage was removed or replaced) has no
			// text to embed: it gets a nil vector, which the graph
			// traversal skips, instead of the embedding of "".
			out := make([][]float32, len(targetIDs))
			texts := make([]string, 0, len(targetIDs))
			at := make([]int, 0, len(targetIDs))
			for i, id := range targetIDs {
				if passage, pErr := s.passages.Get(id); pErr == nil {
					texts = append(texts, embedText(s.meta.NamesEmbedded, itemSource(passage.Metadata), passage.Text))
					at = append(at, i)
				}
			}
			if len(texts) == 0 {
				return out, nil
			}
			vecs, cErr := s.embedder.Compute(ctx, withPrefix(s.meta.PassagePrefix, texts)) // as the index was built
			if cErr != nil {
				return nil, cErr
			}
			if len(vecs) != len(texts) {
				return nil, fmt.Errorf("embedder returned %d vectors for %d texts", len(vecs), len(texts))
			}
			for j, i := range at {
				out[i] = vecs[j]
			}
			return out, nil
		}
		// HNSW/mmap passes context natively if we wrapper it or we just ignore the inner errors.
		return s.backend.SearchWithRecompute(ctx, queryEmb, fetch, adHocRecompute)
	}
	// Standard RAM search with stored embeddings.
	return s.backend.Search(ctx, queryEmb, fetch)
}

// Close releases resources.
func (s *LeannSearcher) Close() error {
	var errs []error
	if s.backend != nil {
		if err := s.backend.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.passages != nil {
		if err := s.passages.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.graphDB != nil {
		s.graphDB.Close()
		s.graphDB = nil
	}
	// The index's FTS scorer was put in place by Load; release it so a later
	// Load on this searcher opens a fresh one.
	if fts, ok := s.scorer.(*FTSScorer); ok && !s.customScorer {
		if err := fts.Close(); err != nil {
			errs = append(errs, err)
		}
		s.scorer = nil
	}
	if len(errs) > 0 {
		return fmt.Errorf("close errors: %v", errs)
	}
	return nil
}

// Meta returns the index metadata.
func (s *LeannSearcher) Meta() IndexMeta {
	return s.meta
}

// SetMeta updates the in-memory metadata.
func (s *LeannSearcher) SetMeta(meta IndexMeta) {
	s.meta = meta
}

// GraphDB returns the underlying Graph DB connection, or nil if none exists.
func (s *LeannSearcher) GraphDB() GraphDB {
	return s.graphDB
}

// PassageManager returns the internal passage store containing all indexed
// chunks (the SQLite record store).
func (s *LeannSearcher) PassageManager() PassageStore {
	return s.passages
}

func (s *LeannSearcher) Backend() BackendSearcher {
	return s.backend
}

// Warnings returns what Load found wrong with the index that searching will
// not fix: results from it may be wrong or incomplete. They are also logged.
func (s *LeannSearcher) Warnings() []string {
	return append([]string(nil), s.warnings...)
}

// SetEmbedderCooldown sets how long a failing query embedder is skipped before
// one search probes it again (default 20 s; d <= 0 restores the default).
func (s *LeannSearcher) SetEmbedderCooldown(d time.Duration) {
	s.embBreaker.mu.Lock()
	s.embBreaker.cooldown = d
	s.embBreaker.mu.Unlock()
}

// checkHealth records a warning for an index whose passage IDs have gaps.
// Older versions left such indexes behind after updating a changed or deleted
// file in place: vectors are addressed by position, so after a gap they point
// at the wrong passages and a search returns the wrong text or too few hits,
// without any error. The check reads only the passage store's key count and last
// key, so it costs nothing per load.
func (s *LeannSearcher) checkHealth(name string) {
	if s.meta.LexicalOnly || !s.meta.VectorReady {
		return // no vectors, nothing is addressed by position
	}
	count, maxID, err := s.passages.idSpan()
	if err != nil || count == 0 {
		return
	}
	dense := int64(count) == maxID+1
	if s.storeFormat == 2 {
		// The slot span alone can look contiguous while passages without a
		// slot exist (their count fills the gap in the span); the store's
		// dense check counts them too, so ask it instead of trusting the span.
		if d, derr := s.passages.IsDense(); derr == nil {
			dense = d
		}
	}
	if dense {
		return
	}
	msg := fmt.Sprintf("index %q is damaged: its passage IDs are not contiguous (%d passages, highest ID %d), "+
		"so vectors may be attached to the wrong passages and results may be wrong or incomplete. "+
		"Repair it with: gleann index repair %s", name, count, maxID, name)
	s.warnings = append(s.warnings, msg)
	log.Printf("⚠  WARNING: %s", msg)
}

// SameEmbeddingModel compares embedding model names loosely: an index records
// the name it was built with, while the configured model may be given as a
// path or with a .gguf suffix.
func SameEmbeddingModel(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(filepath.Base(strings.TrimSpace(s)))
		return strings.TrimSuffix(s, ".gguf")
	}
	return norm(a) == norm(b)
}

// Embedder returns the embedding model resolved for the loaded index
// (nil for lexical-only searchers).
func (s *LeannSearcher) Embedder() EmbeddingComputer {
	return s.embedder
}

// IndexPath returns the directory that holds the loaded index's files.
func (s *LeannSearcher) IndexPath() string {
	return filepath.Join(s.config.IndexDir, s.meta.Name)
}
