package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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
	DocCategoryOffice: {".docx", ".doc", ".pptx", ".ppt", ".xlsx", ".xls", ".odt", ".odp", ".ods", ".rtf", ".epub"},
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
// converted type, or a NUL byte in its first 8 KiB. An unreadable file is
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
	return bytes.IndexByte(buf[:n], 0) >= 0, nil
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
	err = withListingStore(indexDir, name, "document", func(st *store.Store) error {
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
	err = withListingStore(indexDir, name, "document", func(st *store.Store) error {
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
	err = withListingStore(indexDir, name, "documents", func(st *store.Store) error {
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
	exts, _, _ := DocumentTypeExts("converted")
	counts := map[string]int{}
	err := withListingStore(indexDir, name, "document counts", func(st *store.Store) error {
		paths, e := st.FilesWithPassages(ctx, store.SourceFilter{Exts: exts})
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

// AssembleDocumentText rebuilds the text of a document from its passages in
// the order given (chunk order). The index stores each passage with its
// heading breadcrumb prepended and with the chunker's overlap, so the result
// is best effort: the breadcrumb is replaced by one heading line per section,
// the text repeated between two chunks of one section is dropped, and a page
// marker "--- Page N ---" is added where the passage metadata carries a page
// number that changes.
func AssembleDocumentText(ps []store.Passage) string {
	var b strings.Builder
	var prevSection, prevText string
	prevPage := 0
	havePrev := false
	for _, p := range ps {
		var md map[string]any
		if p.Meta != "" && p.Meta != "{}" {
			_ = json.Unmarshal([]byte(p.Meta), &md)
		}
		text := p.Text
		section, _ := md["section_id"].(string)
		secPath, _ := md["section_path"].(string)
		chunkIdx := 0
		if v, ok := md["chunk_index"].(float64); ok {
			chunkIdx = int(v)
		}
		page := 0
		if v, ok := md["page"].(float64); ok {
			page = int(v)
		}

		var heading string
		if secPath != "" {
			parts := strings.Split(secPath, " > ")
			crumbs := make([]string, len(parts))
			for i, h := range parts {
				crumbs[i] = strings.Repeat("#", min(i+1, 6)) + " " + h
			}
			header := strings.Join(crumbs, " > ")
			if rest, ok := strings.CutPrefix(text, header); ok {
				text = strings.TrimLeft(rest, "\n")
				heading = crumbs[len(crumbs)-1]
			}
		}

		stripped := text
		sameSection := havePrev && section != "" && section == prevSection && chunkIdx > 0
		if sameSection {
			text = trimOverlap(prevText, text)
		}
		if havePrev {
			b.WriteString("\n\n")
		}
		if page > 0 && page != prevPage {
			fmt.Fprintf(&b, "--- Page %d ---\n\n", page)
			prevPage = page
		}
		if heading != "" && !sameSection {
			b.WriteString(heading)
			b.WriteString("\n\n")
		}
		b.WriteString(text)
		// The next chunk's overlap comes from this chunk as the chunker
		// wrote it: header stripped, nothing trimmed.
		prevSection, prevText, havePrev = section, stripped, true
	}
	return strings.TrimSpace(b.String())
}

// trimOverlap drops from the start of next the longest prefix that is also a
// suffix of prev (at least minOverlap bytes, on a rune boundary).
func trimOverlap(prev, next string) string {
	max := min(len(prev), len(next), maxOverlap)
	for k := max; k >= minOverlap; k-- {
		if k < len(next) && !utf8.RuneStart(next[k]) {
			continue
		}
		if strings.HasSuffix(prev, next[:k]) {
			return strings.TrimLeft(next[k:], " \n")
		}
	}
	return next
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
