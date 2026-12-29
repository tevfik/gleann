package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// queryExpander returns the HyDE expander for cfg's LLM settings
// (expand_model or the chat model), shared so its cache is reused.
func (s *Server) queryExpander(cfg gleann.Config) *gleann.LLMQueryExpander {
	cc := gleann.DefaultChatConfig()
	if cfg.LLMModel != "" {
		cc.Model = cfg.LLMModel
	}
	if cfg.SearchConfig.ExpandModel != "" {
		cc.Model = cfg.SearchConfig.ExpandModel
	}
	if cfg.LLMProvider != "" {
		cc.Provider = gleann.LLMProvider(cfg.LLMProvider)
	}
	cfg.ApplyChatEndpoint(&cc)
	return s.expanderFor(cc)
}

// maxExpanders bounds the cached expanders: a pass-through client names the model.
const maxExpanders = 32

// expanderFor returns the shared expander of an LLM.
func (s *Server) expanderFor(cc gleann.ChatConfig) *gleann.LLMQueryExpander {
	cc.MaxTokens = 120
	// The key includes a digest of the API key (never the key itself) so a
	// rotated key gets a fresh expander instead of the old credential.
	keySum := sha256.Sum256([]byte(cc.APIKey))
	key := string(cc.Provider) + "|" + cc.BaseURL + "|" + cc.Model + "|" + hex.EncodeToString(keySum[:8])
	s.expanderMu.Lock()
	defer s.expanderMu.Unlock()
	if e, ok := s.expanders[key]; ok {
		return e
	}
	if s.expanders == nil || len(s.expanders) >= maxExpanders {
		s.expanders = map[string]*gleann.LLMQueryExpander{}
	}
	e := gleann.NewLLMQueryExpander(gleann.NullSearcher{}, cc)
	s.expanders[key] = e
	return e
}

type searchRequest struct {
	Query string `json:"query"`
	TopK  int    `json:"top_k,omitempty"`
	// HybridAlpha is a pointer so that 0 (lexical only) differs from absent
	// (the configured weight).
	HybridAlpha         *float32 `json:"hybrid_alpha,omitempty"`
	MinScore            float32  `json:"min_score,omitempty"`
	EfSearch            int      `json:"ef_search,omitempty"`
	RecomputeEmbeddings bool     `json:"recompute_embeddings,omitempty"`
	Rerank              *bool    `json:"rerank,omitempty"`
	RerankModel         string   `json:"rerank_model,omitempty"`
	RerankPool          int      `json:"rerank_pool,omitempty"` // candidates sent to the reranker (default 20 built-in, max(4*top_k, 50) for a server)
	// RerankerConfig overrides the saved reranker settings (base_url, max_doc_chars) for this request.
	RerankerConfig  *rerankerRequest        `json:"reranker_config,omitempty"`
	MetadataFilters []gleann.MetadataFilter `json:"metadata_filters,omitempty"`
	FilterLogic     string                  `json:"filter_logic,omitempty"`
	GraphContext    bool                    `json:"graph_context,omitempty"`
	IncludeTests    bool                    `json:"include_tests,omitempty"`
	Kind            string                  `json:"kind,omitempty"`
	// DateFrom, DateTo and Order search by the dates of the documents
	// (gleann.SearchConfig): a year, a month, a day or a minute each, and newest
	// or oldest. With an order the query may be empty.
	DateFrom string `json:"date_from,omitempty"`
	DateTo   string `json:"date_to,omitempty"`
	Order    string `json:"order,omitempty"`
	// OnePerFile keeps at most one result per source file, widening retrieval
	// first so the surviving hits stay relevant (parity with the CLI's
	// --one-per-file).
	OnePerFile bool `json:"one_per_file,omitempty"`
	// DocPrior enables opt-in document-level prior fusion and title/source/year boost.
	DocPrior bool `json:"doc_prior,omitempty"`
	// DocPriorWeight sets the blend weight in [0, 0.5] when DocPrior is enabled.
	DocPriorWeight *float32 `json:"doc_prior_weight,omitempty"`
	// Fusion selects the hybrid fusion algorithm: "rrf" (default) or "convex" ("cc").
	Fusion string `json:"fusion,omitempty"`
	// AdaptiveAlpha enables query-adaptive lowering of hybrid_alpha.
	AdaptiveAlpha bool `json:"adaptive_alpha,omitempty"`
	// Expand enables HyDE query expansion: the LLM sketches code for the
	// question and the search uses it too (+1-3 s; ignored for identifiers).
	// Absent: the saved setting.
	Expand *bool `json:"expand,omitempty"`
}

// wantExpand is the request's choice of query expansion, else the saved one.
func wantExpand(req *bool, cfg gleann.Config) bool {
	if req != nil {
		return *req
	}
	return cfg.SearchConfig.Expand
}

// validHybridAlpha refuses a request weight outside [0, 1].
func validHybridAlpha(a *float32) error {
	if a != nil && (math.IsNaN(float64(*a)) || *a < 0 || *a > 1) {
		return fmt.Errorf("hybrid_alpha must be between 0 and 1, got %v", *a)
	}
	return nil
}

// validDocPriorWeight refuses a doc_prior_weight outside [0, 0.5].
func validDocPriorWeight(w *float32) error {
	if w != nil && (math.IsNaN(float64(*w)) || *w < 0 || *w > 0.5) {
		return fmt.Errorf("doc_prior_weight must be between 0 and 0.5, got %v", *w)
	}
	return nil
}

// validFusion refuses an unknown hybrid fusion mode.
func validFusion(mode string) error {
	if mode != "" && !gleann.IsValidFusionMode(mode) {
		return fmt.Errorf("fusion must be rrf or convex, got %q", mode)
	}
	return nil
}

// hybridAlphaRequest is the search option for a request's hybrid_alpha:
// none when it is absent (the configured weight applies), else the weight,
// including 0 (lexical only), which used to be ignored.
func hybridAlphaRequest(a *float32) (gleann.SearchOption, bool) {
	if a == nil {
		return nil, false
	}
	return gleann.WithHybridAlpha(*a), true
}

type searchResponse struct {
	Results []gleann.SearchResult `json:"results"`
	Count   int                   `json:"count"`
	QueryMs int64                 `json:"query_ms"`
	// Warnings lists problems with the index that make the results unreliable
	// (for example passage IDs damaged by an older version); see
	// `gleann index repair`.
	Warnings []string `json:"warnings,omitempty"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	var req searchRequest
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
	if err := gleann.ValidateMetadataFilters(req.MetadataFilters); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	logic, err := gleann.ParseFilterLogic(req.FilterLogic)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	searcher, release, err := s.acquireSearcher(r.Context(), name)
	if err != nil {
		writeSearcherError(w, r, name, err)
		return
	}
	defer release()

	start := time.Now()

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
	if len(req.MetadataFilters) > 0 {
		opts = append(opts, gleann.WithMetadataFilter(req.MetadataFilters...))
	}
	if req.FilterLogic != "" {
		opts = append(opts, gleann.WithFilterLogic(logic))
	}
	if req.GraphContext {
		opts = append(opts, gleann.WithGraphContext(true))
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

	// Set up per-request reranker if requested.
	notes := &rerankNotes{}
	cfg := s.cfg()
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
		if req.RerankPool > 0 {
			opts = append(opts, gleann.WithRerankPool(req.RerankPool))
		}
	}

	if cfg := s.cfg(); wantExpand(req.Expand, cfg) {
		opts = append(opts, gleann.WithQueryExpander(s.queryExpander(cfg)))
	}

	var status gleann.SearchStatus // whether this search fell back to BM25
	opts = append(opts, gleann.WithSearchStatus(&status))
	results, err := searcher.Search(r.Context(), req.Query, opts...)
	if errors.Is(err, gleann.ErrIndexChanged) {
		status.Reset()
		// Another process published the index while this query ran: the
		// searcher is stale now, so take a fresh one and run the query once more.
		release()
		if searcher, release, err = s.acquireSearcher(r.Context(), name); err != nil {
			serverMetrics.RecordSearch(time.Since(start), true)
			writeSearcherError(w, r, name, err)
			return
		}
		defer release()
		results, err = searcher.Search(r.Context(), req.Query, opts...)
	}
	if errors.Is(err, gleann.ErrNoDates) {
		// Like an index in an old format: the request is fine, the index has to be
		// rebuilt before it can answer it, and the error says how.
		serverMetrics.RecordSearch(time.Since(start), true)
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		serverMetrics.RecordSearch(time.Since(start), true)
		writeError(w, http.StatusInternalServerError, "search failed: "+err.Error())
		return
	}

	serverMetrics.RecordSearch(time.Since(start), false)

	warnings := searcher.Warnings()
	if lw := status.LexicalWarning(); lw != "" {
		warnings = append(warnings, lw)
	}
	warnings = append(warnings, status.Notices()...)
	warnings = append(warnings, notes.all()...)
	writeJSON(w, http.StatusOK, searchResponse{
		Results:  results,
		Count:    len(results),
		QueryMs:  time.Since(start).Milliseconds(),
		Warnings: warnings,
	})
}
