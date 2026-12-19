package gleann

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

var reDeterministicSecRef = regexp.MustCompile(`(?i)\b(?:item|note|section|appendix|exhibit|chapter)\s+[a-z0-9]+(?:\.[a-z0-9]+)*\b`)

func extractDeterministicTokens(s string) (tokens map[string]struct{}, refs map[string]struct{}, years map[string]struct{}) {
	tokens = make(map[string]struct{})
	refs = make(map[string]struct{})
	years = make(map[string]struct{})

	for _, m := range reDeterministicSecRef.FindAllString(s, -1) {
		norm := strings.Join(strings.Fields(strings.ToLower(m)), " ")
		if norm != "" {
			refs[norm] = struct{}{}
		}
	}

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
		if _, stop := docPriorStopwords[tok]; stop {
			return
		}
		tokens[tok] = struct{}{}
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return tokens, refs, years
}

func treeNodeInt(data map[string]any, key string) int {
	switch v := data[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func normalizeSectionRefKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

// selectSectionsDeterministic ranks document TOC sections using purely
// deterministic signals (zero LLM calls, zero graph expansion):
//  1. Lexical match of query tokens, years, and explicit Item/Note/Section
//     references against section heading, summary, and breadcrumb.
//  2. Stage 1 hybrid passage support landing in each section.
//  3. Explicit cross-references (ExtractCrossReferences) from top-5 Stage 1
//     passages pointing to another section in the same document.
//  4. Mild specificity preference for focused subsections over top-level H1 wrappers.
func selectSectionsDeterministic(question string, docs []TreeSearchDoc, stage1Results []SearchResult, maxSections int) []TreeSectionChoice {
	if maxSections <= 0 || len(docs) == 0 {
		return nil
	}

	qTokens, qRefs, qYears := extractDeterministicTokens(question)

	type secEvidence struct {
		hits     int
		maxScore float32
	}
	evByID := make(map[string]secEvidence)
	evByTitle := make(map[string]secEvidence)
	crossRefsByDoc := make(map[string][]string)

	for i, r := range stage1Results {
		src := resultSourcePath(r)
		if src == "" {
			continue
		}
		srcKey := strings.ToLower(src)
		if sid, _ := r.Metadata["section_id"].(string); strings.TrimSpace(sid) != "" {
			k := srcKey + "\x00" + strings.ToLower(shortSectionID(strings.TrimSpace(sid)))
			ev := evByID[k]
			ev.hits++
			if r.Score > ev.maxScore {
				ev.maxScore = r.Score
			}
			evByID[k] = ev
		}
		if stitle, _ := r.Metadata["section_title"].(string); strings.TrimSpace(stitle) != "" {
			k := srcKey + "\x00" + normalizeSectionRefKey(stitle)
			ev := evByTitle[k]
			ev.hits++
			if r.Score > ev.maxScore {
				ev.maxScore = r.Score
			}
			evByTitle[k] = ev
		}
		if i < 5 {
			if refs := ExtractCrossReferences(r.Text); len(refs) > 0 {
				crossRefsByDoc[srcKey] = append(crossRefsByDoc[srcKey], refs...)
			}
		}
	}

	type scoredSection struct {
		docRank int
		order   int
		score   float64
		choice  TreeSectionChoice
	}
	var scored []scoredSection

	for docRank, doc := range docs {
		srcKey := strings.ToLower(doc.Path)
		docRefs := crossRefsByDoc[srcKey]

		// Determine parent depth/title map so we can include breadcrumb context
		// and detect H1 wrapper nodes that have child subsections.
		secOrder := 0
		for _, n := range doc.Nodes {
			if n.Type != "Section" {
				continue
			}
			order := secOrder
			secOrder++

			id, _ := n.Data["id"].(string)
			shortID := shortSectionID(strings.TrimSpace(id))
			heading, _ := n.Data["heading"].(string)
			summary, _ := n.Data["summary"].(string)
			breadcrumb, _ := n.Data["section_path"].(string)
			level := treeNodeInt(n.Data, "level")

			hLower := strings.ToLower(heading)
			hTokens, hRefs, hYears := extractDeterministicTokens(heading)
			sTokens, sRefs, sYears := extractDeterministicTokens(summary + " " + breadcrumb)

			score := 0.0
			var reasons []string

			// 1a. Explicit Item/Note/Section reference match.
			refMatched := false
			for ref := range qRefs {
				if _, ok := hRefs[ref]; ok || strings.Contains(hLower, ref) {
					score += 4.0
					refMatched = true
				} else if _, ok := sRefs[ref]; ok {
					score += 2.0
					refMatched = true
				}
			}
			if refMatched {
				reasons = append(reasons, "ref-match")
			}

			// 1b. Query token lexical overlap against heading + summary/breadcrumb.
			hOverlap := 0
			sOverlap := 0
			for tok := range qTokens {
				if _, ok := hTokens[tok]; ok {
					hOverlap++
				} else if _, ok := sTokens[tok]; ok {
					sOverlap++
				}
			}
			if hOverlap > 0 {
				score += 2.0 * float64(hOverlap)
				reasons = append(reasons, fmt.Sprintf("heading:%d", hOverlap))
			}
			if sOverlap > 0 {
				score += 0.75 * float64(sOverlap)
				reasons = append(reasons, fmt.Sprintf("summary:%d", sOverlap))
			}

			// 1c. Year match.
			for yr := range qYears {
				if _, ok := hYears[yr]; ok {
					score += 1.5
					reasons = append(reasons, "year:"+yr)
					break
				}
				if _, ok := sYears[yr]; ok {
					score += 0.75
					reasons = append(reasons, "year:"+yr)
					break
				}
			}

			// 2. Stage 1 hybrid passage support.
			var ev secEvidence
			if shortID != "" {
				if e, ok := evByID[srcKey+"\x00"+strings.ToLower(shortID)]; ok {
					ev = e
				}
			}
			if ev.hits == 0 && heading != "" {
				if e, ok := evByTitle[srcKey+"\x00"+normalizeSectionRefKey(heading)]; ok {
					ev = e
				}
			}
			if ev.hits > 0 {
				hits := ev.hits
				if hits > 3 {
					hits = 3
				}
				score += 1.5*float64(hits) + float64(ev.maxScore)
				reasons = append(reasons, fmt.Sprintf("stage1:%d", ev.hits))
			}

			// 3. Explicit cross-reference bonus from top-5 Stage 1 passages.
			for _, cref := range docRefs {
				cNorm := normalizeSectionRefKey(cref)
				if cNorm != "" && strings.Contains(hLower, cNorm) {
					score += 3.0
					reasons = append(reasons, "crossref:"+cref)
					break
				}
			}

			if score <= 0 {
				continue
			}

			// 4. Mild specificity preference for focused subsections over H1 root wrappers.
			if level >= 2 {
				score += 0.3
			}
			// Slightly prefer higher-ranked Stage 1 documents on close ties.
			score -= float64(docRank) * 0.05

			scored = append(scored, scoredSection{
				docRank: docRank,
				order:   order,
				score:   score,
				choice: TreeSectionChoice{
					Path:   doc.Path,
					ID:     shortID,
					Title:  heading,
					Reason: "deterministic(" + strings.Join(reasons, ",") + ")",
				},
			})
		}
	}

	if len(scored) == 0 {
		return nil
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if scored[i].docRank != scored[j].docRank {
			return scored[i].docRank < scored[j].docRank
		}
		return scored[i].order < scored[j].order
	})
	if len(scored) > maxSections {
		scored = scored[:maxSections]
	}
	out := make([]TreeSectionChoice, len(scored))
	for i := range scored {
		out[i] = scored[i].choice
	}
	return out
}
