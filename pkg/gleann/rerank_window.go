package gleann

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const defaultQueryBiasedRerankChars = 1200

type rerankWindowTerm struct {
	weight float64
	idx    int
}

type rerankTermHit struct {
	start   int
	end     int
	weight  float64
	termIdx int
}

// buildRerankQueryTerms tokenizes query into weighted terms for query-biased
// reranker windowing. Years and numbers weigh highest, followed by longer words.
func buildRerankQueryTerms(query string) map[string]rerankWindowTerm {
	terms := make(map[string]rerankWindowTerm)
	var cur []rune
	flush := func() {
		if len(cur) == 0 {
			return
		}
		tok := strings.ToLower(string(cur))
		cur = cur[:0]
		if len(tok) < 2 {
			return
		}
		if _, stop := docPriorStopwords[tok]; stop {
			return
		}
		if _, exists := terms[tok]; exists {
			return
		}
		w := 1.0
		if _, isYear := extractYearToken(tok); isYear {
			w = 2.5
		} else {
			hasDigit := false
			for _, r := range tok {
				if unicode.IsDigit(r) {
					hasDigit = true
					break
				}
			}
			switch {
			case hasDigit:
				w = 2.5
			case utf8.RuneCountInString(tok) >= 6:
				w = 1.5
			}
		}
		terms[tok] = rerankWindowTerm{weight: w, idx: len(terms)}
	}
	for _, r := range query {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return terms
}

// selectRerankerText returns text bounded to maxChars runes for a cross-encoder.
// When queryBiased is false it preserves the exact prefix truncation behavior.
// When queryBiased is true it preserves a compact breadcrumb/doc header (if
// present) and centers the remaining budget around the highest-density query
// term cluster.
func selectRerankerText(query, text string, maxChars int, queryBiased bool) string {
	if maxChars <= 0 {
		return text
	}
	if utf8.RuneCountInString(text) <= maxChars {
		return text
	}
	if !queryBiased {
		return truncateRunes(text, maxChars)
	}

	headerPrefix := ""
	body := text
	if first, rest, found := strings.Cut(text, "\n\n"); found &&
		(strings.HasPrefix(first, "# ") || strings.HasPrefix(first, "[Doc: ")) {
		hdrRunes := utf8.RuneCountInString(first)
		if hdrRunes <= maxChars/4 && hdrRunes+2 < maxChars {
			headerPrefix = first + "\n\n"
			body = rest
		}
	}
	bodyBudget := maxChars - utf8.RuneCountInString(headerPrefix)
	if bodyBudget <= 0 {
		return truncateRunes(text, maxChars)
	}

	bodyRunes := []rune(body)
	if len(bodyRunes) <= bodyBudget {
		return headerPrefix + body
	}

	terms := buildRerankQueryTerms(query)
	if len(terms) == 0 {
		return headerPrefix + string(bodyRunes[:bodyBudget])
	}

	// Scan body runes linearly to collect query-term spans.
	var hits []rerankTermHit
	start := -1
	for i, r := range bodyRunes {
		isWord := unicode.IsLetter(r) || unicode.IsDigit(r)
		if isWord {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			tok := strings.ToLower(string(bodyRunes[start:i]))
			if info, ok := terms[tok]; ok {
				hits = append(hits, rerankTermHit{
					start:   start,
					end:     i,
					weight:  info.weight,
					termIdx: info.idx,
				})
			}
			start = -1
		}
	}
	if start >= 0 {
		tok := strings.ToLower(string(bodyRunes[start:]))
		if info, ok := terms[tok]; ok {
			hits = append(hits, rerankTermHit{
				start:   start,
				end:     len(bodyRunes),
				weight:  info.weight,
				termIdx: info.idx,
			})
		}
	}

	if len(hits) == 0 {
		return headerPrefix + string(bodyRunes[:bodyBudget])
	}

	// Two-pointer sliding window over hits to find the best cluster fitting in bodyBudget.
	counts := make([]int, len(terms))
	distinct := 0
	weightSum := 0.0
	bestScore := -1.0
	bestL, bestR := 0, 0
	l := 0
	for r := 0; r < len(hits); r++ {
		hr := hits[r]
		weightSum += hr.weight
		if counts[hr.termIdx] == 0 {
			distinct++
		}
		counts[hr.termIdx]++

		for l < r && hr.end-hits[l].start > bodyBudget {
			hl := hits[l]
			weightSum -= hl.weight
			counts[hl.termIdx]--
			if counts[hl.termIdx] == 0 {
				distinct--
			}
			l++
		}

		score := weightSum + 1.5*float64(distinct)
		if score > bestScore {
			bestScore = score
			bestL, bestR = l, r
		}
	}

	clusterStart := hits[bestL].start
	clusterEnd := hits[bestR].end
	winStart := (clusterStart+clusterEnd)/2 - bodyBudget/2
	if winStart < 0 {
		winStart = 0
	}
	if winStart+bodyBudget > len(bodyRunes) {
		winStart = len(bodyRunes) - bodyBudget
	}
	winEnd := winStart + bodyBudget

	// Snap window edges to whitespace when not at text boundaries so words are
	// not sliced mid-token, keeping the final length strictly <= bodyBudget.
	if winStart > 0 && !unicode.IsSpace(bodyRunes[winStart-1]) {
		limit := min(clusterStart, winStart+32)
		for i := winStart; i < limit; i++ {
			if unicode.IsSpace(bodyRunes[i]) {
				winStart = i + 1
				break
			}
		}
	}
	if winEnd < len(bodyRunes) && !unicode.IsSpace(bodyRunes[winEnd]) {
		limit := max(clusterEnd, winEnd-32)
		for i := winEnd; i > limit; i-- {
			if unicode.IsSpace(bodyRunes[i-1]) {
				winEnd = i - 1
				break
			}
		}
	}
	if winEnd < winStart {
		winStart = max(0, clusterStart)
		winEnd = min(len(bodyRunes), winStart+bodyBudget)
	}
	return headerPrefix + strings.TrimSpace(string(bodyRunes[winStart:winEnd]))
}
