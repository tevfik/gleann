package gleann

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// SearchOption modifies search parameters.
type SearchOption func(*SearchConfig)

// WithTopK sets the number of results to return.
func WithTopK(k int) SearchOption {
	return func(c *SearchConfig) {
		c.TopK = k
	}
}

// WithHybridAlpha sets the vector vs BM25 weight.
func WithHybridAlpha(alpha float32) SearchOption {
	return func(c *SearchConfig) {
		c.HybridAlpha = alpha
	}
}

// WithFusion selects the hybrid fusion method: "rrf" (default) or "convex" ("cc").
func WithFusion(mode string) SearchOption {
	return func(c *SearchConfig) {
		c.Fusion = mode
	}
}

// WithAdaptiveAlpha enables or disables query-adaptive lowering of HybridAlpha
// for identifier and structured numeric queries.
func WithAdaptiveAlpha(enabled bool) SearchOption {
	return func(c *SearchConfig) {
		c.AdaptiveAlpha = enabled
	}
}

// WithDocPrior enables or disables opt-in document-level prior fusion and
// title/source/year boosting.
func WithDocPrior(enabled bool) SearchOption {
	return func(c *SearchConfig) {
		c.DocPrior = enabled
	}
}

// WithDocPriorWeight sets the blend weight for document-level prior fusion
// (clamped to [0, 0.5]; 0 selects the default 0.15).
func WithDocPriorWeight(weight float32) SearchOption {
	return func(c *SearchConfig) {
		c.DocPriorWeight = weight
	}
}

// WithDocTitleBoost sets the maximum additive boost for document title, source,
// and year matches when DocPrior is enabled (0 = default 0.15, < 0 disables).
func WithDocTitleBoost(boost float32) SearchOption {
	return func(c *SearchConfig) {
		c.DocTitleBoost = boost
	}
}

// WithMinScore sets the minimum score threshold.
func WithMinScore(score float32) SearchOption {
	return func(c *SearchConfig) {
		c.MinScore = score
	}
}

// WithReranker enables reranking for this search query.
func WithReranker(enabled bool) SearchOption {
	return func(c *SearchConfig) {
		c.UseReranker = enabled
	}
}

// WithCustomReranker sets a custom reranker instance for this search without modifying the searcher.
func WithCustomReranker(r Reranker) SearchOption {
	return func(c *SearchConfig) {
		c.UseReranker = true
		c.CustomReranker = r
	}
}

// WithGraphContext enables graph-augmented search.
// Each result is enriched with symbols from the same source file
// and their caller/callee relationships from the code graph.
func WithGraphContext(enabled bool) SearchOption {
	return func(c *SearchConfig) {
		c.UseGraphContext = enabled
	}
}

// WithMetadataFilters sets metadata filter conditions for the search.
func WithMetadataFilters(filters []MetadataFilter, logic ...string) SearchOption {
	return func(c *SearchConfig) {
		c.MetadataFilters = filters
		if len(logic) > 0 {
			c.FilterLogic = logic[0]
		}
	}
}

// WithRerankSkipIdentifiers keeps identifier-like queries in first-stage order.
func WithRerankSkipIdentifiers(skip bool) SearchOption {
	return func(c *SearchConfig) {
		c.RerankSkipIdentifiers = skip
	}
}

// WithRerankWarnings calls fn with a message when the reranker of this search
// failed or could not score every candidate, so the caller can tell its user
// (the REST server adds them to the response's warnings). fn may run more
// than once per search (one call per index of a multi-index search).
func WithRerankWarnings(fn func(string)) SearchOption {
	return func(c *SearchConfig) {
		c.OnRerankWarning = fn
	}
}

// WithRerankPool sets how many stage-1 candidates the reranker scores. The
// default is the reranker's preferred pool (20 for the built-in engine), else
// everything the first stage retrieved (max(4*top-k, 50)).
func WithRerankPool(n int) SearchOption {
	return func(c *SearchConfig) {
		c.RerankPool = n
	}
}

// WithStrictRerank makes a reranker failure return an error instead of
// silently falling back to first-stage order.
func WithStrictRerank(strict bool) SearchOption {
	return func(c *SearchConfig) {
		c.StrictRerank = strict
	}
}

// SearchStatus reports how a search was answered (see WithSearchStatus). It is
// safe for concurrent use, so one value can be passed to a search over several
// indexes (MultiSearch): it then reports lexical when any index fell back.
type SearchStatus struct {
	mu         sync.Mutex
	reasons    []string
	foreign    bool   // the index does not know most words of the query
	otherWords bool   // but holds text in its language
	translated string // searched instead of the query
	also       string // searched besides the query
	mostly     string // language of most of the index, not that of the query
	corrected  []string
	dated      []string // dates searched for "last month"
}

// markDated records the dates that were searched for words like "last month".
func (st *SearchStatus) markDated(changes []string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	for _, c := range changes {
		if !slices.Contains(st.dated, c) {
			st.dated = append(st.dated, c)
		}
	}
	st.mu.Unlock()
}

// DateNotice tells the caller which dates were searched for words like "last month";
// "" when the query has none.
func (st *SearchStatus) DateNotice() string {
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.dated) == 0 {
		return ""
	}
	return "searched " + strings.Join(st.dated, " and ")
}

// markCorrected records the words that were searched instead of mistyped ones.
func (st *SearchStatus) markCorrected(changes []string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	for _, c := range changes {
		if !slices.Contains(st.corrected, c) {
			st.corrected = append(st.corrected, c)
		}
	}
	st.mu.Unlock()
}

// Notices returns what a caller should know about how the query was searched:
// the LanguageNotice, the SpellingNotice and the DateNotice, without empty ones.
func (st *SearchStatus) Notices() []string {
	return slices.DeleteFunc([]string{st.LanguageNotice(), st.SpellingNotice(), st.DateNotice()}, func(n string) bool { return n == "" })
}

// SpellingNotice tells the caller which words of the query do not occur in the
// index and what was searched instead; "" when there were none.
func (st *SearchStatus) SpellingNotice() string {
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.corrected) == 0 {
		return ""
	}
	return "a word of the query does not occur in this index; searched " + strings.Join(st.corrected, " and ")
}

// markLexical records that a search fell back to lexical retrieval.
func (st *SearchStatus) markLexical(reason string) {
	st.mu.Lock()
	st.reasons = append(st.reasons, reason)
	st.mu.Unlock()
}

// IsLexical is true when a search could not use the query embedder and
// answered from the lexical (BM25) index alone.
func (st *SearchStatus) IsLexical() bool {
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.reasons) > 0
}

// Reason says why (the embedder error, or that it is in its cool-down); with
// several indexes, the reasons of those that fell back.
func (st *SearchStatus) Reason() string {
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return strings.Join(slices.Compact(slices.Clone(st.reasons)), "; ")
}

// Reset clears the status, for a search that is run again.
func (st *SearchStatus) Reset() {
	if st == nil {
		return
	}
	st.mu.Lock()
	st.reasons, st.foreign, st.otherWords, st.translated, st.also, st.mostly, st.corrected, st.dated = nil, false, false, "", "", "", nil, nil
	st.mu.Unlock()
}

// LexicalWarning is the warning a response carries when the search was
// answered from the lexical index alone: "" when it was not.
func (st *SearchStatus) LexicalWarning() string {
	if !st.IsLexical() {
		return ""
	}
	return "results are lexical (BM25) only, the query embedder failed: " + st.Reason()
}

// markForeign records that the index does not know most words of the query.
// sameLanguage: it does hold text in the language of the query.
func (st *SearchStatus) markForeign(sameLanguage bool) {
	st.mu.Lock()
	st.foreign, st.otherWords = true, sameLanguage
	st.mu.Unlock()
}

// markTranslated records the translation that was searched instead of the query.
func (st *SearchStatus) markTranslated(query string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	st.translated = query
	st.mu.Unlock()
}

// markAlsoTranslated records the translation that was searched besides the query.
func (st *SearchStatus) markAlsoTranslated(query string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	st.also = query
	st.mu.Unlock()
}

// markMostly records that most of the index is in another language than the query.
func (st *SearchStatus) markMostly(language string) {
	st.mu.Lock()
	st.mostly = language
	st.mu.Unlock()
}

// LanguageNotice tells the caller that the index hardly knows the words of the
// query, and whether the language can be the reason: the translation that was
// searched, or that one would help. It is "" when the index knows them.
func (st *SearchStatus) LanguageNotice() string {
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.also != "" {
		return fmt.Sprintf("this index holds text in two languages; searched the query and its translation %q", st.also)
	}
	if st.translated != "" {
		return fmt.Sprintf("the query is not in the language of this index; searched its translation %q", st.translated)
	}
	if st.mostly != "" {
		return fmt.Sprintf("this index holds text in two languages, more of it in %s than in the language of the query; the same query in %[1]s finds that text, and expand searches for both with the language model", st.mostly)
	}
	if !st.foreign {
		return ""
	}
	if st.otherWords {
		return "most words of the query do not occur in this index, though it holds text in the same language: it may have nothing on this, or use other words for it"
	}
	return "most words of the query do not occur in this index: its text is in another language, or it has nothing on this; if it is the language, the same query in that of the text (for source code usually English) finds more, and expand translates it with the language model"
}

// The embedder circuit breaker lives in a loaded searcher, so it does not apply
// to MultiSearch and the multi-search REST route, which build fresh searchers
// per request: there each request pays the embedding deadline itself.
//
// WithSearchStatus makes Search record in st whether it fell back to lexical
// retrieval because the query embedder was down. It describes this call only,
// not the searcher's shared state, so concurrent searches do not mix up.
func WithSearchStatus(st *SearchStatus) SearchOption {
	return func(c *SearchConfig) {
		c.Status = st
	}
}

// WithOnePerFile keeps only the best chunk of each file in the results.
func WithOnePerFile(enabled bool) SearchOption {
	return func(c *SearchConfig) {
		c.OnePerFile = enabled
	}
}

// onePerFile keeps the first (best-ranked) result of every file, preserving
// order. Results without file metadata are kept as they are.
func onePerFile(results []SearchResult) []SearchResult {
	seen := make(map[string]bool, len(results))
	out := results[:0:0]
	for _, r := range results {
		if f := resultFile(r); f != "" {
			if seen[f] {
				continue
			}
			seen[f] = true
		}
		out = append(out, r)
	}
	return out
}

// WithIncludeTests enables or disables test inclusion without score demotion.
func WithIncludeTests(include bool) SearchOption {
	return func(c *SearchConfig) {
		c.IncludeTests = include
	}
}

// ValidateKind refuses a kind WithKind does not know. The search would ignore it
// and return everything, as if the filter had matched.
func ValidateKind(kind string) error {
	switch kind {
	case "", "all", "code", "docs":
		return nil
	}
	return fmt.Errorf("kind must be all, code or docs, got %q (to filter by file type use a metadata filter such as 'source endswith .mp3')", kind)
}

// WithKind sets the artifact kind filter ("code", "docs", or "all").
func WithKind(kind string) SearchOption {
	return func(c *SearchConfig) {
		c.Kind = kind
	}
}

// WithSeparateCopies returns every passage with the same text as a result of
// its own. Without it the best one stands for all and names the files of the
// others in AlsoIn.
func WithSeparateCopies(separate bool) SearchOption {
	return func(c *SearchConfig) {
		c.SeparateCopies = separate
	}
}
