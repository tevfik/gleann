package server

import (
	"net/http"

	"github.com/tevfik/gleann/internal/retrieval"
	"github.com/tevfik/gleann/pkg/gleann"
)

func withMiddleware(next http.Handler) http.Handler {
	return withMiddlewareFor(nil, next)
}

// timeoutMiddleware wraps next with a per-request context deadline.
// SSE streaming endpoints (/ask?stream=true) are excluded — their read
// loop is controlled by the client disconnect signal instead.
func timeoutMiddleware(next http.Handler) http.Handler {
	return timeoutMiddlewareFor(nil)(next)
}

func proxyHitsToRetrieval(hits []proxyHit) []retrieval.Hit {
	out := make([]retrieval.Hit, len(hits))
	for i, h := range hits {
		out[i] = retrieval.Hit{Index: h.index, Result: h.result}
	}
	return out
}

func retrievalHitsToProxy(hits []retrieval.Hit) []proxyHit {
	out := make([]proxyHit, len(hits))
	for i, h := range hits {
		out[i] = proxyHit{index: h.Index, result: h.Result}
	}
	return out
}

// selectProxyHits is kept for the server tests; it delegates to the shared
// retrieval selection used by both the proxy and MCP.
func selectProxyHits(ranked []proxyHit, k, maxChars int, cover *coverConfig, alpha float32) []proxyHit {
	return retrievalHitsToProxy(retrieval.SelectHits(proxyHitsToRetrieval(ranked), k, maxChars, cover, alpha))
}

// proxyHit is one search result with the index it came from (kept for
// server tests; the shared type is retrieval.Hit).
type proxyHit struct {
	index  string
	result gleann.SearchResult
}

// rankProxyHits delegates to the shared multi-index ranking.
func rankProxyHits(perIndex map[string][]gleann.SearchResult, names []string, alpha float32) []proxyHit {
	return retrievalHitsToProxy(retrieval.RankHits("", perIndex, names, alpha))
}

func (p *graphDBPool) get(name string) (graphDBHandle, error) {
	h, release, err := p.borrow(name)
	if release != nil {
		release()
	}
	return h, err
}
