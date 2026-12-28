// Package gleann provides doc_native.go — pure-Go document extraction.
//
// This is "Layer -1": fully Go-native extraction with ZERO external dependencies.
// No Python, no CLI tools, no network calls. Supports:
//
//   - CSV:  encoding/csv (stdlib)
//   - DOCX: archive/zip + encoding/xml (stdlib — OOXML is just zipped XML)
//   - XLSX: github.com/xuri/excelize (pure Go)
//   - PPTX: archive/zip + encoding/xml (stdlib — OOXML)
//   - PDF:  github.com/ledongthuc/pdf (pure Go)
//   - HTML: golang.org/x/net/html (doc_native_html.go)
//   - Jupyter notebooks: encoding/json (stdlib)
//   - ODT, ODS, ODP, EPUB: archive/zip (doc_native_opendoc.go)
//   - RTF: doc_native_rtf.go
//   - Saved e-mail: net/mail + mime (stdlib)
//   - Markdown: passthrough (already text)
//
// Fallback chain:
//
//	Layer -1 (Go-native) → Layer 0 (markitdown CLI) → Layer 1 (Python plugin)
package gleann

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	gopdf "github.com/ledongthuc/pdf"
	"github.com/xuri/excelize/v2"

	"github.com/tevfik/gleann/internal/textenc"
)

// maxNativePDFTextBytes caps the extracted plain text from a single PDF in the
// pure-Go fallback parser to guard against corrupt/runaway PDF content streams.
const maxNativePDFTextBytes = 32 << 20 // 32 MiB

var (
	nativePDFSemOnce sync.Once
	nativePDFSem     chan struct{}
)

func nativePDFConcurrency() int {
	if v := os.Getenv("GLEANN_NATIVE_PDF_WORKERS"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			if n > 8 {
				n = 8
			}
			return n
		}
	}
	n := runtime.GOMAXPROCS(0) / 2
	if n < 1 {
		n = 1
	}
	if n > 2 {
		n = 2
	}
	return n
}

func acquireNativePDFSlot() func() {
	nativePDFSemOnce.Do(func() {
		nativePDFSem = make(chan struct{}, nativePDFConcurrency())
	})
	nativePDFSem <- struct{}{}
	return func() { <-nativePDFSem }
}

// NativeExtractor provides pure-Go document extraction with zero external deps.
type NativeExtractor struct{}

// NewNativeExtractor returns a Go-native extractor (always available).
func NewNativeExtractor() *NativeExtractor {
	return &NativeExtractor{}
}

// nativeExts are file types that the Go-native extractor handles.
var nativeExts = map[string]bool{
	".csv":  true,
	".docx": true, ".docm": true, ".dotx": true, ".dotm": true,
	".xlsx": true, ".xlsm": true, ".xltx": true, ".xltm": true,
	".pptx": true, ".pptm": true, ".ppsx": true, ".ppsm": true, ".potx": true, ".potm": true,
	".pdf":  true,
	".md":   true,
	".txt":  true,
	".html": true, ".htm": true,
	".ipynb": true,
	".odt":   true, ".ods": true, ".odp": true,
	".epub": true,
	".rtf":  true,
	".eml":  true, ".mht": true, ".mhtml": true,
	".udf": true,
}

// CanHandle returns true if this extension can be extracted natively.
func (n *NativeExtractor) CanHandle(ext string) bool {
	return nativeExts[strings.ToLower(ext)]
}

// readByContent are file types that hold a document only sometimes: CanRead looks at
// the file.
var readByContent = map[string]bool{".msg": true, ".xml": true, ".ics": true, ".vcf": true, ".mbox": true}

// CanRead is CanHandle for a file on disk. It also knows formats that only their
// content tells from other files with the same extension: the mail of Outlook
// (.msg), electronic invoices (.xml), calendars, contacts and mailboxes.
func (n *NativeExtractor) CanRead(path string) bool {
	switch ext := strings.ToLower(filepath.Ext(path)); ext {
	case ".msg":
		return isCompoundFile(path)
	case ".xml":
		return isUBL(path)
	case ".ics":
		return fileStarts(path, "BEGIN:VCALENDAR")
	case ".vcf":
		return fileStarts(path, "BEGIN:VCARD")
	case ".mbox":
		first, _, _ := strings.Cut(fileHead(path), "\n")
		return mailStart.MatchString(first)
	default:
		return nativeExts[ext]
	}
}

// Extract converts a file to markdown using pure-Go parsers.
// Recovers from panics inside third-party pure-Go parsers so a single malformed
// document never crashes an indexing run.
func (n *NativeExtractor) Extract(filePath string) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text = ""
			err = fmt.Errorf("native extractor panicked on %s: %v", filepath.Base(filePath), r)
		}
	}()

	ext := strings.ToLower(filepath.Ext(filePath))

	switch ext {
	case ".csv":
		return n.extractCSV(filePath)
	case ".docx", ".docm", ".dotx", ".dotm":
		return n.extractDOCX(filePath)
	case ".xlsx", ".xlsm", ".xltx", ".xltm":
		return n.extractXLSX(filePath)
	case ".pptx", ".pptm", ".ppsx", ".ppsm", ".potx", ".potm":
		return n.extractPPTX(filePath)
	case ".pdf":
		return n.extractPDF(filePath)
	case ".md", ".txt":
		return n.extractText(filePath)
	case ".html", ".htm":
		return n.extractHTML(filePath)
	case ".ipynb":
		return n.extractNotebook(filePath)
	case ".odt", ".ods", ".odp":
		return n.extractOpenDocument(filePath)
	case ".epub":
		return n.extractEPUB(filePath)
	case ".rtf":
		return n.extractRTF(filePath)
	case ".eml", ".mht", ".mhtml":
		return n.extractMail(filePath)
	case ".mbox":
		return n.extractMailbox(filePath)
	case ".ics":
		return n.extractCalendar(filePath)
	case ".vcf":
		return n.extractContacts(filePath)
	case ".xml":
		return n.extractUBL(filePath)
	case ".udf":
		return n.extractUDF(filePath)
	case ".msg":
		return n.extractOutlook(filePath)
	default:
		return "", fmt.Errorf("unsupported extension: %s", ext)
	}
}

// SupportedExtensions returns the list of natively handled extensions.
func (n *NativeExtractor) SupportedExtensions() []string {
	exts := make([]string, 0, len(nativeExts))
	for ext := range nativeExts {
		exts = append(exts, ext)
	}
	return exts
}

// ── CSV ────────────────────────────────────────────────────────

func (n *NativeExtractor) extractCSV(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	text, comma := csvDelimiter(textenc.Decode(data))

	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = comma
	reader.LazyQuotes = true
	reader.FieldsPerRecord = -1 // variable columns

	records, err := reader.ReadAll()
	if err != nil {
		return "", fmt.Errorf("csv parse: %w", err)
	}

	if len(records) == 0 {
		return "", nil
	}
	// A row can have more cells than the header; none is dropped.
	width := 0
	for _, row := range records {
		width = max(width, len(row))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", filepath.Base(filePath))
	cells := make([]string, width)
	for r, row := range records {
		clear(cells)
		for i, cell := range row {
			cells[i] = csvCell.Replace(cell)
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		if r == 0 {
			b.WriteString("|" + strings.Repeat(" --- |", width) + "\n")
		}
	}

	return b.String(), nil
}

// csvCell keeps the text of a cell inside its table row.
var csvCell = strings.NewReplacer("\r\n", " ", "\n", " ", "|", "\\|")

// csvDelimiter finds the separator of a CSV text: the one Excel names in a
// leading "sep=" line, which is removed, or the most frequent of comma,
// semicolon (Excel where the comma is the decimal sign) and tab in the first
// line, quoted parts left out.
func csvDelimiter(text string) (string, rune) {
	first, rest, _ := strings.Cut(text, "\n")
	if sep, ok := strings.CutPrefix(strings.TrimRight(first, "\r"), "sep="); ok && len(sep) == 1 && strings.Contains(",;\t|", sep) {
		return rest, rune(sep[0])
	}
	counts, quoted := map[rune]int{}, false
	for _, r := range strings.TrimLeft(text, "\r\n") {
		if r == '"' {
			quoted = !quoted
		} else if !quoted {
			if r == '\n' {
				break
			}
			counts[r]++
		}
	}
	best := ','
	for _, r := range ";\t" {
		if counts[r] > counts[best] {
			best = r
		}
	}
	return text, best
}

// renderMarkdownTable converts a 2D string grid into a markdown table.
// The first row is treated as the header.
func renderMarkdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}

	// Find max column count.
	maxCols := 0
	for _, row := range rows {
		if len(row) > maxCols {
			maxCols = len(row)
		}
	}
	if maxCols == 0 {
		return ""
	}

	var b strings.Builder

	// Header row.
	header := padRow(rows[0], maxCols)
	b.WriteString("| " + strings.Join(header, " | ") + " |\n")
	b.WriteString("|" + strings.Repeat(" --- |", maxCols) + "\n")

	// Data rows.
	for _, row := range rows[1:] {
		cells := padRow(row, maxCols)
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}

	return b.String()
}

// ── XLSX ───────────────────────────────────────────────────────
// Uses excelize for reliable Excel parsing.

func (n *NativeExtractor) extractXLSX(filePath string) (string, error) {
	f, err := excelize.OpenFile(filePath, excelize.Options{UnzipSizeLimit: 4 * maxOfficeXML})
	if err != nil {
		return "", fmt.Errorf("open xlsx: %w", err)
	}
	defer f.Close()

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# %s\n\n", filepath.Base(filePath)))

	for _, sheet := range f.GetSheetList() {
		b.WriteString(fmt.Sprintf("## %s\n\n", sheet))

		rows, err := f.GetRows(sheet)
		if err != nil || len(rows) == 0 {
			continue
		}

		// A sheet can hold a few cells far apart: rows and columns without any
		// text are left out, or they would fill the index with empty tables.
		rows = compactRows(rows)
		if len(rows) == 0 {
			continue
		}
		for i, row := range rows {
			b.WriteString("| " + strings.Join(row, " | ") + " |\n")
			if i == 0 {
				b.WriteString("|" + strings.Repeat(" --- |", len(row)) + "\n")
			}
		}
		b.WriteString("\n")
	}

	return b.String(), nil
}

// compactRows drops the rows and columns without text, pads all rows to the same
// width and keeps the text of each cell inside its table cell.
func compactRows(rows [][]string) [][]string {
	var used []bool
	var kept [][]string
	for _, row := range rows {
		empty := true
		for i, cell := range row {
			if strings.TrimSpace(cell) == "" {
				continue
			}
			empty = false
			for len(used) <= i {
				used = append(used, false)
			}
			used[i] = true
		}
		if !empty {
			kept = append(kept, row)
		}
	}
	out := make([][]string, len(kept))
	for r, row := range kept {
		row = padRow(row, max(len(used), len(row)))
		for i, u := range used {
			if u {
				out[r] = append(out[r], csvCell.Replace(row[i]))
			}
		}
	}
	return out
}

// padRow pads a row to the given width with empty strings.
func padRow(row []string, width int) []string {
	cells := make([]string, width)
	for i := range cells {
		if i < len(row) {
			cells[i] = row[i]
		}
	}
	return cells
}

// ── PDF ────────────────────────────────────────────────────────
// Uses ledongthuc/pdf — pure Go, no CGo.

func (n *NativeExtractor) extractPDF(filePath string) (result string, err error) {
	release := acquireNativePDFSlot()
	defer release()

	pureText, pureErr := extractPDFPureGo(filePath)
	if pureErr == nil {
		if ok, _ := isPDFTextQualityAcceptable(pureText); ok {
			return pureText, nil
		}
	}

	// Pure-Go extraction either failed or produced garbled/mojibake output
	// (common with complex CMap/Type0 fonts in financial PDFs). Try pdftotext
	// automatically if installed on PATH.
	if fallbackText, fbErr := extractPDFWithPdftotext(filePath); fbErr == nil {
		if ok, _ := isPDFTextQualityAcceptable(fallbackText); ok || pureErr != nil {
			return fallbackText, nil
		}
	}

	if pureErr != nil {
		return "", pureErr
	}
	return pureText, nil
}

func extractPDFPureGo(filePath string) (result string, err error) {
	defer func() {
		if r := recover(); r != nil {
			result = ""
			err = fmt.Errorf("open pdf panicked: %v", r)
		}
	}()

	f, r, err := gopdf.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("open pdf: %w", err)
	}
	defer f.Close()

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# %s\n\n", filepath.Base(filePath)))

	// Share a single font cache across all pages so ledongthuc/pdf does not
	// re-parse and retain duplicate font/CMap tables on every page.
	fonts := make(map[string]*gopdf.Font)

	totalPages := r.NumPage()
	for i := 1; i <= totalPages; i++ {
		text := extractPDFPageSafe(r, i, fonts)
		if text != "" {
			if totalPages > 1 {
				b.WriteString(fmt.Sprintf("## Page %d\n\n", i))
			}
			b.WriteString(text + "\n\n")
			if b.Len() >= maxNativePDFTextBytes {
				break
			}
		}
	}

	return b.String(), nil
}

// isPDFTextQualityAcceptable checks extracted PDF markdown for common pure-Go
// CMap/font decoding failures (replacement characters, control characters,
// private-use-area glyphs, or near-empty output).
func isPDFTextQualityAcceptable(markdown string) (bool, string) {
	// Strip the synthetic "# filename.pdf" and "## Page N" headings we added.
	var bodyLines []string
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "## Page ") {
			continue
		}
		bodyLines = append(bodyLines, trimmed)
	}
	body := strings.Join(bodyLines, "\n")
	if len(body) == 0 {
		return false, "empty"
	}

	totalRunes := 0
	nonSpace := 0
	badRunes := 0
	alnumRunes := 0
	for _, r := range body {
		totalRunes++
		if unicode.IsSpace(r) {
			continue
		}
		nonSpace++
		if r == utf8.RuneError || (r < 0x20 && r != '\t' && r != '\n' && r != '\r' && r != '\f') || r == 0x7f || (r >= 0xE000 && r <= 0xF8FF) {
			badRunes++
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			alnumRunes++
		}
	}
	if nonSpace < 20 {
		return false, "too_short"
	}
	if float64(badRunes)/float64(nonSpace) > 0.02 {
		return false, "high_control_or_replacement_ratio"
	}
	if float64(alnumRunes)/float64(nonSpace) < 0.45 {
		return false, "low_alphanumeric_ratio"
	}
	return true, ""
}

// extractPDFWithPdftotext invokes poppler's pdftotext CLI when present on PATH
// as an automatic fallback for PDFs whose fonts pure-Go ledongthuc/pdf cannot decode.
func extractPDFWithPdftotext(filePath string) (string, error) {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, filePath, "-")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pdftotext: %w", err)
	}

	raw := stdout.String()
	if len(raw) > maxNativePDFTextBytes {
		raw = raw[:maxNativePDFTextBytes]
	}
	pages := strings.Split(raw, "\f")
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# %s\n\n", filepath.Base(filePath)))
	pageNum := 0
	for _, p := range pages {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		pageNum++
		if len(pages) > 1 {
			b.WriteString(fmt.Sprintf("## Page %d\n\n", pageNum))
		}
		b.WriteString(trimmed + "\n\n")
	}
	return b.String(), nil
}

// extractPDFPageSafe extracts plain text from a single PDF page while isolating
// per-page panics inside ledongthuc/pdf so the remaining pages still succeed.
func extractPDFPageSafe(r *gopdf.Reader, pageNum int, fonts map[string]*gopdf.Font) (text string) {
	defer func() {
		if recover() != nil {
			text = ""
		}
	}()
	page := r.Page(pageNum)
	if page.V.IsNull() {
		return ""
	}
	raw, err := page.GetPlainText(fonts)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(raw)
}

// ── Plain Text / Markdown ──────────────────────────────────────

func (n *NativeExtractor) extractText(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return textenc.WithoutBase64(textenc.Decode(data)), nil
}
