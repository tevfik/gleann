// Package retrieval holds the shared multi-index ranking and context-block
// builder used by the REST proxy and the MCP retrieval tool.
package retrieval

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// Default cover thresholds (same initial values as the REST proxy).
const (
	DefaultCoverMargin float32 = 0.1
	DefaultCoverShare  float32 = 0.6
	DefaultCoverFloor  float32 = 1.0
)

// CoverConfig enables multi-index cover and holds its thresholds.
type CoverConfig struct {
	Margin float32
	Share  float32
	Floor  float32
}

// DefaultCoverConfig returns the built-in cover thresholds.
func DefaultCoverConfig() *CoverConfig {
	return &CoverConfig{Margin: DefaultCoverMargin, Share: DefaultCoverShare, Floor: DefaultCoverFloor}
}

// Source describes one retrieved passage for the ordered sources list.
type Source struct {
	Index  string  `json:"index"`
	Source string  `json:"source,omitempty"`
	Score  float32 `json:"score"`
}

// Passage is the structured evidence corresponding to one source entry.
type Passage struct {
	Index    string         `json:"index"`
	Source   string         `json:"source,omitempty"`
	Score    float32        `json:"score"`
	ID       int64          `json:"id"`
	Text     string         `json:"text"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// Hit is one search result with the index it came from.
type Hit struct {
	Index  string
	Result gleann.SearchResult
}

// BuildInput configures the shared context builder.
type BuildInput struct {
	Order    string // that of the search: gleann.OrderNewest, OrderOldest or "" for the best first
	PerIndex map[string][]gleann.SearchResult
	Names    []string
	Single   bool
	Alpha    float32
	K        int // 0 = keep all hits from the single index (still bounded by MaxChars)
	MaxChars int
	// Search are the options of the search: one that fills a time (gleann.WithFilledTime)
	// lets more than K short passages in.
	Search []gleann.SearchOption
	Cover  *CoverConfig
}

// BuildResult is the numbered context block plus structured sources/passages.
type BuildResult struct {
	Passages []Passage
	Context  string
	Sources  []Source
	Hits     []Hit
}

// RankHits ranks the results of several indexes together: by their raw
// relevance when they carry it (gleann.RankAcrossIndexes), else by score
// (highest first; equal scores keep the order of names, then each index's own
// order). order is that of the search (gleann.SearchConfig.Order), "" for the best
// first. It returns every hit of every index.
func RankHits(order string, perIndex map[string][]gleann.SearchResult, names []string, alpha float32) []Hit {
	var hits []Hit
	indexes := 0
	for _, name := range names {
		if len(perIndex[name]) > 0 {
			indexes++
		}
		for _, r := range perIndex[name] {
			hits = append(hits, Hit{Index: name, Result: r})
		}
	}
	return gleann.RankAcrossIndexes(order, hits, func(h *Hit) *gleann.SearchResult { return &h.Result },
		func(h Hit) string { return h.Index }, indexes, alpha)
}

// SelectHits picks the passages for the context from ranked: the first k
// (0 = all) up to maxChars characters of text (at least one passage), and,
// when cover is set, the covering passages of indexes that would have none.
func SelectHits(ranked []Hit, k, maxChars int, cover *CoverConfig, alpha float32) []Hit {
	n := len(ranked)
	if k > 0 && n > k {
		n = k
	}
	used, cut := 0, 0
	for cut < n {
		l := len(ranked[cut].Result.Text)
		if maxChars > 0 && cut > 0 && used+l > maxChars {
			break
		}
		used += l
		cut++
	}
	if cover == nil || cut == len(ranked) {
		return ranked[:cut]
	}

	bestPos := map[string]int{}
	var order []string
	bestDist, bestBM := float32(math.Inf(1)), float32(math.Inf(-1))
	for i, h := range ranked {
		if _, ok := bestPos[h.Index]; !ok {
			bestPos[h.Index] = i
			order = append(order, h.Index)
		}
		if d := h.Result.VectorDistance; d != nil && *d < bestDist {
			bestDist = *d
		}
		if b := h.Result.BM25Score; b != nil && *b > bestBM {
			bestBM = *b
		}
	}
	if len(order) < 2 {
		return ranked[:cut]
	}
	closeEnough := func(h Hit) bool {
		if d := h.Result.VectorDistance; alpha > 0 && d != nil && !math.IsInf(float64(bestDist), 1) && *d <= bestDist+cover.Margin {
			return true
		}
		if b := h.Result.BM25Score; alpha < 1 && b != nil && !math.IsInf(float64(bestBM), -1) &&
			*b >= cover.Floor && *b >= cover.Share*bestBM {
			return true
		}
		return false
	}

	chosen := make([]int, cut)
	for i := range chosen {
		chosen[i] = i
	}
	limit := n
	total := used
	for _, idx := range order {
		pos := bestPos[idx]
		if pos < cut || !closeEnough(ranked[pos]) {
			continue
		}
		l := len(ranked[pos].Result.Text)
		if len(chosen) < limit && (maxChars <= 0 || total+l <= maxChars) {
			chosen = append(chosen, pos)
			total += l
			continue
		}
		for v := len(chosen) - 1; v >= 0; v-- {
			victim := ranked[chosen[v]]
			if bestPos[victim.Index] == chosen[v] {
				continue
			}
			vl := len(victim.Result.Text)
			if maxChars > 0 && total-vl+l > maxChars {
				continue
			}
			chosen = append(chosen[:v], chosen[v+1:]...)
			chosen = append(chosen, pos)
			total += l - vl
			break
		}
	}
	sort.Ints(chosen)
	out := make([]Hit, len(chosen))
	for i, p := range chosen {
		out[i] = ranked[p]
	}
	return out
}

// Build ranks, selects and formats the numbered context block the proxy
// injects. REST and MCP both call this so the block and source order cannot
// drift.
func Build(in BuildInput) BuildResult {
	ranked := RankHits(in.Order, in.PerIndex, in.Names, in.Alpha)
	k := gleann.FilledTopK(in.Search, len(ranked), in.K, func(i int) int { return len(ranked[i].Result.Text) })
	selected := gleann.WholeTables(SelectHits(ranked, k, in.MaxChars, in.Cover, in.Alpha),
		func(h *Hit) *gleann.SearchResult { return &h.Result }, in.MaxChars)
	var parts []string
	var sources []Source
	var passages []Passage
	for i, h := range selected {
		source := ""
		if v, ok := h.Result.Metadata["source"]; ok {
			source = fmt.Sprint(v)
		}
		var label string
		switch {
		case in.Single && source != "":
			label = fmt.Sprintf(" (source: %s%s)", source, h.Result.Dated())
		case !in.Single && source != "":
			label = fmt.Sprintf(" (index: %s, source: %s%s)", h.Index, source, h.Result.Dated())
		case !in.Single:
			label = fmt.Sprintf(" (index: %s)", h.Index)
		}
		parts = append(parts, fmt.Sprintf("[%d]%s %s", i+1, label, h.Result.Text))
		sources = append(sources, Source{Index: h.Index, Source: source, Score: h.Result.Score})
		passages = append(passages, Passage{
			Index: h.Index, Source: source, Score: h.Result.Score,
			ID: h.Result.ID, Text: h.Result.Text, Metadata: h.Result.Metadata,
		})
	}
	return BuildResult{
		Passages: passages,
		Context:  strings.Join(parts, "\n\n"),
		Sources:  sources,
		Hits:     selected,
	}
}
