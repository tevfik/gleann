package gleann

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// CitedSentence is one sentence of an answer and the passages it cites.
type CitedSentence struct {
	Text string `json:"text"`
	Refs []int  `json:"refs"` // 1-based passage numbers, valid only
}

// Citations is the parsed citation structure of an answer.
type Citations struct {
	Sentences []CitedSentence `json:"sentences"`
	// Used lists the valid passage numbers cited at least once, ascending.
	Used []int `json:"used"`
	// Invalid lists cited numbers that do not refer to a context passage.
	Invalid []int `json:"invalid,omitempty"`
	// Coverage is the share of sentences with at least one valid citation.
	Coverage float64 `json:"coverage"`
}

// sentenceSplit splits on ., !, ? followed by space/newline, keeping trailing
// citation brackets with the sentence they follow, and on blank lines and
// list items.
var sentenceSplit = regexp.MustCompile(`(?m)([.!?](?:\s*\[[\d,\-–\s]+\])*)\s+|\n\s*\n|\n\s*[-*•]\s+|\n\s*\d+\.\s+`)

// splitSentences splits answer text into sentences, keeping citation
// markers attached to the sentence they close.
func splitSentences(text string) []string {
	var out []string
	last := 0
	for _, m := range sentenceSplit.FindAllStringSubmatchIndex(text, -1) {
		end := m[0]
		if m[2] >= 0 {
			end = m[3] // keep the punctuation and its citations
		}
		if s := trimBullet(text[last:end]); s != "" {
			out = append(out, s)
		}
		last = m[1]
	}
	if s := trimBullet(text[last:]); s != "" {
		out = append(out, s)
	}
	return out
}

var bulletRe = regexp.MustCompile(`^\s*(?:[-*•]|\d+\.)\s+`)

// trimBullet trims whitespace and a leading list marker, so every list item
// is reported the same way whether or not it starts the text.
func trimBullet(s string) string {
	return strings.TrimSpace(bulletRe.ReplaceAllString(s, ""))
}

// FormatReferences renders the cited passages of results as a reference
// list ("[2] internal/auth/jwt.go:40"), in citation-number order.
func FormatReferences(c Citations, results []SearchResult) string {
	if len(c.Used) == 0 && len(c.Invalid) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("References:\n")
	for _, r := range c.Used {
		if r < 1 || r > len(results) {
			continue
		}
		res := results[r-1]
		src, _ := res.Metadata["source"].(string)
		if src == "" {
			src, _ = res.Metadata["file"].(string)
		}
		if name := resultIndex(res); name != "" && src != "" {
			src = name + ":" + src
		}
		if line := metaInt(res.Metadata["start_line"]); line > 0 {
			src = fmt.Sprintf("%s:%d", src, line)
		}
		fmt.Fprintf(&b, "  [%d] %s\n", r, src)
	}
	if len(c.Invalid) > 0 {
		fmt.Fprintf(&b, "  (ignored citations to missing passages: %v)\n", c.Invalid)
	}
	return b.String()
}

// DefaultAttributionThreshold is the minimum cosine similarity between an
// answer sentence and a passage for Attribute to cite it. On the gleann
// benchmark 0.6 gave 73% sentence coverage with 72% of citations judged
// supported by an independent LLM; 0.7 raises support to 80% but covers
// only 44% of sentences.
const DefaultAttributionThreshold = 0.6

// AttributeWithPrefixes is Attribute for embedding models that expect
// prefixes (E5: "query: " / "passage: "): answer sentences are embedded
// with queryPrefix, passages with passagePrefix. Use the prefixes of the
// index the passages came from (LeannSearcher.EmbeddingPrefixes).
func AttributeWithPrefixes(ctx context.Context, emb EmbeddingComputer, queryPrefix, passagePrefix, answer string, results []SearchResult, threshold float64) (Citations, error) {
	if threshold <= 0 {
		threshold = DefaultAttributionThreshold
	}
	var c Citations
	sents := splitSentences(answer)
	if len(sents) == 0 || len(results) == 0 || emb == nil {
		for _, s := range sents {
			c.Sentences = append(c.Sentences, CitedSentence{Text: s})
		}
		return c, nil
	}
	texts := make([]string, 0, len(sents)+len(results))
	for _, s := range sents {
		texts = append(texts, queryPrefix+citeMarkerRe.ReplaceAllString(s, ""))
	}
	for _, r := range results {
		texts = append(texts, passagePrefix+r.Text)
	}
	vecs, err := emb.Compute(ctx, texts)
	if err != nil {
		return c, fmt.Errorf("attribute: embed: %w", err)
	}
	if len(vecs) != len(texts) {
		return c, fmt.Errorf("attribute: embedder returned %d vectors for %d texts", len(vecs), len(texts))
	}
	used := map[int]bool{}
	cited := 0
	for i, s := range sents {
		cs := CitedSentence{Text: s}
		best, bestSim := -1, threshold
		for j := range results {
			if sim := float64(cosineSimilarity(vecs[i], vecs[len(sents)+j])); sim >= bestSim {
				best, bestSim = j, sim
			}
		}
		if best >= 0 {
			cs.Refs = []int{best + 1}
			used[best+1] = true
			cited++
		}
		c.Sentences = append(c.Sentences, cs)
	}
	for r := range used {
		c.Used = append(c.Used, r)
	}
	sort.Ints(c.Used)
	c.Coverage = float64(cited) / float64(len(sents))
	return c, nil
}

// citeMarkerRe matches inline citation markers such as "[2]" or "[1, 3]".
var citeMarkerRe = regexp.MustCompile(`\s*\[\d+(?:\s*[,\-–]\s*\d+)*\]`)
