package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/modelmarks"
	"github.com/tevfik/gleann/internal/retrieval"
	"github.com/tevfik/gleann/pkg/gleann"
)

type retrievePayload struct {
	Passages []retrieval.Passage `json:"passages"`
	// Intro is the text that the proxy puts before the passages for this question: what
	// they are, and the language to answer in. Only gleann serve has it, and only when
	// there are passages.
	Intro   string             `json:"intro,omitempty"`
	Context string             `json:"context"`
	Sources []retrieval.Source `json:"sources"`
	Skipped []retrieveSkip     `json:"skipped_indexes,omitempty"`
}

type retrieveSkip struct {
	Index  string `json:"index"`
	Reason string `json:"reason"`
}

func (s *Server) buildRetrieveTool() mcp.Tool {
	return mcp.NewTool("gleann_retrieve",
		mcp.WithDescription("Retrieve passages using the same ranking, cover, context-block formatting and source ordering as the REST proxy. Supports multiple indexes (or @tag), per-call top_k, hybrid_alpha, min_score, max_context_chars, cover thresholds, rerank options and an optional retrieval_query. Returns structured passages, the exact injectable context block, ordered sources and skipped indexes; from gleann serve also intro, the text to put before the block in a prompt."),
		mcp.WithArray("indexes", mcp.Required(), mcp.Description("Index names or @tag collections to search"), mcp.Items(map[string]any{"type": "string"})),
		mcp.WithString("query", mcp.Required(), mcp.Description("Question or query text")),
		mcp.WithString("retrieval_query", mcp.Description("Optional query sent to retrieval instead of query")),
		mcp.WithArray("earlier_questions", mcp.Description("What the user asked before query in this conversation, oldest first; it says what a follow-up question is about"), mcp.Items(map[string]any{"type": "string"})),
		mcp.WithNumber("top_k", mcp.Description("Maximum passages in the context for multi-index retrieval (default: configured top_k or 10)")),
		mcp.WithNumber("hybrid_alpha", mcp.Description("Vector vs BM25 weight in [0,1]; 0 = lexical only, 1 = vector only")),
		mcp.WithNumber("min_score", mcp.Description("Minimum score threshold")),
		mcp.WithNumber("max_context_chars", mcp.Description("Character budget for the numbered context block; 0 = no limit")),
		mcp.WithBoolean("cover", mcp.Description("Enable multi-index cover selection (default: proxy_cover config)")),
		mcp.WithNumber("cover_margin", mcp.Description("Cover vector distance margin")),
		mcp.WithNumber("cover_share", mcp.Description("Cover minimum BM25 share of the best score")),
		mcp.WithNumber("cover_floor", mcp.Description("Cover minimum BM25 floor")),
		mcp.WithBoolean("include_tests", mcp.Description("Include test files without demotion")),
		mcp.WithString("kind", mcp.Description("Filter by content type: all, code, docs")),
		mcp.WithString("date_from", mcp.Description(dateFromProperty["description"].(string))),
		mcp.WithString("date_to", mcp.Description(dateToProperty["description"].(string))),
		mcp.WithString("order", mcp.Description(orderProperty["description"].(string)), mcp.Enum("newest", "oldest")),
		mcp.WithBoolean("rerank", mcp.Description("Enable reranking")),
		mcp.WithString("rerank_model", mcp.Description("Optional reranker model; implies rerank=true")),
		mcp.WithNumber("rerank_pool", mcp.Description("Candidates sent to the reranker")),
		mcp.WithNumber("max_tokens", mcp.Description("Optional token budget (minimum 32)")),
		mcp.WithArray("filters", mcp.Description("Optional metadata filter conditions"), mcp.Items(map[string]any{"type": "object"})),
		mcp.WithString("filter_logic", mcp.Description("Logic to combine filters: and or or (default: and)")),
		withOutputSchema[retrievePayload](),
	)
}

func jsonFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func parseRetrieveIndexes(args map[string]any) ([]string, error) {
	v, ok := args["indexes"]
	if !ok || v == nil {
		return nil, errors.New("indexes is required")
	}
	var raw []string
	switch x := v.(type) {
	case []any:
		for _, it := range x {
			s, ok := it.(string)
			if !ok {
				return nil, errors.New("indexes must be an array of strings")
			}
			raw = append(raw, s)
		}
	case []string:
		raw = append(raw, x...)
	case string:
		raw = append(raw, strings.Split(x, ",")...)
	default:
		return nil, errors.New("indexes must be an array of strings")
	}
	var out []string
	seen := make(map[string]bool)
	for _, n := range raw {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, errors.New("indexes is required")
	}
	return out, nil
}

func (s *Server) expandRetrieveIndexes(ctx context.Context, raw []string) ([]string, error) {
	var out []string
	seen := make(map[string]bool)
	for _, name := range raw {
		if strings.HasPrefix(name, "@") {
			tag := strings.TrimPrefix(name, "@")
			indexes, err := gleann.ListIndexes(s.currentConfig().IndexDir)
			if err != nil {
				return nil, err
			}
			found := false
			for _, idx := range indexes {
				if docIndexAllowed(ctx, &idx) == nil && idx.HasTag(tag) {
					found = true
					if !seen[idx.Name] {
						seen[idx.Name] = true
						out = append(out, idx.Name)
					}
				}
			}
			if !found {
				return nil, fmt.Errorf("no accessible index found with tag %q", name)
			}
			continue
		}
		if err := gleann.ValidateName(name); err != nil {
			return nil, err
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out, nil
}

func retrieveSkipReason(err error, searching bool) string {
	switch {
	case errors.Is(err, gleann.ErrOldStoreFormat):
		return "old store format; run: gleann index migrate"
	case gleann.IsStoreBusy(err):
		return "busy; retry"
	case errors.Is(err, gleann.ErrNoDates):
		return "no dates; run: gleann index rebuild"
	case searching:
		return "search failed"
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, gleann.ErrIndexNotFound):
		return "not found"
	default:
		return "could not be loaded"
	}
}

func (s *Server) retrieveSearchOptions(args map[string]any) ([]gleann.SearchOption, int, error) {
	var opts []gleann.SearchOption
	cfg := s.currentConfig()
	if v, ok := args["top_k"]; ok && v != nil {
		n, ok := jsonInt(v)
		if !ok || n <= 0 {
			return nil, 0, errors.New("top_k must be a positive integer")
		}
		opts = append(opts, gleann.WithTopK(n))
	} else if cfg.SearchConfig.TopK > 0 {
		opts = append(opts, gleann.WithTopK(cfg.SearchConfig.TopK))
	}
	if v, ok := args["hybrid_alpha"]; ok && v != nil {
		f, ok := jsonFloat(v)
		if !ok || f < 0 || f > 1 {
			return nil, 0, errors.New("hybrid_alpha must be a number in [0,1]")
		}
		opts = append(opts, gleann.WithHybridAlpha(float32(f)))
	}
	if v, ok := args["min_score"]; ok && v != nil {
		f, ok := jsonFloat(v)
		if !ok {
			return nil, 0, errors.New("min_score must be a number")
		}
		opts = append(opts, gleann.WithMinScore(float32(f)))
	}
	if v, ok := args["include_tests"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, 0, errors.New("include_tests must be a boolean")
		}
		opts = append(opts, gleann.WithIncludeTests(b))
	}
	if v, ok := args["kind"]; ok && v != nil {
		k, ok := v.(string)
		if !ok {
			return nil, 0, errors.New("kind must be a string")
		}
		if err := gleann.ValidateKind(k); err != nil {
			return nil, 0, err
		}
		if k != "" {
			opts = append(opts, gleann.WithKind(k))
		}
	}
	if filters, logic, err := parseFilters(args); err != nil {
		return nil, 0, fmt.Errorf("invalid filters: %w", err)
	} else if len(filters) > 0 {
		opts = append(opts, gleann.WithMetadataFilter(filters...), gleann.WithFilterLogic(logic))
	}

	dates, err := dateArgs(args)
	if err != nil {
		return nil, 0, err
	}
	opts = append(opts, dates...)

	// Rerank: same semantics as the proxy's rerank header/pool.
	rerankModel, _ := args["rerank_model"].(string)
	rerankOn := false
	if v, ok := args["rerank"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, 0, errors.New("rerank must be a boolean")
		}
		rerankOn = b
		if !b && rerankModel == "" {
			opts = append(opts, gleann.WithReranker(false))
		}
	}
	if rerankModel != "" {
		rerankOn = true
	}
	if rerankOn {
		if rerankModel == "" {
			// Use the configured reranker unless a model was named.
			opts = append(opts, gleann.WithCustomReranker(gleann.NewReranker(gleann.ResolveRerankerConfig(cfg, ""))))
		} else {
			opts = append(opts, gleann.WithCustomReranker(gleann.NewReranker(gleann.ResolveRerankerConfig(cfg, rerankModel))))
		}
	}
	if v, ok := args["rerank_pool"]; ok && v != nil {
		n, ok := jsonInt(v)
		if !ok || n <= 0 {
			return nil, 0, errors.New("rerank_pool must be a positive integer")
		}
		opts = append(opts, gleann.WithRerankPool(n))
	}

	maxTokens := 0
	if v, ok := args["max_tokens"]; ok && v != nil {
		n, ok := jsonInt(v)
		if !ok || n < 32 {
			return nil, 0, errors.New("max_tokens must be an integer >= 32")
		}
		maxTokens = n
	}
	return opts, maxTokens, nil
}

func retrieveAlpha(base gleann.SearchConfig, opts []gleann.SearchOption) float32 {
	for _, o := range opts {
		o(&base)
	}
	return base.HybridAlpha
}

func retrieveTopK(opts []gleann.SearchOption) int {
	var c gleann.SearchConfig
	for _, o := range opts {
		o(&c)
	}
	if c.TopK <= 0 {
		return 10
	}
	return c.TopK
}

func (s *Server) retrieveCover(args map[string]any) (*retrieval.CoverConfig, error) {
	cfg := s.currentConfig()
	on := cfg.ProxyCover
	if v, ok := args["cover"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("cover must be a boolean")
		}
		on = b
	}
	if !on {
		return nil, nil
	}
	c := retrieval.DefaultCoverConfig()
	if cfg.ProxyCoverMargin > 0 {
		c.Margin = cfg.ProxyCoverMargin
	}
	if cfg.ProxyCoverShare > 0 && cfg.ProxyCoverShare <= 1 {
		c.Share = cfg.ProxyCoverShare
	}
	if cfg.ProxyCoverFloor > 0 {
		c.Floor = cfg.ProxyCoverFloor
	}
	set := func(key string, dst *float32, max float64) error {
		v, ok := args[key]
		if !ok || v == nil {
			return nil
		}
		f, ok := jsonFloat(v)
		if !ok || f < 0 || (max > 0 && f > max) {
			return fmt.Errorf("%s must be a non-negative number%s", key, func() string {
				if max > 0 {
					return fmt.Sprintf(" <= %g", max)
				}
				return ""
			}())
		}
		*dst = float32(f)
		return nil
	}
	if err := set("cover_margin", &c.Margin, 0); err != nil {
		return nil, err
	}
	if err := set("cover_share", &c.Share, 1); err != nil {
		return nil, err
	}
	if err := set("cover_floor", &c.Floor, 0); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Server) handleRetrieve(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return newStructuredError(mcpErrInvalidArgument, "invalid arguments format", 0), nil
	}
	rawIndexes, err := parseRetrieveIndexes(args)
	if err != nil {
		return newStructuredError(mcpErrInvalidArgument, err.Error(), 0), nil
	}
	query, _ := args["query"].(string)
	retrievalQuery, _ := args["retrieval_query"].(string)
	if strings.TrimSpace(query) == "" && strings.TrimSpace(retrievalQuery) == "" {
		return newStructuredError(mcpErrInvalidArgument, "query is required", 0), nil
	}
	if strings.TrimSpace(retrievalQuery) == "" {
		retrievalQuery = query
	}
	resolved, err := s.expandRetrieveIndexes(ctx, rawIndexes)
	if err != nil {
		return structuredError(err, "resolving indexes"), nil
	}
	if len(resolved) == 0 {
		return newStructuredError(mcpErrNotFound, "no indexes to search", 0), nil
	}
	opts, maxTokens, err := s.retrieveSearchOptions(args)
	if err != nil {
		return newStructuredError(mcpErrInvalidArgument, err.Error(), 0), nil
	}
	maxChars := 0
	if v, ok := args["max_context_chars"]; ok && v != nil {
		n, ok := jsonInt(v)
		if !ok || n < 0 {
			return newStructuredError(mcpErrInvalidArgument, "max_context_chars must be a non-negative integer", 0), nil
		}
		maxChars = n
	}
	cover, err := s.retrieveCover(args)
	if err != nil {
		return newStructuredError(mcpErrInvalidArgument, err.Error(), 0), nil
	}

	var earlier []string
	if v, ok := args["earlier_questions"]; ok && v != nil {
		list, ok := v.([]any)
		for _, q := range list {
			text, isText := q.(string)
			if ok = ok && isText; ok {
				earlier = append(earlier, text)
			}
		}
		if !ok {
			return newStructuredError(mcpErrInvalidArgument, "earlier_questions must be an array of strings", 0), nil
		}
	}

	cfg := s.currentConfig()
	single := len(resolved) == 1
	opts = append(opts, gleann.WithWholeTables())
	perIndex := make(map[string][]gleann.SearchResult)
	var skipped []retrieveSkip
	for _, name := range resolved {
		if _, merr := indexMetaFor(ctx, cfg.IndexDir, name); merr != nil {
			denied := errors.Is(merr, indexadmin.ErrAccessDenied)
			if single {
				if !denied {
					return structuredError(merr, fmt.Sprintf("index %q", name)), nil
				}
				return newStructuredError(mcpErrUnauthorized, merr.Error(), 0), nil
			}
			if !denied {
				skipped = append(skipped, retrieveSkip{Index: name, Reason: retrieveSkipReason(merr, false)})
			}
			continue
		}
		searcher, release, serr := s.acquireSearcherCtx(ctx, name)
		if serr != nil {
			if single {
				return structuredError(serr, fmt.Sprintf("loading index %q", name)), nil
			}
			skipped = append(skipped, retrieveSkip{Index: name, Reason: retrieveSkipReason(serr, false)})
			continue
		}
		results, serr := gleann.SearchFollowUp(earlier, retrievalQuery, func(q string) ([]gleann.SearchResult, error) {
			return s.search(ctx, name, searcher, q, opts...)
		})
		release()
		if serr != nil {
			if single {
				return structuredError(serr, fmt.Sprintf("searching index %q", name)), nil
			}
			skipped = append(skipped, retrieveSkip{Index: name, Reason: retrieveSkipReason(serr, true)})
			continue
		}
		perIndex[name] = results
	}

	k := 0
	if !single {
		k = retrieveTopK(opts)
	}
	alpha := retrieveAlpha(cfg.SearchConfig, opts)
	if single {
		cover = nil
	}
	built := retrieval.Build(retrieval.BuildInput{
		Order:    gleann.OrderOf(opts),
		PerIndex: perIndex,
		Names:    resolved,
		Single:   single,
		Alpha:    alpha,
		K:        k,
		MaxChars: maxChars,
		Cover:    cover,
	})
	payload := retrievePayload{
		Passages: built.Passages,
		Context:  modelmarks.Plain(built.Context), // it is made to be put into a prompt
		Sources:  built.Sources,
		Skipped:  skipped,
	}
	if rt, ok := s.runtime.(PromptRuntime); ok && payload.Context != "" { // without passages the proxy adds nothing
		payload.Intro = rt.ContextIntro(cmp.Or(query, retrievalQuery))
	}
	if payload.Passages == nil {
		payload.Passages = []retrieval.Passage{}
	}
	if payload.Sources == nil {
		payload.Sources = []retrieval.Source{}
	}
	result := structuredJSONResult(payload)
	if maxTokens > 0 {
		// Apply the optional token budget to the text fallback only; the
		// structured payload stays complete for clients that parse it.
		if bt := fallbackText(result); bt != "" {
			if cut, _ := gleann.LimitTokens(bt, maxTokens); cut != "" {
				result.Content = []mcp.Content{mcp.NewTextContent(cut)}
			}
		}
	}
	return result, nil
}

func fallbackText(res *mcp.CallToolResult) string {
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}
