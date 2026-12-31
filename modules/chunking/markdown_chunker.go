package chunking

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MarkdownSection represents a heading-delimited section from structured JSON.
type MarkdownSection struct {
	ID       string   `json:"id"`
	Heading  string   `json:"heading"`
	Level    int      `json:"level"`
	Content  string   `json:"content"`
	Summary  string   `json:"summary"`
	ParentID string   `json:"parent_id,omitempty"`
	Order    int      `json:"order"`
	Children []string `json:"children,omitempty"`
}

// DocumentMeta holds top-level document metadata from the plugin.
type DocumentMeta struct {
	Title     string `json:"title"`
	Format    string `json:"format"`
	PageCount *int   `json:"page_count,omitempty"`
	WordCount int    `json:"word_count"`
	Summary   string `json:"summary"`
}

// StructuredDocument is the full response from the plugin /convert endpoint.
type StructuredDocument struct {
	Document DocumentMeta      `json:"document"`
	Sections []MarkdownSection `json:"sections"`
	Markdown string            `json:"markdown"`
}

// MarkdownChunk is a chunk with hierarchical context preserved.
type MarkdownChunk struct {
	// Text is the chunk text WITH the context header prepended.
	Text string
	// RawText is the chunk text WITHOUT context header.
	RawText string
	// SectionID is the parent section ID (e.g. "s0.1").
	SectionID string
	// SectionPath is the full heading breadcrumb, e.g. ["Introduction", "Background"].
	SectionPath []string
	// HeadingLevel of the parent section (1-6).
	HeadingLevel int
	// DocTitle from the document metadata.
	DocTitle string
	// Metadata carries all indexing metadata for this chunk.
	Metadata map[string]any
}

// MarkdownChunker splits structured documents into context-aware chunks
// that preserve heading hierarchy as a breadcrumb context header.
type MarkdownChunker struct {
	ChunkSize    int
	ChunkOverlap int
	splitter     *SentenceSplitter
	// plainMarks makes a "--- Page N ---" line ordinary text, see SetPageMarks.
	plainMarks bool
}

// SetPageMarks says whether a "--- Page N ---" line marks the start of a page,
// which gives the passages after it their page number (the default). Off, it is
// text like any other: for a document that was not split into pages.
func (mc *MarkdownChunker) SetPageMarks(on bool) {
	mc.plainMarks = !on
	mc.splitter.plainMarks = !on
}

// SetMaxTokens limits chunks by estimated tokens, breadcrumb header included
// (see SentenceSplitter.MaxTokens). 0 goes back to words.
func (mc *MarkdownChunker) SetMaxTokens(n int) { mc.splitter.MaxTokens = max(n, 0) }

// under returns a chunker whose pieces leave room for header, which is put
// before each of them. A header that takes most of the budget gets no more
// than three quarters of it: tiny pieces would be worse than a cut one.
func (mc *MarkdownChunker) under(header string) *MarkdownChunker {
	limit := mc.splitter.MaxTokens
	if limit <= 0 || header == "" {
		return mc
	}
	sub, sp := *mc, *mc.splitter
	sp.MaxTokens = max(limit-mc.splitter.size(header), limit/4, 1)
	sub.splitter = &sp
	return &sub
}

// NewMarkdownChunker creates a new markdown-aware chunker.
func NewMarkdownChunker(chunkSize, chunkOverlap int) *MarkdownChunker {
	splitter := NewSentenceSplitter(chunkSize, chunkOverlap)
	// Use the splitter's normalised sizes so prose and tables share one budget
	// (a zero/negative chunkSize would otherwise split tables one row per chunk
	// while prose used the 512-word default).
	return &MarkdownChunker{
		ChunkSize:    splitter.ChunkSize,
		ChunkOverlap: splitter.ChunkOverlap,
		splitter:     splitter,
	}
}

// ChunkDocument splits a structured document into context-aware chunks.
func (mc *MarkdownChunker) ChunkDocument(doc *StructuredDocument) []MarkdownChunk {
	if doc == nil || len(doc.Sections) == 0 {
		return nil
	}

	// Build section lookup for path resolution.
	sectionMap := make(map[string]*MarkdownSection, len(doc.Sections))
	for i := range doc.Sections {
		sectionMap[doc.Sections[i].ID] = &doc.Sections[i]
	}

	var chunks []MarkdownChunk
	var rules repeatRules
	currentPage := 0

	for _, section := range doc.Sections {
		if !mc.hasText(section.Content) {
			if _, lastPage, _, _ := mc.scanPages(section.Content); lastPage > 0 {
				currentPage = lastPage
			}
			continue
		}

		// Build heading path: ["Introduction", "Background", "Implementation"]
		path := mc.buildSectionPath(section.ID, sectionMap)
		contextHeader := buildContextHeader(path)
		if mc.openingAsHeading(section) {
			contextHeader = ""
		}

		// Split section content into sub-chunks using table-aware splitter.
		textPieces := mc.under(contextHeader).chunkSectionContent(rules.shorten(section.Content))

		// A piece that holds only page marks (a page ends where a table or the
		// section ends) moves the page on, but is not a passage of its own.
		kept := 0
		for _, piece := range textPieces {
			if mc.hasText(piece.text) {
				kept++
			}
		}
		i := -1
		for _, piece := range textPieces {
			text := piece.text
			firstPage, lastPage, textPage, startsWithMarker := mc.scanPages(text)
			if !mc.hasText(text) {
				if lastPage > 0 {
					currentPage = lastPage
				}
				continue
			}
			i++
			chunkStartPage := currentPage
			if firstPage > 0 && (chunkStartPage == 0 || startsWithMarker) {
				chunkStartPage = firstPage
			}
			// The passage ends on the last page that has text in it: a mark at
			// its very end starts a page whose text is in the next passage.
			chunkEndPage := chunkStartPage
			if textPage > chunkEndPage {
				chunkEndPage = textPage
			}
			if lastPage > 0 {
				currentPage = lastPage
			}

			// Prepend context header to each chunk for richer embedding.
			enrichedText := text
			if contextHeader != "" {
				enrichedText = contextHeader + "\n\n" + text
			}

			metadata := map[string]any{
				"doc_title":     doc.Document.Title,
				"doc_format":    doc.Document.Format,
				"section_id":    section.ID,
				"section_title": section.Heading,
				"section_path":  strings.Join(path, " > "),
				"heading_level": section.Level,
				"chunk_index":   i,
				"total_chunks":  kept,
				"kind":          "docs",
				"is_test":       false,
				"is_vendor":     false,
			}
			if chunkStartPage > 0 {
				metadata["page"] = chunkStartPage
				if chunkEndPage > chunkStartPage {
					metadata["end_page"] = chunkEndPage
				}
			}
			if section.Summary != "" {
				metadata["section_summary"] = section.Summary
			}
			if piece.isTable {
				metadata["is_table"] = true
				for k, v := range piece.tableMeta {
					metadata[k] = v
				}
			}

			chunks = append(chunks, MarkdownChunk{
				Text:         enrichedText,
				RawText:      text,
				SectionID:    section.ID,
				SectionPath:  path,
				HeadingLevel: section.Level,
				DocTitle:     doc.Document.Title,
				Metadata:     metadata,
			})
		}
	}

	takeDateMarks(chunks, rules)
	return chunks
}

// ChunkMarkdown parses raw markdown by headings when structured JSON is
// unavailable (e.g. plain .md files on disk, not from plugin). This is the
// fallback path.
func (mc *MarkdownChunker) ChunkMarkdown(markdown string, source string) []MarkdownChunk {
	sections := ParseMarkdownHeadings(markdown)
	if len(sections) == 0 {
		// No headings — fall back to table-aware splitter.
		var rules repeatRules
		textPieces := mc.chunkSectionContent(rules.shorten(markdown))
		chunks := make([]MarkdownChunk, 0, len(textPieces))
		for i, piece := range textPieces {
			meta := map[string]any{
				"source":       source,
				"chunk_index":  i,
				"total_chunks": len(textPieces),
				"kind":         "docs",
				"ext":          FileExt(source),
				"is_test":      false,
				"is_vendor":    false,
			}
			if piece.isTable {
				meta["is_table"] = true
				for k, v := range piece.tableMeta {
					meta[k] = v
				}
			}
			chunks = append(chunks, MarkdownChunk{
				Text:     piece.text,
				RawText:  piece.text,
				Metadata: meta,
			})
		}
		takeDateMarks(chunks, rules)
		return chunks
	}

	// Wrap parsed sections into a StructuredDocument and reuse ChunkDocument.
	doc := &StructuredDocument{
		Document: DocumentMeta{Title: inferTitle(sections), Format: "md"},
		Sections: sections,
		Markdown: markdown,
	}
	chunks := mc.ChunkDocument(doc)
	// Inject source and ext into all metadata.
	ext := FileExt(source)
	for i := range chunks {
		chunks[i].Metadata["source"] = source
		chunks[i].Metadata["ext"] = ext
	}
	return chunks
}

// buildSectionPath walks up the parent chain to build the full heading breadcrumb.
func (mc *MarkdownChunker) buildSectionPath(
	sectionID string, lookup map[string]*MarkdownSection,
) []string {
	var path []string
	seen := map[string]bool{}
	for current := sectionID; current != "" && !seen[current] && len(path) < maxPathDepth; {
		seen[current] = true
		sec, ok := lookup[current]
		if !ok {
			break
		}
		path = append(path, sec.Heading)
		current = sec.ParentID
	}
	slices.Reverse(path)
	return path
}

// maxPathDepth ends a heading path whose parents form a very long chain.
const maxPathDepth = 64

func (mc *MarkdownChunker) hasText(s string) bool {
	if mc.plainMarks {
		return strings.TrimSpace(s) != ""
	}
	return hasSubstantiveSectionContent(s)
}

func (mc *MarkdownChunker) scanPages(s string) (first, last, textPage int, startsWithMarker bool) {
	if mc.plainMarks {
		return 0, 0, 0, false
	}
	return scanPageMarkers(s)
}

// maxTitleWords is the longest first line that is taken for a title.
const maxTitleWords = 10

// openingAsHeading reports whether the heading of a section is only the beginning
// of its text: the document plugin gives a document without headings its first line,
// cut at 100 bytes. Before every passage it made all of them look alike. A short
// first line that ends there is a title ("Rental agreement").
func (mc *MarkdownChunker) openingAsHeading(s MarkdownSection) bool {
	heading := strings.TrimSpace(strings.TrimRight(s.Heading, "\uFFFD")) // half a letter
	line, rest := "", s.Content
	for line == "" && rest != "" { // the first one that is no page mark
		if line, rest, _ = strings.Cut(rest, "\n"); !mc.hasText(line) {
			line = ""
		}
	}
	line = strings.TrimSpace(line)
	if s.Level != 0 || heading == "" || !strings.HasPrefix(line, heading) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(strings.TrimLeft(rest, " ")) // of the same sentence, in the text of a PDF
	return len(line) > len(heading) || unicode.IsLower(next) || strings.ContainsRune(".,;", rune(line[len(line)-1])) ||
		len(strings.Fields(line)) > maxTitleWords
}

// buildContextHeader formats a section path as a breadcrumb header.
// Example: "# Introduction > ## Background > ### Implementation"
func buildContextHeader(path []string) string {
	if len(path) == 0 {
		return ""
	}

	parts := make([]string, len(path))
	for i, heading := range path {
		level := i + 1
		if level > 6 {
			level = 6
		}
		parts[i] = strings.Repeat("#", level) + " " + heading
	}
	return strings.Join(parts, " > ")
}

// hasSubstantiveSectionContent returns true if s contains at least one non-empty
// line that is not a bare "--- Page N ---" page-marker divider.
func hasSubstantiveSectionContent(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if _, ok := parsePageMarkerLine(trimmed); ok {
			continue
		}
		return true
	}
	return false
}

// parsePageMarkerLine parses a "--- Page N ---" divider and returns N.
func parsePageMarkerLine(trimmed string) (int, bool) {
	if !strings.HasPrefix(trimmed, "--- Page ") || !strings.HasSuffix(trimmed, " ---") {
		return 0, false
	}
	numStr := strings.TrimSpace(trimmed[len("--- Page ") : len(trimmed)-len(" ---")])
	if numStr == "" {
		return 0, false
	}
	n := 0
	for _, r := range numStr {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	if n <= 0 {
		return 0, false
	}
	return n, true
}

func isPageMarker(line string) bool {
	_, ok := parsePageMarkerLine(strings.TrimSpace(line))
	return ok
}

// splitAtPageMarkers cuts text before and after every page marker line, so that
// each marker is a part of its own. Text without markers is returned whole.
func splitAtPageMarkers(text string) []string {
	if !strings.Contains(text, "--- Page ") {
		return []string{text}
	}
	var parts, lines []string
	flush := func() {
		if len(lines) > 0 {
			parts = append(parts, strings.Join(lines, "\n"))
			lines = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if isPageMarker(line) {
			flush()
			parts = append(parts, strings.TrimSpace(line))
			continue
		}
		lines = append(lines, line)
	}
	flush()
	return parts
}

func withoutPageMarkers(text string) string {
	parts := splitAtPageMarkers(text)
	if len(parts) == 1 && !isPageMarker(parts[0]) {
		return text
	}
	return strings.Join(slices.DeleteFunc(parts, isPageMarker), "\n")
}

// scanPageMarkers finds the first and last "--- Page N ---" marker numbers in s,
// the last one that has text after it (textPage), and reports whether the
// first non-empty line in s is itself a page marker.
func scanPageMarkers(s string) (first, last, textPage int, startsWithMarker bool) {
	seenNonEmpty := false
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if p, ok := parsePageMarkerLine(trimmed); ok {
			if !seenNonEmpty {
				startsWithMarker = true
			}
			if first == 0 {
				first = p
			}
			last = p
		} else {
			textPage = last
		}
		seenNonEmpty = true
	}
	return first, last, textPage, startsWithMarker
}

// IsMarkdownFile checks if a filename is a markdown file.
func IsMarkdownFile(filename string) bool {
	ext := strings.ToLower(filename)
	if idx := strings.LastIndex(ext, "."); idx >= 0 {
		ext = ext[idx:]
	}
	switch ext {
	case ".md", ".markdown", ".mdx", ".mdown", ".mkd", ".mkdn":
		return true
	}
	return false
}

// ParseMarkdownHeadings extracts heading structure from raw markdown text.
// This is the Go-side parser for when structured JSON is not available
// (e.g. indexing a local .md file directly or the Markdown of a plugin).
//
// Handles edge cases:
//   - Skips headings inside fenced code blocks (``` or ~~~)
//   - Skips YAML front matter (--- delimited at file start)
//   - Skips headings inside HTML comments (<!-- ... -->)
//   - Strips heading anchor tags ({#id}) and trailing hashes
//   - Supports setext-style headings (Title\n==== or Title\n----)
func ParseMarkdownHeadings(markdown string) []MarkdownSection {
	lines := strings.Split(markdown, "\n")

	type heading struct {
		lineIdx int
		level   int
		title   string
	}

	var headings []heading
	inFence := false
	inHTMLComment := false
	inFrontMatter := false
	frontMatterChecked := false

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)

		// --- YAML front matter (must be at very start of file) ---
		if !frontMatterChecked {
			frontMatterChecked = true
			if trimmed == "---" {
				inFrontMatter = true
				continue
			}
		}
		if inFrontMatter {
			if trimmed == "---" || trimmed == "..." {
				inFrontMatter = false
			}
			continue
		}

		// --- Fenced code blocks (``` or ~~~) ---
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}

		// --- HTML comments (single-line and multi-line) ---
		if strings.Contains(trimmed, "<!--") {
			if !strings.Contains(trimmed, "-->") {
				inHTMLComment = true
			}
			continue
		}
		if inHTMLComment {
			if strings.Contains(trimmed, "-->") {
				inHTMLComment = false
			}
			continue
		}

		// --- Setext-style headings: Title\n==== or Title\n---- ---
		if i > 0 && len(trimmed) >= 2 {
			if allSameChar(trimmed, '=') {
				prevTitle := strings.TrimSpace(lines[i-1])
				if prevTitle != "" && !strings.HasPrefix(prevTitle, "#") {
					headings = append(headings, heading{lineIdx: i - 1, level: 1, title: cleanHeading(prevTitle)})
				}
				continue
			}
			if allSameChar(trimmed, '-') {
				// Setext H2 requires a non-blank preceding line.
				// A standalone "---" with blank line before is a horizontal rule, not a heading.
				prevTitle := strings.TrimSpace(lines[i-1])
				if prevTitle != "" && prevTitle != "---" && !strings.HasPrefix(prevTitle, "#") {
					headings = append(headings, heading{lineIdx: i - 1, level: 2, title: cleanHeading(prevTitle)})
				}
				continue
			}
		}

		// --- ATX-style headings: # Title ---
		if !strings.HasPrefix(trimmed, "#") {
			continue
		}
		// Count leading '#' characters.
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
		// Must be followed by a space or end of string (commonmark spec).
		rest := trimmed[hashes:]
		if len(rest) > 0 && rest[0] != ' ' && rest[0] != '\t' {
			continue
		}
		title := cleanHeading(strings.TrimSpace(rest))
		if title == "" {
			continue
		}
		headings = append(headings, heading{lineIdx: i, level: hashes, title: title})
	}

	if len(headings) == 0 {
		return nil
	}

	sections := make([]MarkdownSection, 0, len(headings))
	parentStack := make([]struct {
		id    string
		level int
	}, 0)
	childCounters := map[string]int{} // parentID → count ("" for root)

	for idx, h := range headings {
		contentStart := h.lineIdx + 1
		// For setext headings, content starts after the underline.
		if contentStart < len(lines) {
			nextLine := strings.TrimSpace(lines[contentStart])
			if allSameChar(nextLine, '=') || allSameChar(nextLine, '-') {
				contentStart++
			}
		}
		contentEnd := len(lines)
		if idx+1 < len(headings) {
			contentEnd = headings[idx+1].lineIdx
		}
		if contentStart > contentEnd {
			contentStart = contentEnd
		}
		var content string
		if contentStart <= contentEnd && contentStart <= len(lines) {
			content = strings.TrimSpace(strings.Join(lines[contentStart:contentEnd], "\n"))
		}

		// Find parent by walking the stack.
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
			sectionID = parentID + "." + itoa(order)
		} else {
			sectionID = "s" + itoa(order)
		}

		sec := MarkdownSection{
			ID:       sectionID,
			Heading:  h.title,
			Level:    h.level,
			Content:  content,
			ParentID: parentID,
			Order:    order,
			Summary:  extractSummary(content),
		}
		sections = append(sections, sec)
		parentStack = append(parentStack, struct {
			id    string
			level int
		}{sectionID, h.level})

		// Update parent's children list.
		if parentID != "" {
			for i := range sections {
				if sections[i].ID == parentID {
					sections[i].Children = append(sections[i].Children, sectionID)
					break
				}
			}
		}
	}

	return sections
}

// cleanHeading strips trailing hashes, anchor tags {#id}, and extra whitespace.
func cleanHeading(s string) string {
	// Strip trailing hashes: "## Title ##" → "Title"
	s = strings.TrimRight(s, "# ")
	// Strip anchor tags: "Title {#my-id}" → "Title"
	if idx := strings.LastIndex(s, " {#"); idx >= 0 && strings.HasSuffix(s, "}") {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

// allSameChar returns true if the string has length ≥ 2 and every rune is ch.
func allSameChar(s string, ch rune) bool {
	if len(s) < 2 {
		return false
	}
	for _, r := range s {
		if r != ch {
			return false
		}
	}
	return true
}

// inferTitle picks the first H1 heading, or the first heading.
func inferTitle(sections []MarkdownSection) string {
	for _, s := range sections {
		if s.Level == 1 {
			return s.Heading
		}
	}
	if len(sections) > 0 {
		return sections[0].Heading
	}
	return "Untitled"
}

// extractSummary takes the first non-empty, non-heading, non-page-marker paragraph.
func extractSummary(text string) string {
	const maxChars = 200
	for _, para := range strings.Split(text, "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" || strings.HasPrefix(para, "#") {
			continue
		}
		if _, ok := parsePageMarkerLine(para); ok {
			continue
		}
		if len(para) > maxChars {
			cut := para[:maxChars]
			if idx := strings.LastIndex(cut, " "); idx > 0 {
				cut = cut[:idx]
			}
			return cut + "..."
		}
		return para
	}
	return ""
}

// itoa converts a small integer to string without importing strconv.
func itoa(n int) string {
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

// ── Table-Aware Chunker Helpers ──────────────────────────────────────────

type contentPiece struct {
	text      string
	isTable   bool
	tableMeta map[string]any
}

type tableBlock struct {
	header    string
	separator string
	rows      []string
}

func isTableSeparator(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.Contains(trimmed, "|") || !strings.Contains(trimmed, "-") {
		return false
	}
	hasDash := false
	for _, r := range trimmed {
		if r == '-' {
			hasDash = true
		} else if r != '|' && r != ':' && r != ' ' && r != '\t' {
			return false
		}
	}
	return hasDash
}

// chunkSectionContent splits section content while respecting markdown tables.
// Small tables are kept atomic (never cut in half).
// Large tables that exceed ChunkSize are split across row boundaries,
// with the header and separator rows repeated in every sub-chunk so column semantics are preserved.
func (mc *MarkdownChunker) chunkSectionContent(content string) []contentPiece {
	if strings.TrimSpace(content) == "" {
		return nil
	}

	lines := strings.Split(content, "\n")
	var pieces []contentPiece
	var textLines []string

	flushText := func() {
		if len(textLines) == 0 {
			return
		}
		txt := strings.TrimSpace(strings.Join(textLines, "\n"))
		textLines = nil
		if txt == "" {
			return
		}
		chunks := mc.splitter.Chunk(txt)
		for _, c := range chunks {
			pieces = append(pieces, contentPiece{
				text:    c,
				isTable: false,
			})
		}
	}

	inFence := false
	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// Pipe tables inside fenced code blocks are code, not tables: keep the
		// fence intact so it is not torn apart around a pseudo-table.
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			textLines = append(textLines, line)
			i++
			continue
		}
		if inFence {
			textLines = append(textLines, line)
			i++
			continue
		}

		// Check if line i is a table header and line i+1 is a separator
		if i+1 < len(lines) && strings.Contains(trimmed, "|") && isTableSeparator(lines[i+1]) {
			flushText()

			tbl := tableBlock{
				header:    line,
				separator: lines[i+1],
			}

			j := i + 2
			for j < len(lines) {
				rowTrimmed := strings.TrimSpace(lines[j])
				if rowTrimmed == "" || !strings.Contains(rowTrimmed, "|") {
					break
				}
				tbl.rows = append(tbl.rows, lines[j])
				j++
			}

			tableChunks := mc.chunkTable(tbl)
			pieces = append(pieces, tableChunks...)
			i = j
			continue
		}

		textLines = append(textLines, line)
		i++
	}

	flushText()
	return pieces
}

// splitWideRows cuts the rows that do not fit in one chunk with the table's
// header, so no part of a long cell lies beyond what the model reads.
func splitWideRows(tbl tableBlock, s *SentenceSplitter) tableBlock {
	room := max(s.MaxTokens-s.size(tbl.header)-s.size(tbl.separator), s.MaxTokens/4, 1)
	var rows []string
	for _, row := range tbl.rows {
		rows = append(rows, splitTokens(row, room)...)
	}
	tbl.rows = rows
	return tbl
}

func (mc *MarkdownChunker) chunkTable(tbl tableBlock) []contentPiece {
	fullTableLines := append([]string{tbl.header, tbl.separator}, tbl.rows...)
	fullTableText := strings.Join(fullTableLines, "\n")

	size, limit := countWords, mc.ChunkSize
	if mc.splitter.MaxTokens > 0 {
		size, limit = mc.splitter.size, mc.splitter.limit()
		if size(tbl.header)+size(tbl.separator) > limit*3/4 {
			// No room to repeat the header with every part.
			var pieces []contentPiece
			for _, part := range splitTokens(fullTableText, limit) {
				pieces = append(pieces, contentPiece{text: part, isTable: true, tableMeta: map[string]any{"table_subchunk": len(pieces)}})
			}
			return pieces
		}
		tbl = splitWideRows(tbl, mc.splitter)
	}

	// If table fits within the limit, keep it atomic (never split)
	if len(tbl.rows) == 0 || size(fullTableText) <= limit {
		return []contentPiece{
			{
				text:    fullTableText,
				isTable: true,
				tableMeta: map[string]any{
					"table_rows": len(tbl.rows),
				},
			},
		}
	}

	// Large table: split rows while repeating header and separator on each chunk
	headerSize := size(tbl.header) + size(tbl.separator)
	var subChunks []contentPiece
	var currentRows []string
	currentSize := headerSize

	for _, row := range tbl.rows {
		rowSize := size(row)
		if len(currentRows) > 0 && currentSize+rowSize > limit {
			subTableLines := append([]string{tbl.header, tbl.separator}, currentRows...)
			subChunks = append(subChunks, contentPiece{
				text:    strings.Join(subTableLines, "\n"),
				isTable: true,
				tableMeta: map[string]any{
					"table_rows":     len(currentRows),
					"table_subchunk": len(subChunks),
				},
			})
			currentRows = nil
			currentSize = headerSize
		}
		currentRows = append(currentRows, row)
		currentSize += rowSize
	}

	if len(currentRows) > 0 {
		subTableLines := append([]string{tbl.header, tbl.separator}, currentRows...)
		subChunks = append(subChunks, contentPiece{
			text:    strings.Join(subTableLines, "\n"),
			isTable: true,
			tableMeta: map[string]any{
				"table_rows":     len(currentRows),
				"table_subchunk": len(subChunks),
			},
		})
	}

	for idx := range subChunks {
		subChunks[idx].tableMeta["total_table_subchunks"] = len(subChunks)
	}

	return subChunks
}

// FileExt is the one definition of a passage's "ext": the extension of the
// base name as filepath.Ext reports it ("1.10" has ".10", "Makefile" has
// none), lower-cased. Indexing stores it and the metadata filter derives it
// the same way for passages that predate the stored key.
func FileExt(name string) string {
	ext := strings.ToLower(filepath.Ext(filepath.Base(name)))
	if ext == "." { // "" and ".." have a base of "." or ".."; a bare dot is no extension
		return ""
	}
	return ext
}
