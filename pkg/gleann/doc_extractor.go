// Package gleann provides doc_extractor.go — the bridge between markitdown CLI
// output and the PluginResult graph-ready format. This enables Layer 0 document
// extraction: Go calls markitdown → gets markdown → builds PluginResult with
// the same node/edge structure as the Python plugin.
package gleann

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// DocExtractor is the unified document extraction interface.
// It tries multiple layers in order:
//   - Layer 1: Plugin server (highest quality, e.g. Docling for PDF)
//   - Layer 0: markitdown CLI (Python CLI, intermediate quality)
//   - Layer -1: Go-native extraction (zero deps, always available)
type DocExtractor struct {
	native     *NativeExtractor
	markitdown *MarkItDownExtractor
	plugins    *PluginManager
}

// NewDocExtractor creates a new extractor with optional layers.
// The NativeExtractor is always created as fallback.
func NewDocExtractor(mid *MarkItDownExtractor, pm *PluginManager) *DocExtractor {
	return &DocExtractor{
		native:     NewNativeExtractor(),
		markitdown: mid,
		plugins:    pm,
	}
}

// Extract tries to extract document content from the given file path.
// Priority: Plugin server → markitdown CLI → Go-native.
// Returns a PluginResult with graph-ready nodes and edges.
func (de *DocExtractor) Extract(filePath string) (*PluginResult, error) {
	ext := strings.ToLower(filepath.Ext(filePath))

	// Layer 1: Plugin server (higher quality, e.g. Docling for PDF).
	if de.plugins != nil {
		if plugin := de.plugins.FindDocumentExtractor(ext); plugin != nil {
			result, err := de.plugins.ProcessStructured(plugin, filePath)
			if err == nil {
				return result, nil
			}
			// Plugin failed — fall through to CLI.
		}
	}

	// Layer 0: markitdown CLI (no Python server needed, but needs markitdown installed).
	if de.markitdown != nil && de.markitdown.CanHandle(ext) {
		result, err := de.ExtractWithCLI(filePath)
		if err == nil {
			return result, nil
		}
		// CLI failed — fall through to native.
	}

	// Layer -1: Go-native (zero external deps, always available).
	if de.native != nil && de.native.CanHandle(ext) {
		return de.ExtractNative(filePath)
	}

	return nil, fmt.Errorf("no extractor available for %s", ext)
}

// ExtractNative converts a file via pure-Go parsers and builds a PluginResult.
func (de *DocExtractor) ExtractNative(filePath string) (*PluginResult, error) {
	if de.native == nil {
		return nil, fmt.Errorf("native extractor not available")
	}

	markdown, err := de.native.Extract(filePath)
	if err != nil {
		return nil, fmt.Errorf("native extract: %w", err)
	}

	return MarkdownToPluginResult(markdown, filePath), nil
}

// ExtractWithCLI converts a file via markitdown CLI and builds a PluginResult
// using Go-native heading parsing. This mirrors what section_parser.py does
// on the Python side, producing identical node/edge structure.
func (de *DocExtractor) ExtractWithCLI(filePath string) (*PluginResult, error) {
	if de.markitdown == nil || !de.markitdown.Available() {
		return nil, fmt.Errorf("markitdown CLI not available")
	}

	markdown, err := de.markitdown.Extract(filePath)
	if err != nil {
		return nil, fmt.Errorf("markitdown extract: %w", err)
	}

	return MarkdownToPluginResult(markdown, filePath), nil
}

// MarkdownToPluginResult converts raw markdown text into a PluginResult
// with the same graph-ready node/edge structure as the Python section_parser.
//
// Node types:
//   - Document: {_type: "Document", path, title, format, word_count}
//   - Section:  {_type: "Section", id, heading, level, content, summary, order}
//
// Edge types:
//   - HAS_SECTION:    Document → top-level Section
//   - HAS_SUBSECTION: Section → child Section
//
// LargeSectionThresholdChars is the character budget above which a section (or
// an unheaded long document) is automatically split into navigable child
// sub-sections ("Part 1", "Part 2", ...) at page or paragraph boundaries without
// requiring any LLM call (~12,000 chars ≈ 3,000 tokens).
const LargeSectionThresholdChars = 12000

// ExtractedSection is one section (including its nested subsections) returned
// by ExtractMarkdownSection.
type ExtractedSection struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Level     int    `json:"level"`
	Summary   string `json:"summary,omitempty"`
	StartPage int    `json:"start_page,omitempty"`
	EndPage   int    `json:"end_page,omitempty"`
	Text      string `json:"text"`
	Tokens    int    `json:"tokens"`
}

func MarkdownToPluginResult(markdown, sourcePath string) *PluginResult {
	sections := parseHeadingsWithSplits(markdown, LargeSectionThresholdChars)
	docID := "doc:" + sourcePath

	// Infer title from first H1 heading, or filename.
	title := filepath.Base(sourcePath)
	for _, s := range sections {
		if s.level == 1 {
			title = s.heading
			break
		}
	}

	// Word count.
	wordCount := len(strings.Fields(markdown))

	// Summary and Hash
	summaryStr := ExtractSummary(markdown)
	hashBytes := sha256.Sum256([]byte(markdown))
	hashStr := hex.EncodeToString(hashBytes[:])

	// Infer format from extension.
	ext := strings.TrimPrefix(filepath.Ext(sourcePath), ".")
	if ext == "" {
		ext = "md"
	}

	result := &PluginResult{}

	// Document node.
	result.Nodes = append(result.Nodes, PluginNode{
		Type: "Document",
		Data: map[string]any{
			"_type":      "Document",
			"rpath":      sourcePath,
			"vpath":      sourcePath, // Optional: Can be overridden by the indexer
			"title":      title,
			"format":     ext,
			"hash":       hashStr,
			"summary":    summaryStr,
			"word_count": wordCount,
		},
	})

	// Section nodes + edges.
	for _, sec := range sections {
		sectionID := docID + ":" + sec.id
		secSummary := formatSectionSummary(sec)

		data := map[string]any{
			"_type":      "Section",
			"id":         sectionID,
			"heading":    sec.heading,
			"level":      sec.level,
			"content":    sec.content,
			"summary":    secSummary,
			"order":      sec.order,
			"start_char": sec.startChar,
			"end_char":   sec.endChar,
		}
		if sec.startPage > 0 {
			data["start_page"] = sec.startPage
			data["end_page"] = sec.endPage
		}

		result.Nodes = append(result.Nodes, PluginNode{
			Type: "Section",
			Data: data,
		})

		// Edge: parent → this section.
		if sec.parentID == "" {
			// Top-level → Document has it.
			result.Edges = append(result.Edges, PluginEdge{
				Type: "HAS_SECTION",
				From: docID,
				To:   sectionID,
			})
		} else {
			// Subsection → parent section has it.
			result.Edges = append(result.Edges, PluginEdge{
				Type: "HAS_SUBSECTION",
				From: docID + ":" + sec.parentID,
				To:   sectionID,
			})
		}
	}

	return result
}

// --- internal heading parser (mirrors ParseMarkdownHeadings but builds local IDs) ---

type parsedSection struct {
	id        string
	heading   string
	level     int
	content   string
	parentID  string
	order     int
	startChar int
	endChar   int
	startPage int
	endPage   int
}

// parseHeadingsWithSplits extracts Markdown headings and automatically subdivides
// oversized sections (or unheaded documents exceeding maxChars) into navigable
// child parts along page markers ("--- Page N ---") or paragraph boundaries.
func parseHeadingsWithSplits(markdown string, maxChars int) []parsedSection {
	sections := parseHeadings(markdown)
	if maxChars <= 0 {
		return sections
	}
	return splitLargeSections(markdown, sections, maxChars)
}

// parseHeadings extracts sections from markdown, assigning IDs like "s0", "s0.0", "s0.0.1".
func parseHeadings(markdown string) []parsedSection {
	lines := strings.Split(markdown, "\n")
	lineOffsets := make([]int, len(lines)+1)
	for i, l := range lines {
		lineOffsets[i+1] = lineOffsets[i] + len(l) + 1
	}
	totalLen := len(markdown)

	hdrs := scanMarkdownHeadings(lines)

	if len(hdrs) == 0 || isPageOnlyOutline(hdrs) {
		if promoted, ok := promoteSemanticHeadings(lines, hdrs); ok {
			lines = promoted.lines
			lineOffsets = make([]int, len(lines)+1)
			for i, l := range lines {
				lineOffsets[i+1] = lineOffsets[i] + len(l) + 1
			}
			totalLen = 0
			if len(lines) > 0 {
				totalLen = lineOffsets[len(lines)] - 1
			}
			hdrs = promoted.hdrs
		}
	}

	if len(hdrs) == 0 {
		return nil
	}

	sections := make([]parsedSection, 0, len(hdrs))
	parentStack := make([]struct {
		id    string
		level int
	}, 0)
	childCounters := map[string]int{}

	for idx, h := range hdrs {
		contentStart := h.lineIdx + 1
		contentEnd := len(lines)
		if idx+1 < len(hdrs) {
			contentEnd = hdrs[idx+1].lineIdx
		}
		content := strings.TrimSpace(strings.Join(lines[contentStart:contentEnd], "\n"))
		startChar := lineOffsets[h.lineIdx]
		endChar := lineOffsets[contentEnd]
		if endChar > totalLen {
			endChar = totalLen
		}
		if endChar < startChar {
			endChar = startChar
		}
		sp, ep := extractPageRange(content)

		// Find parent.
		for len(parentStack) > 0 && parentStack[len(parentStack)-1].level >= h.level {
			parentStack = parentStack[:len(parentStack)-1]
		}
		parentID := ""
		if len(parentStack) > 0 {
			parentID = parentStack[len(parentStack)-1].id
		}

		order := childCounters[parentID]
		childCounters[parentID] = order + 1

		var sectionID string
		if parentID != "" {
			sectionID = parentID + "." + smallItoa(order)
		} else {
			sectionID = "s" + smallItoa(order)
		}

		sections = append(sections, parsedSection{
			id:        sectionID,
			heading:   h.title,
			level:     h.level,
			content:   content,
			parentID:  parentID,
			order:     order,
			startChar: startChar,
			endChar:   endChar,
			startPage: sp,
			endPage:   ep,
		})

		parentStack = append(parentStack, struct {
			id    string
			level int
		}{sectionID, h.level})
	}

	return sections
}

type parsedHdr struct {
	lineIdx int
	level   int
	title   string
}

type promotedOutline struct {
	lines []string
	hdrs  []parsedHdr
}

var (
	rePageHeading     = regexp.MustCompile(`(?i)^page\s+\d+$`)
	reSemanticLevel2  = regexp.MustCompile(`(?i)^(?:part\s+[ivxlcdm0-9]+|item\s+\d+[a-z]?|chapter\s+\d+|appendix\s+[a-z0-9]+|annex\s+[a-z0-9]+|exhibit\s+\d+(?:\.\d+)*|bölüm\s+\d+|ek\s+[a-z0-9]+)(?:[\s.:–—-].*)?$`)
	reSemanticLevel3  = regexp.MustCompile(`(?i)^(?:note\s+\d+(?:\.\d+)*|section\s+\d+(?:\.\d+)*|madde\s+\d+(?:\.\d+)*)(?:[\s.:–—-].*)?$`)
	reLeadingRefProse = regexp.MustCompile(`(?i)^(?:see|refer\s+to|as\s+described|in\s+|for\s+|the\s+|this\s+|bkz\.?|bakınız)`)
)

// isPageOnlyOutline reports whether hdrs contains only an optional H1 document
// title plus flat "## Page N" headings (typical of raw PDF-to-Markdown output).
func isPageOnlyOutline(hdrs []parsedHdr) bool {
	if len(hdrs) == 0 {
		return false
	}
	pageCount := 0
	for i, h := range hdrs {
		if i == 0 && h.level == 1 {
			continue
		}
		if rePageHeading.MatchString(strings.TrimSpace(h.title)) {
			pageCount++
			continue
		}
		return false
	}
	return pageCount > 0
}

// matchSemanticHeading checks whether a standalone plain-text line is a genuine
// structural heading (e.g. "Item 7A. Quantitative...", "Note 16 — Leases",
// "Appendix B", "Bölüm 3") and returns its heading level (2 or 3).
func matchSemanticHeading(line string) int {
	t := strings.TrimSpace(strings.Trim(line, "*_ "))
	if len(t) < 4 || len(t) > 140 {
		return 0
	}
	// Reject TOC dot-leader entries and sentence-like prose references.
	if strings.Contains(t, "....") || strings.Contains(t, ". . .") {
		return 0
	}
	if reLeadingRefProse.MatchString(t) {
		return 0
	}
	// Reject full prose sentences ending with a period after many words.
	if strings.HasSuffix(t, ".") && len(strings.Fields(t)) > 12 {
		return 0
	}
	if reSemanticLevel2.MatchString(t) {
		return 2
	}
	if reSemanticLevel3.MatchString(t) {
		return 3
	}
	return 0
}

// promoteSemanticHeadings scans page-delimited or headingless text for genuine
// structural headings (Item/Note/Part/Appendix/Section/Bölüm/Madde). When at
// least one semantic heading is found, "## Page N" lines are converted to
// "--- Page N ---" markers so every promoted section retains [p. N-M] page
// ranges while forming a real hierarchical TOC.
func promoteSemanticHeadings(origLines []string, origHdrs []parsedHdr) (promotedOutline, bool) {
	lines := make([]string, len(origLines))
	copy(lines, origLines)

	var rootHdr *parsedHdr
	if len(origHdrs) > 0 && origHdrs[0].level == 1 {
		h := origHdrs[0]
		rootHdr = &h
	}

	// Convert "## Page N" headings to "--- Page N ---" so extractPageRange tracks pages.
	pageLineSet := make(map[int]bool)
	for _, h := range origHdrs {
		if h.level > 1 && rePageHeading.MatchString(strings.TrimSpace(h.title)) {
			fields := strings.Fields(h.title)
			if len(fields) == 2 {
				lines[h.lineIdx] = "--- Page " + fields[1] + " ---"
				pageLineSet[h.lineIdx] = true
			}
		}
	}

	var semantic []parsedHdr
	inFence := false
	for i, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || pageLineSet[i] {
			continue
		}
		if rootHdr != nil && i == rootHdr.lineIdx {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		// Require a boundary before the line (start of doc, blank line, page marker, or previous heading).
		if i > 0 {
			prev := strings.TrimSpace(lines[i-1])
			if prev != "" && !isPageMarkerLine(prev) && !strings.HasPrefix(prev, "#") {
				continue
			}
		}
		if lvl := matchSemanticHeading(trimmed); lvl > 0 {
			semantic = append(semantic, parsedHdr{
				lineIdx: i,
				level:   lvl,
				title:   strings.TrimSpace(strings.Trim(trimmed, "*_ ")),
			})
		}
	}

	if len(semantic) == 0 {
		return promotedOutline{}, false
	}

	var outHdrs []parsedHdr
	if rootHdr != nil {
		outHdrs = append(outHdrs, *rootHdr)
	}
	outHdrs = append(outHdrs, semantic...)
	return promotedOutline{lines: lines, hdrs: outHdrs}, true
}

func scanMarkdownHeadings(lines []string) []parsedHdr {
	var hdrs []parsedHdr
	inFence := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.HasPrefix(trimmed, "#") {
			continue
		}
		hashes := 0
		for _, ch := range trimmed {
			if ch == '#' {
				hashes++
			} else {
				break
			}
		}
		if hashes < 1 || hashes > 6 {
			continue
		}
		rest := strings.TrimSpace(trimmed[hashes:])
		if rest == "" {
			continue
		}
		hdrs = append(hdrs, parsedHdr{lineIdx: i, level: hashes, title: rest})
	}
	return hdrs
}

// PromoteSemanticHeadingsMarkdown rewrites page-delimited ("## Page N") or
// headingless document markdown by promoting standalone structural headings
// (PART, Item, Note, Appendix, Chapter, Section, Bölüm, Madde, Ek) into real
// ATX Markdown headings ("## ..." / "### ...") while converting "## Page N"
// into "--- Page N ---" markers. Markdown that already contains semantic
// headings is returned unchanged, and repeated calls are idempotent.
func PromoteSemanticHeadingsMarkdown(markdown string) string {
	lines := strings.Split(markdown, "\n")
	hdrs := scanMarkdownHeadings(lines)
	if len(hdrs) > 0 && !isPageOnlyOutline(hdrs) {
		return markdown
	}
	promoted, ok := promoteSemanticHeadings(lines, hdrs)
	if !ok {
		return markdown
	}
	for _, h := range promoted.hdrs {
		if h.lineIdx < 0 || h.lineIdx >= len(promoted.lines) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(promoted.lines[h.lineIdx]), "#") {
			continue
		}
		promoted.lines[h.lineIdx] = strings.Repeat("#", h.level) + " " + h.title
	}
	return strings.Join(promoted.lines, "\n")
}

func splitLargeSections(markdown string, sections []parsedSection, maxChars int) []parsedSection {
	if len(sections) == 0 {
		if len(markdown) <= maxChars {
			return nil
		}
		parts := splitTextIntoParts(markdown, maxChars, 0)
		out := make([]parsedSection, 0, len(parts))
		for i, p := range parts {
			title := "Part " + smallItoa(i+1)
			if p.startPage > 0 {
				title += " " + formatPageTag(p.startPage, p.endPage)
			}
			out = append(out, parsedSection{
				id:        "s" + smallItoa(i),
				heading:   title,
				level:     1,
				content:   p.text,
				order:     i,
				startChar: p.startChar,
				endChar:   p.endChar,
				startPage: p.startPage,
				endPage:   p.endPage,
			})
		}
		return out
	}

	out := make([]parsedSection, 0, len(sections))
	for _, sec := range sections {
		if len(sec.content) <= maxChars {
			out = append(out, sec)
			continue
		}
		parts := splitTextIntoParts(sec.content, maxChars, sec.startChar)
		if len(parts) <= 1 {
			out = append(out, sec)
			continue
		}
		// Keep parent section node (preserving its summary & span) and attach
		// navigable child sub-parts under it.
		parentSec := sec
		parentSec.content = firstParagraph(sec.content, 200)
		out = append(out, parentSec)
		childLevel := sec.level + 1
		if childLevel > 6 {
			childLevel = 6
		}
		for i, p := range parts {
			title := sec.heading + " — Part " + smallItoa(i+1)
			if p.startPage > 0 {
				title += " " + formatPageTag(p.startPage, p.endPage)
			}
			out = append(out, parsedSection{
				id:        sec.id + ".p" + smallItoa(i),
				heading:   title,
				level:     childLevel,
				content:   p.text,
				parentID:  sec.id,
				order:     i,
				startChar: p.startChar,
				endChar:   p.endChar,
				startPage: p.startPage,
				endPage:   p.endPage,
			})
		}
	}
	return out
}

type textPart struct {
	text      string
	startChar int
	endChar   int
	startPage int
	endPage   int
}

func splitTextIntoParts(text string, maxChars, baseOffset int) []textPart {
	paras := strings.Split(text, "\n\n")
	var parts []textPart
	var cur strings.Builder
	curStart := baseOffset
	cursor := baseOffset

	flush := func() {
		body := strings.TrimSpace(cur.String())
		if body == "" {
			cur.Reset()
			return
		}
		sp, ep := extractPageRange(body)
		parts = append(parts, textPart{
			text:      body,
			startChar: curStart,
			endChar:   curStart + cur.Len(),
			startPage: sp,
			endPage:   ep,
		})
		cur.Reset()
	}

	for _, raw := range paras {
		para := strings.TrimSpace(raw)
		step := len(raw) + 2
		if para == "" {
			cursor += step
			continue
		}
		// Start a new part cleanly before a page marker if current buffer is already substantial.
		startsPage := isPageMarkerLine(para)
		if cur.Len() > 0 && (cur.Len()+len(para)+2 > maxChars || (startsPage && cur.Len() >= maxChars/2)) {
			flush()
			curStart = cursor
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		} else {
			curStart = cursor
		}
		cur.WriteString(para)
		cursor += step
	}
	flush()
	return parts
}

func isPageMarkerLine(s string) bool {
	return parsePageMarkerNum(s) > 0
}

func parsePageMarkerNum(line string) int {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "--- Page ") || !strings.HasSuffix(t, " ---") {
		return 0
	}
	mid := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(t, "--- Page "), " ---"))
	n := 0
	if len(mid) == 0 {
		return 0
	}
	for i := 0; i < len(mid); i++ {
		if mid[i] < '0' || mid[i] > '9' {
			return 0
		}
		n = n*10 + int(mid[i]-'0')
	}
	return n
}

func extractPageRange(text string) (int, int) {
	first, last := 0, 0
	for _, line := range strings.Split(text, "\n") {
		if n := parsePageMarkerNum(line); n > 0 {
			if first == 0 || n < first {
				first = n
			}
			if n > last {
				last = n
			}
		}
	}
	return first, last
}

func formatPageTag(startPage, endPage int) string {
	if startPage <= 0 {
		return ""
	}
	if endPage <= startPage {
		return "(p. " + smallItoa(startPage) + ")"
	}
	return "(p. " + smallItoa(startPage) + "-" + smallItoa(endPage) + ")"
}

func formatSectionSummary(sec parsedSection) string {
	base := firstParagraph(sec.content, 200)
	if sec.startPage <= 0 {
		return base
	}
	tag := "[p. " + smallItoa(sec.startPage)
	if sec.endPage > sec.startPage {
		tag += "-" + smallItoa(sec.endPage)
	}
	tag += "]"
	if base == "" {
		return tag
	}
	return tag + " " + base
}

// ExtractMarkdownSection locates a section by short ID (e.g. "s0.1", "s0.p0"),
// full graph node ID ("doc:path:s0.1"), exact case-insensitive heading title,
// or unambiguous case-insensitive title substring, and returns the section text
// together with all of its nested descendant sections in document order.
func ExtractMarkdownSection(markdown, sectionRef string) (*ExtractedSection, error) {
	ref := strings.TrimSpace(sectionRef)
	if ref == "" {
		return nil, fmt.Errorf("section reference is empty")
	}
	// Strip full graph ID prefix "doc:<path>:<id>" -> "<id>".
	shortRef := ref
	if strings.HasPrefix(shortRef, "doc:") {
		if idx := strings.LastIndexByte(shortRef, ':'); idx >= 0 && idx+1 < len(shortRef) {
			shortRef = shortRef[idx+1:]
		}
	}

	sections := parseHeadingsWithSplits(markdown, LargeSectionThresholdChars)
	if len(sections) == 0 {
		return nil, fmt.Errorf("document has no sections matching %q", sectionRef)
	}

	matchIdx := -1
	// 1. Exact ID match.
	for i, s := range sections {
		if s.id == shortRef {
			matchIdx = i
			break
		}
	}
	// 2. Exact case-insensitive heading title match.
	if matchIdx < 0 {
		for i, s := range sections {
			if strings.EqualFold(s.heading, ref) {
				matchIdx = i
				break
			}
		}
	}
	// 3. Unambiguous case-insensitive substring match on heading title.
	if matchIdx < 0 {
		lower := strings.ToLower(ref)
		var hits []int
		for i, s := range sections {
			if strings.Contains(strings.ToLower(s.heading), lower) {
				hits = append(hits, i)
			}
		}
		if len(hits) == 1 {
			matchIdx = hits[0]
		} else if len(hits) > 1 {
			var names []string
			for _, idx := range hits {
				names = append(names, fmt.Sprintf("%s (%s)", sections[idx].id, sections[idx].heading))
			}
			return nil, fmt.Errorf("section %q matches multiple headings: %s", sectionRef, strings.Join(names, ", "))
		}
	}
	if matchIdx < 0 {
		return nil, fmt.Errorf("section %q not found", sectionRef)
	}

	root := sections[matchIdx]
	// Collect root + all descendant sections (parentID chain rooted at root.id).
	included := map[string]bool{root.id: true}
	var parts []string
	appendSec := func(s parsedSection) {
		var sb strings.Builder
		if s.level >= 1 && s.level <= 6 {
			sb.WriteString(strings.Repeat("#", s.level))
			sb.WriteByte(' ')
		}
		sb.WriteString(s.heading)
		if body := strings.TrimSpace(s.content); body != "" {
			sb.WriteString("\n\n")
			sb.WriteString(body)
		}
		parts = append(parts, sb.String())
	}

	sp, ep := root.startPage, root.endPage
	hasSplitChildren := false
	for i := matchIdx + 1; i < len(sections); i++ {
		if sections[i].parentID == root.id && strings.HasPrefix(sections[i].id, root.id+".p") {
			hasSplitChildren = true
			break
		}
	}
	if !hasSplitChildren {
		appendSec(root)
	} else {
		parts = append(parts, strings.Repeat("#", max(1, min(root.level, 6)))+" "+root.heading)
	}

	for i := matchIdx + 1; i < len(sections); i++ {
		s := sections[i]
		if included[s.parentID] {
			included[s.id] = true
			appendSec(s)
			if s.startPage > 0 && (sp == 0 || s.startPage < sp) {
				sp = s.startPage
			}
			if s.endPage > ep {
				ep = s.endPage
			}
		}
	}

	joined := strings.Join(parts, "\n\n")
	return &ExtractedSection{
		ID:        root.id,
		Title:     root.heading,
		Level:     root.level,
		Summary:   formatSectionSummary(root),
		StartPage: sp,
		EndPage:   ep,
		Text:      joined,
		Tokens:    (len(joined) + 3) / 4,
	}, nil
}

// firstParagraph returns the first substantive prose paragraph (skipping
// headings, "--- Page N ---" page markers, and boilerplate lines such as
// "Table of Contents" or dot-leader TOC entries), truncated to maxLen.
// If only boilerplate paragraphs exist, it falls back to the first non-empty
// non-heading paragraph so summaries are never unexpectedly blank.
func firstParagraph(text string, maxLen int) string {
	truncate := func(s string) string {
		if len(s) > maxLen {
			cut := s[:maxLen]
			if idx := strings.LastIndex(cut, " "); idx > 0 {
				cut = cut[:idx]
			}
			return cut + "..."
		}
		return s
	}

	var fallback string
	for _, para := range strings.Split(text, "\n\n") {
		var proseLines []string
		for _, line := range strings.Split(para, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || isPageMarkerLine(trimmed) {
				continue
			}
			proseLines = append(proseLines, trimmed)
		}
		cleaned := strings.TrimSpace(strings.Join(proseLines, " "))
		if cleaned == "" {
			continue
		}
		if fallback == "" {
			fallback = cleaned
		}
		if isBoilerplateSummary(cleaned) {
			continue
		}
		return truncate(cleaned)
	}
	if fallback != "" {
		return truncate(fallback)
	}
	return ""
}

// isBoilerplateSummary reports whether s is a non-informative header/TOC/
// separator line (e.g. "Table of Contents", "Page 4", "Item 1 ..... 5") that
// should be skipped in favor of substantive prose when extracting summaries.
func isBoilerplateSummary(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(strings.Trim(s, "*_:-–—|•· ")))
	if lower == "" {
		return true
	}
	switch lower {
	case "table of contents", "contents", "index", "içindekiler", "icindekiler",
		"page", "confidential", "proprietary", "draft", "appendix", "references":
		return true
	}
	// Dot-leader TOC entries (e.g. "Item 1. Business ........ 4")
	if strings.Contains(s, "....") || strings.Contains(s, ". . . .") {
		return true
	}
	// Purely numeric / punctuation / page-number lines (e.g. "42", "- 4 -", "F-12")
	letters := 0
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || r > 127 {
			letters++
		}
	}
	return letters < 3
}

// smallItoa converts int to string without strconv.
func smallItoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
