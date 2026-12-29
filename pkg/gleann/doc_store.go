package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/internal/store"
)

// Documents: reading and describing what the index stored for a file that is
// not plain text (PDF, scan, office file, recording). The index keeps no
// separate full-text copy: the extracted text of a document is its passages in
// chunk order, and the manifest row of the file holds its size and index time.
// Everything here opens the index's SQLite store only (no vectors, no
// embedder), the way ListStoredPassages does.

// Document categories of DocumentCategory.
const (
	DocCategoryPDF    = "pdf"
	DocCategoryOffice = "office"
	DocCategoryAudio  = "audio"
	DocCategoryVideo  = "video"
	DocCategoryImage  = "image"
)

// docCategoryExts lists the file extensions (lower case, with the dot) of each
// category: the files gleann converts to text instead of reading as text.
var docCategoryExts = map[string][]string{
	DocCategoryPDF:    {".pdf"},
	DocCategoryOffice: {".docx", ".docm", ".dotx", ".dotm", ".doc", ".pptx", ".pptm", ".ppsx", ".ppsm", ".potx", ".potm", ".ppt", ".xlsx", ".xlsm", ".xltx", ".xltm", ".xls", ".odt", ".odp", ".ods", ".rtf", ".epub", ".eml", ".mht", ".mhtml", ".msg", ".udf", ".mbox", ".ics", ".vcf"},
	DocCategoryAudio:  {".mp3", ".wav", ".flac", ".m4a", ".ogg", ".opus", ".aac", ".wma"},
	DocCategoryVideo:  {".mp4", ".mkv", ".mov", ".avi", ".webm", ".m4v"},
	DocCategoryImage:  {".png", ".jpg", ".jpeg", ".gif", ".bmp", ".tif", ".tiff", ".webp"},
}

// docCategoryOrder fixes the order categories are listed in.
var docCategoryOrder = []string{DocCategoryPDF, DocCategoryOffice, DocCategoryAudio, DocCategoryVideo, DocCategoryImage}

// DocumentCategory returns the category of a file name ("pdf", "office",
// "audio", "video" or "image") or "" for any other file.
func DocumentCategory(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	for _, c := range docCategoryOrder {
		for _, e := range docCategoryExts[c] {
			if e == ext {
				return c
			}
		}
	}
	return ""
}

// IsConvertibleDocument reports whether the extension of name belongs to a
// file type gleann converts to text (see DocumentCategory).
func IsConvertibleDocument(name string) bool { return DocumentCategory(name) != "" }

// DocumentTypeExts resolves a listing type filter to file extensions. typ is
// "converted" or "" (every convertible type), a category, or one extension
// ("pdf" or ".pdf"). all is true for "all" (no extension filter).
func DocumentTypeExts(typ string) (exts []string, all bool, err error) {
	t := strings.ToLower(strings.TrimSpace(typ))
	switch t {
	case "all":
		return nil, true, nil
	case "", "converted":
		for _, c := range docCategoryOrder {
			exts = append(exts, docCategoryExts[c]...)
		}
		return exts, false, nil
	}
	if e, ok := docCategoryExts[t]; ok {
		return append([]string(nil), e...), false, nil
	}
	t = strings.TrimPrefix(t, ".")
	if t == "" || strings.ContainsAny(t, `/\ `) {
		return nil, false, fmt.Errorf("invalid document type %q", typ)
	}
	return []string{"." + t}, false, nil
}

// IsBinaryFile reports whether the file at path is binary: an extension of a
// converted type, or a NUL byte in its first 8 KiB (a UTF-16 byte order mark
// marks text). An unreadable file is
// reported as an error.
func IsBinaryFile(path string) (bool, error) {
	if IsConvertibleDocument(path) {
		return true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("opening %s: %w", path, err)
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false, fmt.Errorf("reading %s: %w", path, err)
	}
	head := buf[:n]
	// UTF-16 text (a byte order mark) has NUL bytes but is text.
	if bytes.HasPrefix(head, []byte{0xff, 0xfe}) || bytes.HasPrefix(head, []byte{0xfe, 0xff}) {
		return false, nil
	}
	// PDFs without a .pdf extension (or with ASCII-only headers in the first
	// 8 KiB) must still be treated as binary rather than returned as raw text.
	if bytes.HasPrefix(head, []byte("%PDF-")) {
		return true, nil
	}
	return bytes.IndexByte(head, 0) >= 0, nil
}

// DocumentInfo describes one indexed file. A field the index did not record
// (an index written before the field existed) is its zero value; Method then
// says "unknown" unless the file type implies it.
type DocumentInfo struct {
	Source   string `json:"source"`
	Type     string `json:"type"`               // extension without the dot
	Category string `json:"category,omitempty"` // pdf, office, audio, video, image
	// Indexed is true when the index has a manifest row or passages for it.
	Indexed bool `json:"indexed"`
	// HasText is true when at least one passage was stored.
	HasText  bool   `json:"has_text"`
	Passages int    `json:"passages"`
	Chars    int    `json:"text_bytes"`
	Method   string `json:"method"`
	// Extractor is the recorded extractor key (native, plugin, vision_rag,
	// multimodal); empty when not recorded.
	Extractor     string `json:"extractor,omitempty"`
	MediaType     string `json:"media_type,omitempty"`
	Format        string `json:"format,omitempty"`
	Title         string `json:"title,omitempty"`
	Plugin        string `json:"plugin,omitempty"`
	PluginVersion string `json:"plugin_version,omitempty"`
	Pages         int    `json:"pages,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	MtimeNS       int64  `json:"-"`
	IndexedAt     string `json:"indexed_at,omitempty"` // RFC 3339, empty when unknown
}

// DocumentMethod says in plain words how the stored text of a file was
// obtained, from the recorded metadata and the file type.
func DocumentMethod(extractor, mediaType, docFormat, source string) string {
	switch extractor {
	case "multimodal":
		switch mediaType {
		case "audio":
			return "speech-to-text"
		case "video":
			return "video transcript or description"
		default:
			return "image description or OCR (vision model)"
		}
	case "vision_rag":
		return "page images read by a vision model (OCR)"
	case "native":
		return "built-in text extraction"
	case "plugin":
		return "document plugin conversion (text layer or OCR; not distinguished)"
	}
	switch DocumentCategory(source) {
	case DocCategoryAudio:
		return "speech-to-text (inferred from the file type)"
	case DocCategoryImage:
		return "image description or OCR (inferred from the file type)"
	case DocCategoryVideo:
		return "video transcript or description (inferred from the file type)"
	case "":
		if docFormat == "" {
			return "plain text"
		}
		return "unknown"
	}
	if docFormat != "" {
		return "document conversion (extractor not recorded)"
	}
	return "unknown"
}

func documentInfoFrom(sum store.SourceSummary) DocumentInfo {
	info := DocumentInfo{
		Source:        sum.Source,
		Type:          strings.TrimPrefix(strings.ToLower(filepath.Ext(sum.Source)), "."),
		Category:      DocumentCategory(sum.Source),
		Indexed:       sum.HasFile || sum.Passages > 0,
		HasText:       sum.Passages > 0,
		Passages:      sum.Passages,
		Chars:         sum.Chars,
		Extractor:     sum.Extractor,
		MediaType:     sum.MediaType,
		Format:        sum.DocFormat,
		Title:         sum.DocTitle,
		Plugin:        sum.Plugin,
		PluginVersion: sum.PluginVersion,
		Pages:         sum.Pages,
		MtimeNS:       sum.MtimeNS,
	}
	if sum.HasFile {
		info.SizeBytes = sum.Size
	}
	if sum.IndexedAt > 0 {
		info.IndexedAt = time.Unix(0, sum.IndexedAt).UTC().Format(time.RFC3339)
	}
	info.Method = DocumentMethod(sum.Extractor, sum.MediaType, sum.DocFormat, sum.Source)
	if !info.HasText {
		info.Method = "none (no text stored)"
	}
	return info
}

// StoredDocumentInfo describes one source of the index. found is false when
// the index has neither a manifest row nor passages for it.
func StoredDocumentInfo(ctx context.Context, indexDir, name, source string) (info DocumentInfo, found bool, err error) {
	err = withDocStore(ctx, indexDir, name, "document", func(st *store.Store) error {
		sum, ok, e := st.SourceSummaryOf(ctx, source)
		if e != nil {
			return e
		}
		found = ok
		if ok {
			info = documentInfoFrom(sum)
		}
		return nil
	})
	return info, found, err
}

// StoredDocumentText returns the extracted text of one source, reassembled
// from its passages (see AssembleDocumentText), with its description. found is
// false (and text empty) when the index holds no passages for the source.
func StoredDocumentText(ctx context.Context, indexDir, name, source string) (text string, info DocumentInfo, found bool, err error) {
	err = withDocStore(ctx, indexDir, name, "document", func(st *store.Store) error {
		sum, ok, e := st.SourceSummaryOf(ctx, source)
		if e != nil {
			return e
		}
		if ok {
			info = documentInfoFrom(sum)
		}
		if !ok || sum.Passages == 0 {
			return nil
		}
		ps, e := st.SourcePassages(ctx, source)
		if e != nil {
			return e
		}
		text = AssembleDocumentText(ps)
		found = true
		return nil
	})
	return text, info, found, err
}

// DocumentFilter selects the documents of ListStoredDocuments.
type DocumentFilter struct {
	// Prefix keeps the sources below it (slash form, e.g. "reports/2024/").
	Prefix string
	// Type is "converted" (default), "all", a category or one extension; see
	// DocumentTypeExts.
	Type string
}

// ListStoredDocuments lists the files of the index in path order with their
// description, and the total number of files matching the filter. Page bounds
// are the store's (limit 0 = 50, at most 200).
func ListStoredDocuments(ctx context.Context, indexDir, name string, f DocumentFilter, limit, offset int) (docs []DocumentInfo, total int, err error) {
	exts, _, err := DocumentTypeExts(f.Type)
	if err != nil {
		return nil, 0, err
	}
	sf := store.SourceFilter{Prefix: filepath.ToSlash(f.Prefix), Exts: exts}
	err = withDocStore(ctx, indexDir, name, "documents", func(st *store.Store) error {
		sums, n, e := st.ListDocumentSources(ctx, sf, limit, offset)
		if e != nil {
			return e
		}
		total = n
		for _, s := range sums {
			docs = append(docs, documentInfoFrom(s))
		}
		return nil
	})
	return docs, total, err
}

// StoredDocumentCounts counts, per category, the converted files of the index
// that have stored text. It reads the files table and probes passages by
// source only, so it is cheap on a large code index.
func StoredDocumentCounts(ctx context.Context, indexDir, name string) (map[string]int, error) {
	counts := map[string]int{}
	err := withDocStore(ctx, indexDir, name, "document counts", func(st *store.Store) error {
		paths, e := st.FilesWithPassages(ctx, IsConvertibleDocument)
		if e != nil {
			return e
		}
		for _, p := range paths {
			if c := DocumentCategory(p); c != "" {
				counts[c]++
			}
		}
		return nil
	})
	return counts, err
}

// FormatDocumentCounts renders the counts of StoredDocumentCounts as
// "92 pdf, 14 audio", in a fixed category order; "" when there are none.
func FormatDocumentCounts(counts map[string]int) string {
	var parts []string
	for _, c := range docCategoryOrder {
		if n := counts[c]; n > 0 {
			parts = append(parts, strconv.Itoa(n)+" "+c)
		}
	}
	return strings.Join(parts, ", ")
}

// minOverlap is the shortest repeated text AssembleDocumentText treats as
// chunk overlap; maxOverlap bounds the search (the chunker's overlap is far
// below it).
const (
	minOverlap = 16
	maxOverlap = 2000
)

// headerMarker matches the "#" prefix of each heading of a stored breadcrumb.
var headerMarker = regexp.MustCompile(`(^|> )#{1,6} `)

// stripBreadcrumb removes the heading breadcrumb the chunker put in front of a
// passage ("# A > ## B", a blank line, the text). The first paragraph is the
// breadcrumb when, without its "#" markers, it equals the stored section path
// exactly (a heading may itself contain " > ").
func stripBreadcrumb(text, secPath string) (rest string, ok bool) {
	first, after, found := strings.Cut(text, "\n\n")
	if !found {
		first, after = text, ""
	}
	if headerMarker.ReplaceAllString(first, "$1") != secPath {
		return text, false
	}
	return after, true
}

// AssembleDocumentText rebuilds the text of a document from its passages in
// the order given (chunk order). The index stores each passage with its
// heading breadcrumb prepended and with the chunker's overlap, so the result
// is best effort: the breadcrumb is replaced by one heading line per section,
// the text repeated between consecutive chunks of one section (or of text
// without sections) is dropped, and a page marker "--- Page N ---" is added
// where the passage metadata carries a page number that changes (only
// vision-read PDFs store one). Continuity comes from the passages' chunk
// numbers and section IDs: chunk_index is not stored in the metadata.
func AssembleDocumentText(ps []store.Passage) string {
	var b strings.Builder
	var prevSection, prevText string
	prevPage, prevNo := 0, 0
	havePrev := false
	for _, p := range ps {
		var md map[string]any
		if p.Meta != "" && p.Meta != "{}" {
			_ = json.Unmarshal([]byte(p.Meta), &md)
		}
		text := p.Text
		section, _ := md["section_id"].(string)
		secPath, _ := md["section_path"].(string)
		page := 0
		if v, ok := md["page"].(float64); ok {
			page = int(v)
		}

		var heading string
		if secPath != "" {
			if rest, ok := stripBreadcrumb(text, secPath); ok {
				text = rest
				title, _ := md["section_title"].(string)
				level := 0
				if v, ok := md["heading_level"].(float64); ok {
					level = int(v)
				}
				if title == "" {
					parts := strings.Split(secPath, " > ")
					title, level = parts[len(parts)-1], len(parts)
				}
				heading = strings.Repeat("#", max(1, min(level, 6))) + " " + title
			}
		}

		stripped := text
		// Consecutive chunks of one section (or without sections) overlap by
		// the chunker's overlap.
		continues := havePrev && p.ChunkNo == prevNo+1 && section == prevSection
		trimmed := false
		if continues {
			var t string
			t, trimmed = trimOverlap(prevText, text)
			text = t
		}
		if havePrev {
			switch {
			case trimmed && !endsParagraph(prevText):
				b.WriteString(" ")
			case trimmed:
				b.WriteString("\n")
			default:
				b.WriteString("\n\n")
			}
		}
		if page > 0 && page != prevPage {
			if havePrev && trimmed {
				// the join above left a space or a newline; end the line
				// cleanly before the marker
				out := strings.TrimRight(b.String(), " \n")
				b.Reset()
				b.WriteString(out)
				b.WriteString("\n\n")
			}
			fmt.Fprintf(&b, "--- Page %d ---\n\n", page)
			prevPage = page
		}
		if heading != "" && !continues {
			b.WriteString(heading)
			b.WriteString("\n\n")
		}
		b.WriteString(text)
		// The next chunk's overlap comes from this chunk as the chunker
		// wrote it: header stripped, nothing trimmed.
		prevSection, prevText, prevNo, havePrev = section, stripped, p.ChunkNo, true
	}
	return strings.TrimSpace(b.String())
}

// endsParagraph reports whether s ends a sentence, where a new line reads
// naturally; otherwise a trimmed continuation is joined with a space.
func endsParagraph(s string) bool {
	s = strings.TrimRight(s, " \t\"')]}")
	return strings.HasSuffix(s, "\n") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "!") ||
		strings.HasSuffix(s, "?") || strings.HasSuffix(s, ":") || strings.HasSuffix(s, ";")
}

// trimOverlap drops from the start of next the longest prefix that is also a
// suffix of prev (at least minOverlap bytes, on a rune boundary). trimmed is
// false when no overlap was found and next is returned as it is.
func trimOverlap(prev, next string) (rest string, trimmed bool) {
	// Compare whitespace-normalised: the chunker joins pieces with varying
	// whitespace, so the overlap of the next chunk need not match the end of
	// the previous one byte for byte. noff maps a byte of the normalised next
	// text back to its offset in next.
	pn := normalizeSpace(strings.TrimRight(prev, " \t\r\n"))
	lead := len(next) - len(strings.TrimLeft(next, " \t\r\n"))
	var nb strings.Builder
	var noff []int
	space := false
	for i := lead; i < len(next); i++ {
		c := next[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if !space {
				nb.WriteByte(' ')
				noff = append(noff, i)
				space = true
			}
			continue
		}
		space = false
		nb.WriteByte(c)
		noff = append(noff, i)
	}
	nn := nb.String()
	noff = append(noff, len(next))
	max := min(len(pn), len(nn), maxOverlap)
	for k := max; k >= minOverlap; k-- {
		if k < len(nn) && !utf8.RuneStart(nn[k]) {
			continue
		}
		if strings.HasSuffix(pn, nn[:k]) {
			return strings.TrimLeft(next[noff[k]:], " \t\r\n"), true
		}
	}
	return next, false
}

// normalizeSpace collapses every run of whitespace to one space.
func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// DocumentOutline lists the heading lines and page markers of text with their
// 1-based line numbers: the "map" of an extracted document.
func DocumentOutline(text string) string {
	var b strings.Builder
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "#") || strings.HasPrefix(l, "--- Page ") {
			fmt.Fprintf(&b, "%d: %s\n", i+1, l)
		}
	}
	if b.Len() == 0 {
		return fmt.Sprintf("(no headings or page markers; %d lines)\n", len(lines))
	}
	fmt.Fprintf(&b, "(%d lines)\n", len(lines))
	return b.String()
}

// ReadDocumentText applies a read mode to the extracted text of a document and
// caps the result at budgetTokens (0 = no cap). Modes that need a source file
// (signatures, reference) give the outline, auto means full, and diff is an
// error. used is the mode that ran; note is a hint for the reader when the
// result was cut ("" otherwise): it says how to continue.
func ReadDocumentText(source, text string, mode ReadMode, lineRanges, query string, maxLines, budgetTokens int) (out string, used ReadMode, note string, err error) {
	switch mode {
	case ReadModeSignatures, ReadModeReference:
		mode = ReadModeMap
	case ReadModeAuto, "":
		mode = ReadModeFull
	}
	if mode == ReadModeMap {
		out = DocumentOutline(text)
		if lines := strings.Split(out, "\n"); maxLines > 0 && len(lines) > maxLines {
			out = strings.Join(lines[:maxLines], "\n") + fmt.Sprintf("\n  [...%d lines omitted...]", len(lines)-maxLines)
		}
	} else {
		out, err = ReadContentWithMode(source, text, ReadModeOptions{
			Mode: mode, LineRanges: lineRanges, TaskQuery: query, MaxLines: maxLines,
		})
		if err != nil {
			return "", mode, "", err
		}
	}
	if budgetTokens <= 0 {
		return out, mode, "", nil
	}
	capped, shown, total, truncated := capDocumentText(out, budgetTokens)
	if !truncated {
		return out, mode, "", nil
	}
	if mode == ReadModeFull && maxLines == 0 {
		note = fmt.Sprintf("[truncated: showing lines 1-%d of %d; continue with mode=lines lines='%d:%d', or use mode=map for the outline or mode=task with a query]",
			shown, total, shown+1, min(total, shown+shown))
	} else {
		note = fmt.Sprintf("[truncated at ~%d tokens: narrow it with mode=lines (line numbers count the extracted text) or a more specific query]", budgetTokens)
	}
	return capped, mode, note, nil
}

// capDocumentText keeps the leading lines of s that fit in budget tokens (at
// least one line). It returns the kept text, how many lines were kept, the
// total number of lines, and whether anything was cut.
func capDocumentText(s string, budget int) (kept string, shown, total int, truncated bool) {
	lines := strings.Split(s, "\n")
	total = len(lines)
	if EstimateTokens(s) <= budget {
		return s, total, total, false
	}
	used := 0
	for i, l := range lines {
		used += EstimateTokens(l) + 1
		if used > budget && i > 0 {
			return strings.Join(lines[:i], "\n"), i, total, true
		}
	}
	return s, total, total, false
}

// LocateDocument finds which index and source a user-supplied path belongs to
// (the CLI's counterpart of the MCP path lookup, without the MCP exposure
// rules). path may be absolute, relative to the working directory, or relative
// to an index's source directory; indexName limits the search to one index.
// The path is resolved (symlinks included) and must lie inside the index's
// source directory. A file below the working directory comes first, as a shell
// user expects; then the path is looked for in the index the working directory
// belongs to, then in the others. When several of those have a file of that
// path, the caller has to name the index.
func LocateDocument(indexDir, indexName, path string) (index, source string, err error) {
	if path == "" {
		return "", "", fmt.Errorf("missing document path")
	}
	var metas []IndexMeta
	if indexName != "" {
		m, e := GetIndexMeta(indexDir, indexName)
		if e != nil {
			return "", "", fmt.Errorf("index %q not found", indexName)
		}
		metas = []IndexMeta{*m}
	} else {
		all, e := ListIndexes(indexDir)
		if e != nil {
			return "", "", fmt.Errorf("listing indexes: %w", e)
		}
		metas = all
	}
	type match struct{ index, source, file string }
	// find looks for p in the given indexes: those that have stored data for
	// it, and those whose source directory merely contains it.
	find := func(p string, in []IndexMeta) (stored, inside []match) {
		for _, m := range in {
			if m.SourceDir == "" {
				continue
			}
			for _, src := range DocumentSourceNames(m.SourceDir, p) {
				hit := match{m.Name, src, filepath.Join(m.SourceDir, filepath.FromSlash(src))}
				inside = append(inside, hit)
				if _, ok, e := StoredDocumentInfo(context.Background(), indexDir, m.Name, src); e == nil && ok {
					stored = append(stored, hit)
					break
				}
			}
		}
		return stored, inside
	}
	abs, e := filepath.Abs(path)
	if e != nil {
		abs = path
	}
	stored, inside := find(abs, metas)
	if len(stored) > 0 {
		return stored[0].index, stored[0].source, nil
	}
	if len(inside) > 0 {
		if _, e := os.Stat(abs); e == nil {
			return inside[0].index, inside[0].source, nil
		}
	}
	if !filepath.IsAbs(path) {
		own, others := indexesAround(metas)
		for _, m := range own {
			hits, in := find(path, []IndexMeta{m})
			if len(hits) > 0 {
				return hits[0].index, hits[0].source, nil
			}
			for _, h := range in {
				if _, e := os.Stat(h.file); e == nil {
					return h.index, h.source, nil
				}
			}
			inside = append(inside, in...)
		}
		hits, in := find(path, others)
		inside = append(inside, in...)
		for _, h := range hits[min(1, len(hits)):] {
			if h.file != hits[0].file {
				names := make([]string, len(hits))
				for i, h := range hits {
					names[i] = h.index
				}
				return "", "", fmt.Errorf("several indexes have a file %s: %s; choose one with --index", path, strings.Join(names, ", "))
			}
		}
		if len(hits) > 0 {
			return hits[0].index, hits[0].source, nil
		}
	}
	if len(inside) == 0 {
		return "", "", fmt.Errorf("%s is not inside the source directory of any index", path)
	}
	return inside[0].index, inside[0].source, nil
}

// indexesAround splits metas into those whose source directory holds the
// working directory, the closest first, and the rest.
func indexesAround(metas []IndexMeta) (own, others []IndexMeta) {
	cwd, err := pathpolicy.Resolve(".")
	for _, m := range metas {
		if err == nil && m.SourceDir != "" {
			if root, e := pathpolicy.Resolve(m.SourceDir); e == nil && pathpolicy.Within(root, cwd) {
				own = append(own, m)
				continue
			}
		}
		others = append(others, m)
	}
	sort.SliceStable(own, func(i, j int) bool { return len(own[i].SourceDir) > len(own[j].SourceDir) })
	return own, others
}

// IsStoreBusy reports whether err says the index database was locked or the
// open ran out of time, which is no statement about what the index holds.
func IsStoreBusy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// Whole phrases: the message may name a file such as "busy-week.pdf".
	m := strings.ToLower(err.Error())
	return strings.Contains(m, " is locked") || strings.Contains(m, "sqlite_busy")
}

// docStoreBusy bounds how long a document read waits for a locked database.
const docStoreBusy = 2 * time.Second

// withDocStore is withListingStore for the document functions, but opens the
// record store read-only: reading a document or counting documents at server
// start-up must not migrate, create or lock anything, and in WAL mode a
// reader never waits for a writer.
func withDocStore(ctx context.Context, indexDir, name, what string, fn func(*store.Store) error) error {
	if err := checkPathName(name); err != nil {
		return err
	}
	base := filepath.Join(indexDir, name, name)
	switch DetectStoreFormat(base) {
	case StoreOld:
		return &OldFormatError{Name: name}
	case StoreV2:
	default:
		return fmt.Errorf("reading %s of index %q: %w", what, name, ErrIndexNotFound)
	}
	st, err := store.OpenReadOnlyContext(ctx, base+".db", docStoreBusy)
	if err != nil {
		return fmt.Errorf("reading %s of index %q: %w", what, name, err)
	}
	defer st.Close()
	if err := fn(st); err != nil {
		return fmt.Errorf("reading %s of index %q: %w", what, name, err)
	}
	return nil
}

// LimitTokens cuts s to its leading lines that fit in budget tokens (at least
// one line). note says how many lines were kept when it cut; "" otherwise.
func LimitTokens(s string, budget int) (out, note string) {
	if budget <= 0 {
		return s, ""
	}
	capped, shown, total, truncated := capDocumentText(s, budget)
	if !truncated {
		return s, ""
	}
	return capped, fmt.Sprintf("[truncated at ~%d tokens: showing %d of %d lines]", budget, shown, total)
}

// DocumentSourceNames returns the names an index may store for path, a file
// inside sourceDir: the name as written (a symlink inside the source directory
// keeps its own name) and, when it differs, the name of the resolved target.
// Both are slash-form and relative to the source directory. The resolved path
// must lie inside the resolved source directory, else nothing is returned.
func DocumentSourceNames(sourceDir, path string) []string {
	root, err := pathpolicy.Resolve(sourceDir)
	if err != nil {
		return nil
	}
	cand := path
	if !filepath.IsAbs(cand) {
		cand = filepath.Join(sourceDir, cand)
	}
	full, err := pathpolicy.Resolve(cand)
	if err != nil || !pathpolicy.Within(root, full) {
		return nil
	}
	var names []string
	add := func(base, p string) {
		if rel, err := filepath.Rel(base, p); err == nil && rel != "." && filepath.IsLocal(rel) {
			n := filepath.ToSlash(rel)
			for _, have := range names {
				if have == n {
					return
				}
			}
			names = append(names, n)
		}
	}
	if abs, err := filepath.Abs(cand); err == nil {
		if absRoot, err := filepath.Abs(sourceDir); err == nil {
			add(filepath.Clean(absRoot), filepath.Clean(abs))
		}
	}
	add(root, full)
	return names
}
