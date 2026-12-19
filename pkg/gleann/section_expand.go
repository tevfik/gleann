package gleann

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// SectionExpandConfig tunes LLM-free parent-section auto-merging and
// deterministic cross-reference following on retrieved passages.
type SectionExpandConfig struct {
	IndexDir   string
	IndexNames []string
	// IndexDirs optionally maps each index name to its own directory (for
	// MultiSearcher spanning multiple index directories).
	IndexDirs map[string]string

	// MaxSectionChars is the maximum size of an expanded section (default: 6000 chars ~1500 tok).
	// Sections larger than this keep their original focused chunk(s) to avoid context bloat.
	MaxSectionChars int

	// MaxTotalChars caps the total character budget of all expanded + cross-ref results
	// (default: 24000 chars ~6000 tok).
	MaxTotalChars int

	// DisableParentMerge skips parent-section auto-merging (for ablation).
	DisableParentMerge bool
	// DisableCrossRef skips deterministic cross-reference following (for ablation).
	DisableCrossRef bool

	// MaxCrossRefs caps how many cross-referenced sections may be appended (default: 2).
	MaxCrossRefs int

	// CrossRefScanTopK limits cross-reference scanning to the top K results (default: 5).
	CrossRefScanTopK int

	// LoadDocument optionally overrides document loading (for tests).
	LoadDocument func(ctx context.Context, source string) (string, bool)
}

func (cfg SectionExpandConfig) withDefaults() SectionExpandConfig {
	if cfg.MaxSectionChars <= 0 {
		cfg.MaxSectionChars = 6000
	}
	if cfg.MaxTotalChars <= 0 {
		cfg.MaxTotalChars = 24000
	}
	if cfg.MaxCrossRefs <= 0 {
		cfg.MaxCrossRefs = 2
	}
	if cfg.CrossRefScanTopK <= 0 {
		cfg.CrossRefScanTopK = 5
	}
	return cfg
}

// crossRefPattern matches explicit section/appendix/note cross-references in
// English and Turkish prose without any LLM call.
var crossRefPattern = regexp.MustCompile(
	`(?i)\b(?:see|refer\s+to|described\s+in|detailed\s+in|outlined\s+in|defined\s+in|bkz\.?|bakınız)\s+` +
		`((?:appendix|exhibit|annex|note|section|chapter|table|ek|not|bölüm|tablo)\s+[A-Za-z0-9]+(?:\.[A-Za-z0-9]+)*)`,
)

// ExtractCrossReferences returns deduplicated section reference targets
// (e.g. "Appendix B", "Note 14", "Section 3.2") mentioned in text.
func ExtractCrossReferences(text string) []string {
	matches := crossRefPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		target := strings.TrimSpace(m[1])
		key := strings.ToLower(target)
		if target == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, target)
	}
	return out
}

// ExpandDocumentSections performs two zero-LLM enhancements over retrieved
// SearchResults:
//  1. Parent-Section Auto-Merging: deduplicates multiple chunks from the same
//     document section and expands partial chunks into their intact parent
//     section when it fits within MaxSectionChars.
//  2. Deterministic Cross-Reference Following: resolves explicit references
//     like "see Appendix B" or "refer to Note 14" within the same document's
//     TOC and appends the referenced section(s) if not already present.
//
// Non-document or unreadable sources are preserved verbatim.
func ExpandDocumentSections(ctx context.Context, results []SearchResult, cfg SectionExpandConfig) []SearchResult {
	if len(results) == 0 {
		return results
	}
	cfg = cfg.withDefaults()
	tsCfg := TreeSearchConfig{
		IndexDir:     cfg.IndexDir,
		IndexNames:   cfg.IndexNames,
		IndexDirs:    cfg.IndexDirs,
		LoadDocument: cfg.LoadDocument,
	}

	// Cache loaded document texts per source path for this call.
	docCache := make(map[string]string)
	docLoaded := make(map[string]bool)
	loadDoc := func(src string) (string, bool) {
		if docLoaded[src] {
			t := docCache[src]
			return t, t != ""
		}
		docLoaded[src] = true
		t, ok := loadTreeSearchDoc(ctx, tsCfg, src)
		if ok {
			docCache[src] = t
		}
		return t, ok
	}

	// Count how many chunks hit each (source, sectionRef) to detect multi-chunk merges.
	type secKey struct {
		src string
		ref string
	}
	seenExpanded := make(map[secKey]bool)

	// loadSection resolves a section from doc_nodes first, then the loaded
	// document text (stored extraction / disk) as fallback.
	loadSection := func(src, ref string) (*ExtractedSection, bool) {
		if cfg.IndexDir != "" || len(cfg.IndexNames) > 0 {
			if sec, ok := indexedSectionFromIndexes(ctx, cfg.IndexDir, cfg.IndexNames, cfg.IndexDirs, src, ref); ok {
				return sec, true
			}
		}
		docText, ok := loadDoc(src)
		if !ok {
			return nil, false
		}
		sec, err := ExtractMarkdownSection(docText, ref)
		if err != nil || sec == nil {
			return nil, false
		}
		return sec, true
	}

	var out []SearchResult
	totalChars := 0

	for _, r := range results {
		if cfg.DisableParentMerge {
			out = append(out, r)
			totalChars += len(r.Text)
			continue
		}
		if applied, _ := r.Metadata["neighbor_window_applied"].(bool); applied {
			out = append(out, r)
			totalChars += len(r.Text)
			continue
		}
		src := resultSourcePath(r)
		secRef := resultSectionRef(r)
		if src == "" || secRef == "" {
			out = append(out, r)
			totalChars += len(r.Text)
			continue
		}

		// Try expanding/merging this chunk to its intact parent section.
		sec, ok := loadSection(src, secRef)
		if !ok || sec == nil || strings.TrimSpace(sec.Text) == "" {
			out = append(out, r)
			totalChars += len(r.Text)
			continue
		}

		key := secKey{src: src, ref: sec.ID}
		if seenExpanded[key] {
			// Already merged/included this intact section at a higher rank.
			continue
		}

		// Only expand if the intact section fits within MaxSectionChars and remaining budget.
		if len(sec.Text) <= cfg.MaxSectionChars && totalChars+len(sec.Text) <= cfg.MaxTotalChars {
			seenExpanded[key] = true
			merged := r
			merged.Text = sec.Text
			metaCopy := make(map[string]any, len(r.Metadata)+2)
			for k, v := range r.Metadata {
				metaCopy[k] = v
			}
			metaCopy["section_id"] = sec.ID
			metaCopy["section_title"] = sec.Title
			metaCopy["section_expanded"] = true
			merged.Metadata = metaCopy
			out = append(out, merged)
			totalChars += len(merged.Text)
			continue
		}

		// Oversized section: keep original focused chunk untouched.
		out = append(out, r)
		totalChars += len(r.Text)
	}

	// Pass 2: Deterministic Cross-Reference Following on top K results.
	scanLimit := cfg.CrossRefScanTopK
	if scanLimit > len(out) {
		scanLimit = len(out)
	}
	addedCrossRefs := 0
	if cfg.DisableCrossRef {
		scanLimit = 0
	}
	for i := 0; i < scanLimit && addedCrossRefs < cfg.MaxCrossRefs; i++ {
		src := resultSourcePath(out[i])
		if src == "" {
			continue
		}
		refs := ExtractCrossReferences(out[i].Text)
		if len(refs) == 0 {
			continue
		}
		for _, target := range refs {
			if addedCrossRefs >= cfg.MaxCrossRefs {
				break
			}
			sec, ok := loadSection(src, target)
			if !ok || sec == nil || strings.TrimSpace(sec.Text) == "" {
				continue
			}
			key := secKey{src: src, ref: sec.ID}
			if seenExpanded[key] {
				continue
			}
			if len(sec.Text) > cfg.MaxSectionChars || totalChars+len(sec.Text) > cfg.MaxTotalChars {
				continue
			}
			seenExpanded[key] = true
			addedCrossRefs++

			header := fmt.Sprintf("[Cross-Referenced Section %s: %s — %s]\n", sec.ID, src, sec.Title)
			refResult := SearchResult{
				Text:  header + sec.Text,
				Score: out[i].Score * 0.98,
				Metadata: map[string]any{
					"source":         src,
					"section_id":     sec.ID,
					"section_title":  sec.Title,
					"cross_ref_from": target,
				},
			}
			// Insert right after the referencing passage so it stays high in prompt order
			// and survives end-truncation on fixed-context native backends (e.g. EIF).
			insertAt := i + 1
			out = append(out, SearchResult{})
			copy(out[insertAt+1:], out[insertAt:])
			out[insertAt] = refResult
			i++ // advance past the newly inserted cross-reference
			if scanLimit < len(out) {
				scanLimit++
			}
			totalChars += len(refResult.Text)
		}
	}

	return out
}

func resultSectionRef(r SearchResult) string {
	if r.Metadata == nil {
		return ""
	}
	if v, ok := r.Metadata["section_id"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v, ok := r.Metadata["section_title"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return ""
}

// searcherIndexScope extracts IndexDir, deterministic sorted IndexNames, and
// per-index IndexDirs from a concrete Searcher so LLM-free section expansion
// can load full document text even when MultiSearcher spans multiple dirs.
func searcherIndexScope(s Searcher) (string, []string, map[string]string) {
	switch v := s.(type) {
	case *LeannSearcher:
		if v != nil && v.config.IndexDir != "" && v.name != "" {
			return v.config.IndexDir, []string{v.name}, map[string]string{v.name: v.config.IndexDir}
		}
	case *MultiSearcher:
		if v != nil && len(v.searchers) > 0 {
			var names []string
			dirs := make(map[string]string, len(v.searchers))
			for name, sub := range v.searchers {
				if sub != nil && sub.config.IndexDir != "" {
					names = append(names, name)
					dirs[name] = sub.config.IndexDir
				}
			}
			sort.Strings(names)
			if len(names) > 0 {
				return dirs[names[0]], names, dirs
			}
		}
	}
	return "", nil, nil
}
