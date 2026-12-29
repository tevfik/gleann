package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/pkg/gleann"
	"golang.org/x/sync/errgroup"
)

// multiSearchRequest is the request body for POST /api/search.
type multiSearchRequest struct {
	Target      any      `json:"target,omitempty"`  // single string or []string
	Targets     []string `json:"targets,omitempty"` // list of targets
	Index       string   `json:"index,omitempty"`   // single index
	Indexes     []string `json:"indexes,omitempty"` // list of indexes
	Project     string   `json:"project,omitempty"` // project target shorthand
	Query       string   `json:"query"`
	TopK        int      `json:"top_k,omitempty"`
	HybridAlpha *float32 `json:"hybrid_alpha,omitempty"` // nil: configured weight; 0: lexical only
	MinScore    float32  `json:"min_score,omitempty"`
	Rerank      *bool    `json:"rerank,omitempty"`
	RerankModel string   `json:"rerank_model,omitempty"`
	// RerankerConfig overrides the saved reranker settings (base_url, max_doc_chars) for this request.
	RerankerConfig *rerankerRequest        `json:"reranker_config,omitempty"`
	Filters        []gleann.MetadataFilter `json:"metadata_filters,omitempty"`
	FilterLogic    string                  `json:"filter_logic,omitempty"`
	IncludeTests   bool                    `json:"include_tests,omitempty"`
	Kind           string                  `json:"kind,omitempty"`
	OnePerFile     bool                    `json:"one_per_file,omitempty"`
	DateFrom       string                  `json:"date_from,omitempty"` // as in /api/indexes/{name}/search
	DateTo         string                  `json:"date_to,omitempty"`
	Order          string                  `json:"order,omitempty"`
	DocPrior       bool                    `json:"doc_prior,omitempty"`
	DocPriorWeight *float32                `json:"doc_prior_weight,omitempty"`
	Fusion         string                  `json:"fusion,omitempty"`
	AdaptiveAlpha  bool                    `json:"adaptive_alpha,omitempty"`
}

// multiSearchResponse is the response for POST /api/search.
type multiSearchResponse struct {
	Results []gleann.MultiSearchResult `json:"results"`
	Count   int                        `json:"count"`
	QueryMs int64                      `json:"query_ms"`
	// Warnings says when the reranker failed or skipped candidates.
	Warnings []string `json:"warnings,omitempty"`
}

// handleMultiSearch searches across multiple indexes concurrently.
// It enforces client target isolation and index governance:
// - If a target is specified via body, header, or query param, the search is strictly limited to that target.
// - If no target is specified, only public (MCP exposed) and tag-matching indexes are searched.
// - Private indexes are never leaked across tenants or unauthenticated queries.
func (s *Server) handleMultiSearch(w http.ResponseWriter, r *http.Request) {
	var req multiSearchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	dateOpts, err := gleann.DateOptions(req.DateFrom, req.DateTo, req.Order)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Query == "" && req.Order == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	if err := validHybridAlpha(req.HybridAlpha); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validDocPriorWeight(req.DocPriorWeight); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validFusion(req.Fusion); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := gleann.ValidateKind(req.Kind); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := gleann.ValidateMetadataFilters(req.Filters); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	logic, err := gleann.ParseFilterLogic(req.FilterLogic)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// 1. Collect requested target names from body
	var rawTargets []string
	seen := make(map[string]bool)
	add := func(val string) {
		val = strings.TrimSpace(val)
		if val != "" && !seen[val] {
			seen[val] = true
			rawTargets = append(rawTargets, val)
		}
	}

	if req.Target != nil {
		switch v := req.Target.(type) {
		case string:
			for _, part := range strings.Split(v, ",") {
				add(part)
			}
		case []any:
			for _, item := range v {
				if str, ok := item.(string); ok {
					add(str)
				}
			}
		case []string:
			for _, str := range v {
				add(str)
			}
		}
	}
	for _, t := range req.Targets {
		for _, part := range strings.Split(t, ",") {
			add(part)
		}
	}
	if req.Index != "" {
		for _, part := range strings.Split(req.Index, ",") {
			add(part)
		}
	}
	for _, idx := range req.Indexes {
		for _, part := range strings.Split(idx, ",") {
			add(part)
		}
	}
	if req.Project != "" {
		add(req.Project)
	}

	// 2. Client target constraint check (via header or query param)
	clientTarget, err := clientpin.FromRequest(r).Name()
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	if clientTarget != "" {
		if len(rawTargets) == 0 {
			add(clientTarget)
		} else {
			for _, t := range rawTargets {
				if !strings.EqualFold(t, clientTarget) {
					writeError(w, http.StatusForbidden, fmt.Sprintf("access denied: client target is restricted to %q, cannot access index %q", clientTarget, t))
					return
				}
			}
		}
	}

	// 3. Resolve targets and enforce governance
	var resolvedNames []string
	resolvedSeen := make(map[string]bool)
	addResolved := func(name string) {
		if !resolvedSeen[name] {
			resolvedSeen[name] = true
			resolvedNames = append(resolvedNames, name)
		}
	}

	if len(rawTargets) > 0 {
		for _, name := range rawTargets {
			if strings.HasPrefix(name, "@") {
				tagName := strings.TrimPrefix(name, "@")
				tagged, err := gleann.ListIndexesByTag(s.cfg().IndexDir, tagName)
				if err != nil {
					writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to list indexes for tag %q: %v", tagName, err))
					return
				}
				for _, idx := range tagged {
					if s.isIndexAccessibleMeta(&idx) {
						addResolved(idx.Name)
					}
				}
			} else {
				if err := gleann.ValidateName(name); err != nil {
					writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
					return
				}
				meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, name)
				if err != nil {
					switch {
					case len(allowedTags()) > 0:
						// Restricted: a missing or unreadable index looks exactly
						// like a forbidden one; the cause is only logged.
						log.Printf("multi-search: index %q: %v", name, err)
						writeError(w, http.StatusForbidden, fmt.Sprintf("access denied: index %q is private or does not match required tags", name))
					case indexMissing(err):
						writeError(w, http.StatusNotFound, fmt.Sprintf("index %q not found", name))
					default:
						log.Printf("multi-search: index %q: %v", name, err)
						writeError(w, http.StatusInternalServerError, fmt.Sprintf("index %q could not be read", name))
					}
					return
				}
				if !s.isIndexAccessibleMeta(meta) {
					writeError(w, http.StatusForbidden, fmt.Sprintf("access denied: index %q is private or does not match required tags", name))
					return
				}
				addResolved(name)
			}
		}
		if len(resolvedNames) == 0 {
			writeJSON(w, http.StatusOK, multiSearchResponse{
				Results: []gleann.MultiSearchResult{},
				Count:   0,
				QueryMs: 0,
			})
			return
		}
	} else {
		// When no target was requested, find all accessible indexes (public & matching tags)
		indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, idx := range indexes {
			if s.isIndexAccessibleMeta(&idx) {
				addResolved(idx.Name)
			}
		}
		if len(resolvedNames) == 0 {
			writeJSON(w, http.StatusOK, multiSearchResponse{
				Results: []gleann.MultiSearchResult{},
				Count:   0,
				QueryMs: 0,
			})
			return
		}
	}

	var opts []gleann.SearchOption
	if req.TopK > 0 {
		opts = append(opts, gleann.WithTopK(req.TopK))
	}
	if o, ok := hybridAlphaRequest(req.HybridAlpha); ok {
		opts = append(opts, o)
	}
	if req.MinScore > 0 {
		opts = append(opts, gleann.WithMinScore(req.MinScore))
	}
	if len(req.Filters) > 0 {
		opts = append(opts, gleann.WithMetadataFilter(req.Filters...))
	}
	if req.FilterLogic != "" {
		opts = append(opts, gleann.WithFilterLogic(logic))
	}
	notes := &rerankNotes{}
	cfg, _ := s.cfgAndEmbedder()
	useRerank := cfg.SearchConfig.UseReranker
	if req.Rerank != nil {
		useRerank = *req.Rerank
	}
	if useRerank {
		if err := req.RerankerConfig.apply(&cfg, callerIsAdmin(r)); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		rerankerCfg := gleann.ResolveRerankerConfig(cfg, req.RerankModel)
		opts = append(opts, gleann.WithCustomReranker(gleann.NewReranker(rerankerCfg)), gleann.WithRerankWarnings(notes.add))
	}
	if req.IncludeTests {
		opts = append(opts, gleann.WithIncludeTests(true))
	}
	if req.Kind != "" {
		opts = append(opts, gleann.WithKind(req.Kind))
	}
	if req.OnePerFile {
		opts = append(opts, gleann.WithOnePerFile(true))
	}
	opts = append(opts, dateOpts...)
	if req.DocPrior {
		opts = append(opts, gleann.WithDocPrior(true))
	}
	if req.DocPriorWeight != nil {
		opts = append(opts, gleann.WithDocPriorWeight(*req.DocPriorWeight))
	}
	if req.Fusion != "" {
		opts = append(opts, gleann.WithFusion(gleann.NormalizeFusionMode(req.Fusion)))
	}
	if req.AdaptiveAlpha {
		opts = append(opts, gleann.WithAdaptiveAlpha(true))
	}

	start := time.Now()

	type indexResults struct {
		name    string
		results []gleann.SearchResult
		undated error // the index has no dates and the search is by date
	}
	// In the order of the names, not in the order the searches end: results
	// with the same score keep their places from one search to the next.
	allParts := make([]indexResults, len(resolvedNames))

	g, gctx := errgroup.WithContext(r.Context())
	for i, name := range resolvedNames {
		g.Go(func() error {
			searcher, release, err := s.acquireSearcher(gctx, name)
			if err != nil {
				return fmt.Errorf("load index %q: %w", name, err)
			}
			defer release()

			res, err := searcher.Search(gctx, req.Query, opts...)
			if errors.Is(err, gleann.ErrIndexChanged) {
				release()
				searcher, release, err = s.acquireSearcher(gctx, name)
				if err != nil {
					return fmt.Errorf("load index %q: %w", name, err)
				}
				defer release()
				res, err = searcher.Search(gctx, req.Query, opts...)
			}
			if errors.Is(err, gleann.ErrNoDates) {
				allParts[i] = indexResults{name: name, undated: err}
				return nil
			}
			if err != nil {
				return fmt.Errorf("search index %q: %w", name, err)
			}
			allParts[i] = indexResults{name: name, results: res}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("multi-search failed: %v", err))
		return
	}

	// An index without dates is left out of a search by date and named; when none
	// of them has dates there is nothing to answer with.
	var undated []string
	for _, part := range allParts {
		if part.undated != nil {
			undated = append(undated, part.undated.Error())
		}
	}
	if len(undated) > 0 && len(undated) == len(allParts) {
		writeError(w, http.StatusConflict, strings.Join(undated, "; "))
		return
	}

	var results []gleann.MultiSearchResult
	for _, part := range allParts {
		for _, res := range part.results {
			results = append(results, gleann.MultiSearchResult{
				SearchResult: res,
				Index:        part.name,
			})
		}
	}
	searchOpts := cfg.SearchConfig
	for _, opt := range opts {
		opt(&searchOpts)
	}
	results = gleann.MergeMultiSearchCopies(gleann.RankMultiSearch(searchOpts.Order, results, len(allParts), searchOpts.HybridAlpha))
	topK := searchOpts.TopK
	if topK <= 0 {
		topK = 10
	}
	if len(results) > topK {
		results = results[:topK]
	}

	serverMetrics.RecordMultiSearch()

	if results == nil {
		results = []gleann.MultiSearchResult{} // [] in JSON, not null
	}
	writeJSON(w, http.StatusOK, multiSearchResponse{
		Results:  results,
		Count:    len(results),
		QueryMs:  time.Since(start).Milliseconds(),
		Warnings: append(notes.all(), undated...),
	})
}
