package gleann

import (
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"
)

// rerankWarner prints each distinct reranker failure once per process. A
// reranker that cannot work (Ollama has no rerank API) fails the same way on
// every query, and a long-running server or a multi-index search would
// otherwise repeat the line for each one.
type rerankWarner struct {
	mu   sync.Mutex
	out  io.Writer
	seen map[string]bool

	// line prints at most one message per interval, so a server whose
	// reranker misfits does not write a line for every search (0 = every one).
	interval time.Duration
	last     time.Time
}

// warnings writes to where package log writes: standard error, or what a
// full-screen UI put in its place so that no line lands on the screen.
type warnings struct{}

func (warnings) Write(p []byte) (int, error) { return log.Writer().Write(p) }

// rerankWarnings is the process-wide warner of rerankStage.
var rerankWarnings = &rerankWarner{out: warnings{}, interval: 30 * time.Second}

func (w *rerankWarner) warn(err error) {
	msg := err.Error()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen[msg] {
		return
	}
	if w.seen == nil {
		w.seen = make(map[string]bool)
	}
	w.seen[msg] = true
	fmt.Fprintf(w.out, "reranker warning: %v (using the original ranking; shown once)\n", err)
}

// line prints a warning for a search; unlike warn it is not remembered, but it is rate limited.
func (w *rerankWarner) line(msg string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.interval > 0 && !w.last.IsZero() && time.Since(w.last) < w.interval {
		return
	}
	w.last = time.Now()
	fmt.Fprintf(w.out, "reranker warning: %s\n", msg)
}

// rerankPool is the number of first-stage results that reach the reranker.
func rerankPool(rr Reranker, topK int, opts SearchConfig) int {
	p := opts.RerankPool
	if pp, ok := rr.(interface{ PreferredPool() int }); ok && p <= 0 {
		p = pp.PreferredPool()
	}
	if p <= 0 {
		return math.MaxInt // all of them
	}
	return max(p, topK)
}

// rerankStage applies the reranker to the first-stage results according to
// opts (pool size, identifier gate) and returns the top-k in reranker order.
// On a reranker error the first-stage order is kept unless opts.StrictRerank
// is true, in which case the error is returned. The order is blended with the
// first stage (blendFirstStage) by the built-in reranker on source code, and here
// when the query is one for keywords: a reranker judges what a passage is about
// and pushed down the ones that hold all the words typed.
func rerankStage(ctx context.Context, rr Reranker, query string, results []SearchResult, topK int, opts SearchConfig) ([]SearchResult, error) {
	cut := func(rs []SearchResult) []SearchResult {
		if len(rs) > topK {
			return rs[:topK]
		}
		return rs
	}
	if len(results) == 0 {
		return results, nil
	}
	if opts.RerankSkipIdentifiers && IsIdentifierQuery(query) {
		return cut(results), nil
	}
	pool := results
	if n := rerankPool(rr, topK, opts); len(pool) > n {
		pool = pool[:n]
	}
	var (
		reranked []SearchResult
		rep      RerankReport
		err      error
	)
	if rw, ok := rr.(interface {
		RerankWithReport(context.Context, string, []SearchResult, int) ([]SearchResult, RerankReport, error)
	}); ok {
		reranked, rep, err = rw.RerankWithReport(ctx, query, pool, len(pool))
	} else {
		reranked, err = rr.Rerank(ctx, query, pool, len(pool))
	}
	if err != nil {
		rerankWarnings.warn(err)
		opts.warnRerank(fmt.Sprintf("the reranker failed, results are in first-stage order: %s", PublicRerankError(err)))
		if opts.StrictRerank {
			return nil, fmt.Errorf("reranker failed (strict mode): %w", err)
		}
		return cut(results), nil
	}
	if rep.Skipped == 0 {
		for i := range reranked {
			reranked[i].Reranked = true
		}
		if pool[0].keywords && !mostlyCode(pool) {
			reranked = blendKeywords(pool, reranked)
		}
	} else {
		// The reranker marked the candidates it scored; the rest follow in first-stage order.
		msg := fmt.Sprintf("the reranker could not score %d of %d candidates (%s); they follow the scored ones in first-stage order", rep.Skipped, rep.Total, rep.Cause)
		rerankWarnings.line(msg + ": " + rep.Detail)
		opts.warnRerank(msg)
	}
	placeTables(reranked)
	return cut(reranked), nil
}

// keywordFirstWeight is the weight of the first stage against the reranker for a
// query for keywords.
const keywordFirstWeight = 2

// blendKeywords orders the reranked pool by both stages together.
func blendKeywords(pool, reranked []SearchResult) []SearchResult {
	place := make(map[int64]int, len(pool))
	for i, r := range pool {
		place[r.ID] = i
	}
	if len(place) != len(reranked) {
		return reranked // passages of several indexes, or a reranker that dropped some
	}
	byScore := make([]int, len(reranked))
	first := make([]SearchResult, len(reranked))
	for i, r := range reranked {
		byScore[i] = place[r.ID]
		first[place[r.ID]] = r
	}
	out := make([]SearchResult, len(reranked))
	for i, p := range blendFirstStage(byScore, keywordFirstWeight) {
		out[i] = first[p]
		out[i].Score = reranked[i].Score // falls along the list
	}
	return out
}

// warnRerank passes a per-search reranker warning to the caller's callback.
func (c SearchConfig) warnRerank(msg string) {
	if c.OnRerankWarning != nil {
		c.OnRerankWarning(msg)
	}
}

// IsIdentifierQuery reports whether query looks like a code identifier
// rather than a question: a single token ("Redacted", "parse_args",
// "pkg.Func", "Search()") or two tokens of which one is code-shaped
// ("func NewServer").
func IsIdentifierQuery(query string) bool {
	words := strings.Fields(query)
	switch len(words) {
	case 0:
		return false
	case 1:
		return true
	case 2:
		return codeShaped(words[0]) || codeShaped(words[1])
	}
	return false
}

// codeShaped reports whether w contains identifier structure: _ . ( :: or
// an inner upper-case letter (camelCase).
func codeShaped(w string) bool {
	if strings.ContainsAny(w, "_.(:/") {
		return true
	}
	rs := []rune(w)
	for i := 1; i < len(rs); i++ {
		if unicode.IsUpper(rs[i]) && unicode.IsLower(rs[i-1]) {
			return true
		}
	}
	return false
}
