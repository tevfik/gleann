package server

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/internal/retrieval"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Cover: in a multi-index pass-through answer the best passages overall can all come from one or two indexes
// although another index holds a nearly as good one. With X-Gleann-Cover (or proxy_cover) an index whose best
// passage is close to the overall best keeps that passage in the context, replacing the lowest-ranked extra
// passage of another index, so the model sees every document that is about the question.
//
// "Close" is measured on the raw relevance the searchers report, never on the fused rank score:
//   - vector: the index's best vector distance is at most the overall best distance plus Margin (distance units
//     of the index's metric, smaller is better);
//   - lexical: the index's best BM25 score is at least Share of the overall best BM25 score and at least Floor.
//
// A passage is close when either holds (the vector test only when the search weighs vectors at all, the lexical
// one only when it weighs BM25). The defaults are starting points, not calibrated to any embedding model: BM25
// and distance scales depend on the corpus and the model, so tune them for yours (proxy_cover_margin,
// proxy_cover_share, proxy_cover_floor, or the X-Gleann-Cover-* headers).
const (
	defaultCoverMargin = retrieval.DefaultCoverMargin
	defaultCoverShare  = retrieval.DefaultCoverShare
	defaultCoverFloor  = retrieval.DefaultCoverFloor
)

// coverConfig enables cover and holds its thresholds (shared with MCP retrieval).
type coverConfig = retrieval.CoverConfig

// coverFromRequest returns the cover settings of a request: the configuration (proxy_cover*) with the
// X-Gleann-Cover header on top (true/false), and X-Gleann-Cover-Margin / -Share / -Floor overriding the
// thresholds. It returns nil when cover is off. A header value that does not parse (or a negative number, or a
// share above 1) is ignored, like the other X-Gleann-* search headers.
func coverFromRequest(cfg gleann.Config, r *http.Request) *coverConfig {
	on := cfg.ProxyCover
	if v := strings.TrimSpace(r.Header.Get("X-Gleann-Cover")); v != "" {
		if b, err := strconv.ParseBool(strings.ToLower(v)); err == nil {
			on = b
		} else if strings.EqualFold(v, "yes") || strings.EqualFold(v, "on") {
			on = true
		} else if strings.EqualFold(v, "no") || strings.EqualFold(v, "off") {
			on = false
		}
	}
	if !on {
		return nil
	}
	c := &coverConfig{Margin: defaultCoverMargin, Share: defaultCoverShare, Floor: defaultCoverFloor}
	if cfg.ProxyCoverMargin > 0 {
		c.Margin = cfg.ProxyCoverMargin
	}
	if cfg.ProxyCoverShare > 0 && cfg.ProxyCoverShare <= 1 {
		c.Share = cfg.ProxyCoverShare
	}
	if cfg.ProxyCoverFloor > 0 {
		c.Floor = cfg.ProxyCoverFloor
	}
	num := func(name string) (float32, bool) {
		v := strings.TrimSpace(r.Header.Get(name))
		if v == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(v, 32)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return 0, false
		}
		return float32(f), true
	}
	if f, ok := num("X-Gleann-Cover-Margin"); ok {
		c.Margin = f
	}
	if f, ok := num("X-Gleann-Cover-Share"); ok && f <= 1 {
		c.Share = f
	}
	if f, ok := num("X-Gleann-Cover-Floor"); ok {
		c.Floor = f
	}
	return c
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
