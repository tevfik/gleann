// The built-in document readers: pure Go, no programs, no network calls. A plugin
// that reads the format is asked first; these are the fallback. They read:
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

package gleann

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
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

// ── CSV ────────────────────────────────────────────────────────

func (n *NativeExtractor) extractCSV(filePath string) (string, error) {
	data, err := readTextFile(filePath)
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
	for _, row := range records {
		for i, cell := range row {
			row[i] = csvCell.Replace(cell)
		}
	}
	return fmt.Sprintf("# %s\n\n", filepath.Base(filePath)) + renderMarkdownTable(records), nil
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
// The first row is treated as the header. A row can have more cells than the
// header; none is dropped. Short rows are filled up to the width of the table,
// unless that is out of proportion.
func renderMarkdownTable(rows [][]string) string {
	width, cells := 0, 0
	for _, row := range rows {
		width = max(width, len(row))
		cells += len(row)
	}
	if width == 0 {
		return ""
	}
	fill := worthFilling(len(rows), width, cells)

	var b strings.Builder
	for i, row := range rows {
		b.WriteString("|")
		for _, cell := range row {
			b.WriteString(" " + cell + " |")
		}
		n := max(len(row), 1)
		if fill {
			n = width
		}
		b.WriteString(strings.Repeat("  |", n-len(row)) + "\n")
		if i == 0 {
			b.WriteString("|" + strings.Repeat(" --- |", n) + "\n")
		}
	}
	return b.String()
}

// worthFilling reports whether a table with that many cells gets the empty cells
// that make all its rows equally wide. One very wide row among many short ones, or
// cells far apart, would turn a file of a megabyte into gigabytes of empty cells.
func worthFilling(rows, width, cells int) bool {
	return rows*width-cells <= max(1_000_000, 10*cells)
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

		rows, err := f.Rows(sheet)
		if err != nil {
			continue
		}
		// Row by row: together, rows with a cell in a far column need the memory of
		// all the empty cells before it.
		var cells sheetCells
		for rows.Next() {
			row, err := rows.Columns()
			cells.add(row)
			if err != nil {
				break
			}
		}
		_ = rows.Close() // of a damaged sheet, the rows before the damage are kept
		if table := renderMarkdownTable(cells.table()); table != "" {
			b.WriteString(table + "\n")
		}
	}

	return b.String(), nil
}

// sheetCells collects the cells with text of a sheet, which can lie far apart. Rows
// and columns without any text are left out, or they would fill the index with
// empty tables.
type sheetCells struct {
	rows  [][]sheetCell
	used  []bool // the columns with text
	cells int
}

type sheetCell struct {
	column int
	text   string
}

func (s *sheetCells) add(row []string) {
	var cells []sheetCell
	for i, cell := range row {
		if strings.TrimSpace(cell) == "" {
			continue
		}
		for len(s.used) <= i {
			s.used = append(s.used, false)
		}
		s.used[i] = true
		cells = append(cells, sheetCell{i, csvCell.Replace(cell)})
	}
	if len(cells) > 0 {
		s.rows = append(s.rows, cells)
		s.cells += len(cells)
	}
}

// table returns the rows with each cell in its column. Where the cells are so far
// apart that this is out of proportion, a row has only its cells with text.
func (s *sheetCells) table() [][]string {
	columns, width := make([]int, len(s.used)), 0
	for i, used := range s.used {
		columns[i] = width
		if used {
			width++
		}
	}
	fill := worthFilling(len(s.rows), width, s.cells)
	out := make([][]string, len(s.rows))
	for r, cells := range s.rows {
		if fill {
			out[r] = make([]string, width)
		}
		for _, c := range cells {
			if fill {
				out[r][columns[c.column]] = c.text
			} else {
				out[r] = append(out[r], c.text)
			}
		}
	}
	return out
}

// ── PDF ────────────────────────────────────────────────────────
// Uses ledongthuc/pdf — pure Go, no CGo.

func (n *NativeExtractor) extractPDF(filePath string) (string, error) {
	release := acquireNativePDFSlot()
	defer release()

	// pdftotext reads more files (LZW, encryption without a password) and more
	// fonts than the Go library, so it goes first where it is installed.
	readable := func(text string) bool {
		ok, _ := isPDFTextQualityAcceptable(text)
		return ok
	}
	text, err := extractPDFWithPdftotext(filePath)
	if err == nil && readable(text) {
		return plainLetters(text), nil
	}
	pure, pureErr := extractPDFPureGo(filePath)
	if pureErr == nil && (err != nil || readable(pure)) {
		return plainLetters(pure), nil
	}
	if err == nil {
		return plainLetters(text), nil
	}
	return "", pureErr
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

	totalPages := r.NumPage()
	for i := 1; i <= totalPages; i++ {
		text := extractPDFPageSafe(r, i)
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

// extractPDFWithPdftotext reads the PDF with poppler's pdftotext, if it is on PATH.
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
	pages := strings.Split(strings.TrimSuffix(raw, "\f"), "\f")
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# %s\n\n", filepath.Base(filePath)))
	for i, p := range pages {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if len(pages) > 1 {
			b.WriteString(fmt.Sprintf("## Page %d\n\n", i+1))
		}
		b.WriteString(trimmed + "\n\n")
	}
	return b.String(), nil
}

// extractPDFPageSafe extracts plain text from a single PDF page while isolating
// per-page panics inside ledongthuc/pdf so the remaining pages still succeed.
func extractPDFPageSafe(r *gopdf.Reader, pageNum int) (text string) {
	defer func() {
		if recover() != nil {
			text = ""
		}
	}()
	page := r.Page(pageNum)
	if page.V.IsNull() {
		return ""
	}
	text, _ = pdfPageText(page)
	return strings.TrimSpace(text)
}

// ── Plain Text / Markdown ──────────────────────────────────────

func (n *NativeExtractor) extractText(filePath string) (string, error) {
	data, err := readTextFile(filePath)
	if err != nil {
		return "", err
	}
	return textenc.WithoutBase64(textenc.Decode(data)), nil
}

// notText are the first bytes of a PDF, of a ZIP file (.xlsx, .docx, .ods) and of an old
// Office file (.xls, .doc).
var notText = []string{"%PDF-", "PK\x03\x04", "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1"}

// readTextFile reads a file whose name says that it is text. An Excel file or a PDF
// that was only given such a name is an error: read as text it is a table of rubbish.
func readTextFile(filePath string) ([]byte, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	for _, begin := range notText {
		if bytes.HasPrefix(data, []byte(begin)) {
			return nil, errors.New("the file is a PDF or an Office file, not the text that its name says")
		}
	}
	return data, nil
}
