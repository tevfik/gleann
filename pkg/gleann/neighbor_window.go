package gleann

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tevfik/gleann/internal/store"
)

const maxNeighborWindow = 3

type chunkRangeFetcher interface {
	sourceChunkRange(ctx context.Context, source string, minChunk, maxChunk int) ([]store.Passage, error)
}

func resultChunkNo(meta map[string]any) (int, bool) {
	if meta == nil {
		return 0, false
	}
	switch v := meta["chunk_index"].(type) {
	case int:
		return v, v >= 0
	case int64:
		return int(v), v >= 0
	case float64:
		return int(v), v >= 0
	default:
		return 0, false
	}
}

func clampNeighborWindow(radius int) int {
	if radius <= 0 {
		return 0
	}
	if radius > maxNeighborWindow {
		return maxNeighborWindow
	}
	return radius
}

// stitchNeighborPassages merges consecutive same-section chunks while keeping
// the breadcrumb/context header once at the top and trimming chunk overlap.
func stitchNeighborPassages(ps []store.Passage) string {
	if len(ps) == 0 {
		return ""
	}
	var b strings.Builder
	var headerPrefix string
	var prevBody string
	prevNo := 0
	havePrev := false

	for _, p := range ps {
		var md map[string]any
		if p.Meta != "" && p.Meta != "{}" {
			_ = json.Unmarshal([]byte(p.Meta), &md)
		}
		secPath, _ := md["section_path"].(string)
		body := p.Text
		hdr := ""

		if secPath != "" {
			if rest, ok := stripBreadcrumb(body, secPath); ok {
				hdr, _, _ = strings.Cut(body, "\n\n")
				body = rest
			}
		}
		if hdr == "" {
			if first, after, found := strings.Cut(body, "\n\n"); found && headerPrefix != "" && first == headerPrefix {
				hdr = first
				body = after
			} else if !havePrev && found && (strings.HasPrefix(first, "[Doc: ") || strings.HasPrefix(first, "# ")) {
				hdr = first
				body = after
			}
		}

		rawBody := body
		if !havePrev {
			headerPrefix = hdr
			if headerPrefix != "" {
				b.WriteString(headerPrefix)
				b.WriteString("\n\n")
			}
			b.WriteString(body)
			prevBody = rawBody
			prevNo = p.ChunkNo
			havePrev = true
			continue
		}

		trimmed := false
		if p.ChunkNo == prevNo+1 {
			body, trimmed = trimOverlap(prevBody, body)
		}
		switch {
		case trimmed && !endsParagraph(prevBody):
			b.WriteString(" ")
		case trimmed:
			b.WriteString("\n")
		default:
			b.WriteString("\n\n")
		}
		b.WriteString(body)
		prevBody = rawBody
		prevNo = p.ChunkNo
	}
	return strings.TrimSpace(b.String())
}

// applyNeighborWindow expands each top-K result with ±radius neighboring chunks
// from the same (source, section_id) using passages(source, chunk_no). It is a
// no-op when radius <= 0, results is empty, or ps does not expose range lookup.
func applyNeighborWindow(ctx context.Context, ps PassageStore, results []SearchResult, radius int) []SearchResult {
	radius = clampNeighborWindow(radius)
	if radius <= 0 || len(results) == 0 || ps == nil {
		return results
	}
	fetcher, ok := ps.(chunkRangeFetcher)
	if !ok {
		return results
	}

	out := make([]SearchResult, len(results))
	copy(out, results)

	for i := range out {
		r := out[i]
		src := resultSourcePath(r)
		centerNo, hasChunk := resultChunkNo(r.Metadata)
		if src == "" || !hasChunk {
			continue
		}
		centerSec, _ := r.Metadata["section_id"].(string)
		centerSec = strings.TrimSpace(centerSec)

		minChunk := centerNo - radius
		if minChunk < 0 {
			minChunk = 0
		}
		maxChunk := centerNo + radius

		candidates, err := fetcher.sourceChunkRange(ctx, src, minChunk, maxChunk)
		if err != nil || len(candidates) < 2 {
			continue
		}
		same := make([]store.Passage, 0, len(candidates))
		for _, p := range candidates {
			if strings.TrimSpace(p.EffectiveSectionID()) == centerSec {
				same = append(same, p)
			}
		}
		if len(same) < 2 {
			continue
		}
		stitched := stitchNeighborPassages(same)
		if stitched == "" {
			continue
		}
		metaCopy := make(map[string]any, len(r.Metadata)+4)
		for k, v := range r.Metadata {
			metaCopy[k] = v
		}
		metaCopy["neighbor_window_applied"] = true
		metaCopy["neighbor_window_radius"] = radius
		metaCopy["neighbor_chunk_min"] = same[0].ChunkNo
		metaCopy["neighbor_chunk_max"] = same[len(same)-1].ChunkNo
		r.Text = stitched
		r.Metadata = metaCopy
		out[i] = r
	}
	return out
}
