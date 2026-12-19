package gleann

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

const (
	defaultDocPriorWeight = 0.15
	maxDocPriorWeight     = 0.5
	defaultDocTitleBoost  = 0.15
	docPriorTopM          = 3
)

// docPriorStopwords contains high-frequency query words that do not identify a
// specific document title, company, or report source.
var docPriorStopwords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "are": {}, "was": {}, "were": {},
	"what": {}, "how": {}, "why": {}, "who": {}, "when": {}, "where": {},
	"which": {}, "with": {}, "from": {}, "into": {}, "that": {}, "this": {},
	"has": {}, "have": {}, "had": {}, "did": {}, "does": {}, "per": {},
	"its": {}, "their": {}, "been": {}, "being": {}, "over": {}, "under": {},
	"about": {}, "between": {}, "during": {}, "ended": {}, "year": {},
	"years": {}, "fiscal": {}, "period": {}, "percent": {}, "total": {},
	"change": {}, "net": {}, "end": {}, "not": {}, "than": {}, "can": {},
	"all": {}, "any": {}, "but": {}, "out": {}, "use": {}, "using": {},
	"much": {}, "many": {}, "more": {}, "most": {}, "less": {}, "also": {},
	"usd": {}, "million": {}, "millions": {}, "billion": {}, "billions": {},
	"thousand": {}, "thousands": {}, "dollar": {}, "dollars": {}, "amount": {},
	"value": {}, "ratio": {}, "rate": {}, "percentage": {}, "reported": {},
	"company": {}, "based": {}, "according": {}, "report": {}, "filing": {},
	"statement": {}, "statements": {}, "annual": {}, "quarter": {},
	"quarterly": {}, "item": {}, "note": {}, "notes": {}, "page": {},
	"table": {}, "balance": {}, "sheet": {}, "income": {}, "cash": {},
	"flow": {}, "flows": {}, "revenue": {}, "revenues": {}, "expense": {},
	"expenses": {}, "operating": {}, "growth": {}, "margin": {}, "capital": {},
}

func docPriorKey(meta map[string]any) string {
	for _, key := range []string{"doc_id", "source", "file", "doc_title"} {
		if v, ok := meta[key].(string); ok {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func extractYearToken(tok string) (string, bool) {
	s := tok
	if strings.HasPrefix(s, "fy") && len(s) == 6 {
		s = s[2:]
	}
	if len(s) != 4 {
		return "", false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", false
		}
	}
	if (s[0] == '1' && s[1] == '9') || (s[0] == '2' && s[1] == '0') {
		return s, true
	}
	return "", false
}

func tokenizeDocText(s string, dropStopwords bool) (content map[string]struct{}, years map[string]struct{}) {
	content = make(map[string]struct{})
	years = make(map[string]struct{})
	var cur []rune
	flush := func() {
		if len(cur) == 0 {
			return
		}
		tok := strings.ToLower(string(cur))
		cur = cur[:0]
		if yr, ok := extractYearToken(tok); ok {
			years[yr] = struct{}{}
			return
		}
		if len(tok) < 2 {
			return
		}
		if dropStopwords {
			if _, stop := docPriorStopwords[tok]; stop {
				return
			}
		}
		content[tok] = struct{}{}
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return content, years
}

func metaHeaderText(meta map[string]any) string {
	var parts []string
	for _, key := range []string{"doc_title", "title", "company", "year", "fiscal_year"} {
		switch v := meta[key].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				parts = append(parts, s)
			}
		case int:
			parts = append(parts, fmt.Sprintf("%d", v))
		case int64:
			parts = append(parts, fmt.Sprintf("%d", v))
		case float64:
			parts = append(parts, fmt.Sprintf("%.0f", v))
		}
	}
	for _, key := range []string{"source", "file"} {
		if v, ok := meta[key].(string); ok && strings.TrimSpace(v) != "" {
			base := filepath.Base(strings.TrimSpace(v))
			ext := filepath.Ext(base)
			parts = append(parts, strings.TrimSuffix(base, ext))
		}
	}
	return strings.Join(parts, " ")
}

func effectiveDocPriorWeight(w float32) float32 {
	if w == 0 {
		return defaultDocPriorWeight
	}
	if w < 0 {
		return 0
	}
	if w > maxDocPriorWeight {
		return maxDocPriorWeight
	}
	return w
}

func effectiveDocTitleBoost(b float32) float32 {
	if b < 0 {
		return 0
	}
	if b == 0 {
		return defaultDocTitleBoost
	}
	return b
}

func computeDocTitleBoost(qContent, qYears map[string]struct{}, meta map[string]any, capBoost float32) float32 {
	if capBoost <= 0 || (len(qContent) == 0 && len(qYears) == 0) {
		return 0
	}
	header := metaHeaderText(meta)
	if header == "" {
		return 0
	}
	hContent, hYears := tokenizeDocText(header, false)

	var contentFrac float32
	if len(qContent) > 0 {
		matched := 0
		for tok := range qContent {
			if _, ok := hContent[tok]; ok {
				matched++
			}
		}
		denom := len(qContent)
		if denom > 3 {
			denom = 3
		}
		if matched > denom {
			matched = denom
		}
		contentFrac = float32(matched) / float32(denom)
	}

	var yearFrac float32
	if len(qYears) > 0 {
		for yr := range qYears {
			if _, ok := hYears[yr]; ok {
				yearFrac = 1.0
				break
			}
		}
	}

	switch {
	case len(qContent) > 0 && len(qYears) > 0:
		return capBoost * (0.6*contentFrac + 0.4*yearFrac)
	case len(qContent) > 0:
		return capBoost * contentFrac
	default:
		return capBoost * yearFrac
	}
}

// applyDocPrior applies opt-in document-level ranking signals to boosted
// passage results:
//  1. A bounded boost when query entity/title/year tokens match document
//     metadata (doc_title, title, company, year, fiscal_year, source, file).
//  2. A top-3 document score prior blended as (1-w)*passage + w*docScore.
//
// It is a no-op when !opts.DocPrior or len(results) == 0.
func applyDocPrior(query string, results []SearchResult, opts SearchConfig) []SearchResult {
	if !opts.DocPrior || len(results) == 0 {
		return results
	}

	w := effectiveDocPriorWeight(opts.DocPriorWeight)
	titleCap := effectiveDocTitleBoost(opts.DocTitleBoost)
	qContent, qYears := tokenizeDocText(query, true)

	keys := make([]string, len(results))
	boostCache := make(map[string]float32, len(results))
	docScores := make(map[string][]float32)

	for i := range results {
		key := docPriorKey(results[i].Metadata)
		keys[i] = key
		if titleCap > 0 {
			var boost float32
			if key != "" {
				if cached, ok := boostCache[key]; ok {
					boost = cached
				} else {
					boost = computeDocTitleBoost(qContent, qYears, results[i].Metadata, titleCap)
					boostCache[key] = boost
				}
			} else {
				boost = computeDocTitleBoost(qContent, qYears, results[i].Metadata, titleCap)
			}
			results[i].Score += boost
		}
		if key != "" {
			docScores[key] = append(docScores[key], results[i].Score)
		}
	}

	// Only blend the top-3 document prior when multiple documents compete; on
	// a single-document corpus a constant prior cannot change relative rank.
	if w > 0 && len(docScores) > 1 {
		docPrior := make(map[string]float32, len(docScores))
		for key, sc := range docScores {
			sort.Slice(sc, func(i, j int) bool { return sc[i] > sc[j] })
			m := len(sc)
			if m > docPriorTopM {
				m = docPriorTopM
			}
			var sum float32
			for i := 0; i < m; i++ {
				sum += sc[i]
			}
			docPrior[key] = sum / float32(m)
		}
		for i := range results {
			if key := keys[i]; key != "" {
				results[i].Score = (1.0-w)*results[i].Score + w*docPrior[key]
			}
		}
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		return results[i].ID < results[j].ID
	})
	return results
}
