// Package multimodal provides model-native multimodal processing for gleann.
package multimodal

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// PDFVisionConfig controls the PDF vision pipeline.
type PDFVisionConfig struct {
	DPI        int  // Render DPI for PDF pages (default: 150).
	MaxPages   int  // Max pages to process (0 = all).
	UseMarker  bool // Try gleann-plugin-marker first, VLM fallback for tables/charts.
	MarkerOnly bool // Bug #6: when marker returns text for a page, skip the VLM entirely.
	// Context, when set, is checked between pages: a cancelled analysis stops
	// before the next page and returns the context's error. A call already in
	// flight (one page's VLM request) is not interrupted.
	Context context.Context
}

// DefaultPDFConfig returns sensible defaults.
func DefaultPDFConfig() PDFVisionConfig {
	return PDFVisionConfig{
		DPI:        150,
		MaxPages:   0,
		UseMarker:  true,
		MarkerOnly: os.Getenv("GLEANN_PDF_MARKER_ONLY") == "1",
	}
}

// PDFPageResult holds the analysis of a single PDF page.
type PDFPageResult struct {
	PageNum     int                    // 1-based page number.
	ImagePath   string                 // Path to rendered page image.
	Description string                 // VLM-generated description.
	HasTable    bool                   // Whether a table was detected.
	HasChart    bool                   // Whether a chart/figure was detected.
	Tables      *TableExtractionResult // Extracted tables (nil if no tables detected).
	Charts      *ChartExtractionResult // Extracted charts (nil if no charts detected).
	MarkerText  string                 // Text from marker plugin (if available).
	Error       error
}

// PDFAnalysis holds the complete analysis of a PDF document.
type PDFAnalysis struct {
	SourcePath string
	Pages      []PDFPageResult
	TotalPages int
}

// AnalyzePDF processes a PDF using a hybrid pipeline:
// 1. If marker plugin is available and UseMarker is true, get text extraction first
// 2. Render pages to images using pdftoppm/mutool
// 3. Send page images to VLM for table/chart detection and description
func (p *Processor) AnalyzePDF(pdfPath string, cfg PDFVisionConfig) (*PDFAnalysis, error) {
	if p.Model == "" {
		return nil, fmt.Errorf("no multimodal model configured")
	}

	if cfg.DPI <= 0 {
		cfg.DPI = 150
	}

	// Check if PDF exists.
	if _, err := os.Stat(pdfPath); err != nil {
		return nil, fmt.Errorf("PDF file not found: %w", err)
	}

	// Try marker plugin first for text extraction.
	var markerPages map[int]string
	if cfg.UseMarker {
		markerPages = tryMarkerExtraction(pdfPath)
	}

	// Render PDF pages to images.
	pageImages, err := renderPDFPages(pdfPath, cfg.DPI, cfg.MaxPages)
	if err != nil {
		return nil, fmt.Errorf("render PDF pages: %w", err)
	}

	analysis := &PDFAnalysis{
		SourcePath: pdfPath,
		TotalPages: len(pageImages),
	}
	// Always clean up the temp directory, even if cancelled before page 1.
	defer func() {
		if len(pageImages) > 0 {
			_ = os.RemoveAll(filepath.Dir(pageImages[0]))
		}
		CleanupPDFPages(analysis.Pages)
	}()

	// Process each page with VLM.
	for i, imgPath := range pageImages {
		if cfg.Context != nil {
			if err := cfg.Context.Err(); err != nil {
				return nil, fmt.Errorf("analysing PDF: %w", err)
			}
		}
		pageNum := i + 1
		result := PDFPageResult{
			PageNum:   pageNum,
			ImagePath: imgPath,
		}

		// Include marker text if available.
		if text, ok := markerPages[pageNum]; ok {
			result.MarkerText = text
			// Bug #6: when marker covers the page, the VLM round-trip is
			// pure waste — the description fields are populated from the
			// marker text and we skip the Ollama call entirely.
			if cfg.MarkerOnly && strings.TrimSpace(text) != "" {
				result.Description = text
				analysis.Pages = append(analysis.Pages, result)
				continue
			}
		}

		// Send page image to VLM for analysis.
		data, err := os.ReadFile(imgPath)
		if err != nil {
			result.Error = fmt.Errorf("read page image: %w", err)
			analysis.Pages = append(analysis.Pages, result)
			continue
		}

		encoded := base64.StdEncoding.EncodeToString(data)
		prompt := pdfPagePrompt(pageNum, result.MarkerText)

		desc, err := p.queryOllama(prompt, encoded)
		if err != nil {
			result.Error = err
			analysis.Pages = append(analysis.Pages, result)
			continue
		}

		result.Description = desc
		result.HasTable = detectTableInDescription(desc)
		result.HasChart = detectChartInDescription(desc)

		// Extract structured tables/charts when detected.
		if result.HasTable {
			result.Tables, _ = p.ExtractTables(imgPath, pageNum)
		}
		if result.HasChart {
			result.Charts, _ = p.ExtractCharts(imgPath, pageNum)
		}
		analysis.Pages = append(analysis.Pages, result)
	}

	// If zero pages produced usable content and at least one page errored,
	// return an error so callers can trigger strict-mode reporting or native fallback.
	var usablePages int
	var pageErrs []error
	for _, pg := range analysis.Pages {
		if strings.TrimSpace(pg.Description) != "" || strings.TrimSpace(pg.MarkerText) != "" {
			usablePages++
		}
		if pg.Error != nil {
			pageErrs = append(pageErrs, fmt.Errorf("page %d: %w", pg.PageNum, pg.Error))
		}
	}
	if usablePages == 0 && len(pageErrs) > 0 {
		return nil, fmt.Errorf("all PDF vision pages failed: %w", errors.Join(pageErrs...))
	}

	return analysis, nil
}

// queryOllama sends a prompt with an image to the Ollama API.
func (p *Processor) queryOllama(prompt, base64Image string) (string, error) {
	reqBody := map[string]interface{}{
		"model":  p.Model,
		"stream": false,
		"messages": []map[string]interface{}{
			{
				"role":    "user",
				"content": prompt,
				"images":  []string{base64Image},
			},
		},
	}

	jsonBody, _ := json.Marshal(reqBody)
	client := &http.Client{Timeout: 120 * time.Second}

	resp, err := gleann.OllamaPost(client, p.OllamaHost+"/api/chat", "application/json",
		strings.NewReader(string(jsonBody)), p.APIKey)
	if err != nil {
		return "", fmt.Errorf("ollama request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama returned %d", resp.StatusCode)
	}

	var chatResp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	return chatResp.Message.Content, nil
}

// renderPDFPages converts PDF pages to images using pdftoppm or mutool.
func renderPDFPages(pdfPath string, dpi, maxPages int) ([]string, error) {
	outDir, err := os.MkdirTemp("", "gleann-pdf-*")
	if err != nil {
		return nil, err
	}

	// Try pdftoppm first (poppler-utils), then mutool (mupdf).
	var (
		pages []string
		rerr  error
	)
	if path, err := exec.LookPath("pdftoppm"); err == nil {
		pages, rerr = renderWithPdftoppm(path, pdfPath, outDir, dpi, maxPages)
	} else if path, err := exec.LookPath("mutool"); err == nil {
		pages, rerr = renderWithMutool(path, pdfPath, outDir, dpi, maxPages)
	} else {
		os.RemoveAll(outDir)
		return nil, fmt.Errorf("no PDF renderer found: install poppler-utils (pdftoppm) or mupdf-tools (mutool)")
	}
	if rerr != nil {
		os.RemoveAll(outDir)
		return nil, rerr
	}
	if len(pages) == 0 {
		os.RemoveAll(outDir)
	}
	return pages, nil
}

func safeArgPath(p string) string {
	if strings.HasPrefix(p, "-") {
		return "./" + p
	}
	return p
}

func renderWithPdftoppm(bin, pdfPath, outDir string, dpi, maxPages int) ([]string, error) {
	args := []string{
		"-jpeg", "-r", strconv.Itoa(dpi),
	}
	if maxPages > 0 {
		args = append(args, "-l", strconv.Itoa(maxPages))
	}
	args = append(args, "--", safeArgPath(pdfPath), filepath.Join(outDir, "page"))

	cmd := exec.Command(bin, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("pdftoppm: %w\n%s", err, string(out))
	}

	return collectPageImages(outDir)
}

func renderWithMutool(bin, pdfPath, outDir string, dpi, maxPages int) ([]string, error) {
	// mutool draw syntax: mutool draw [options] file [pages]
	args := []string{
		"draw", "-o", filepath.Join(outDir, "page-%06d.png"),
		"-r", strconv.Itoa(dpi),
		safeArgPath(pdfPath),
	}
	if maxPages > 0 {
		args = append(args, fmt.Sprintf("1-%d", maxPages))
	}

	cmd := exec.Command(bin, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("mutool: %w\n%s", err, string(out))
	}

	return collectPageImages(outDir)
}

func collectPageImages(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var paths []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".jpg" || ext == ".jpeg" || ext == ".png" {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	sort.Slice(paths, func(i, j int) bool {
		ni, oki := trailingPageNum(filepath.Base(paths[i]))
		nj, okj := trailingPageNum(filepath.Base(paths[j]))
		if oki && okj && ni != nj {
			return ni < nj
		}
		return paths[i] < paths[j]
	})
	return paths, nil
}

// trailingPageNum extracts the trailing integer before the file extension
// (e.g. "page-10.png" -> 10, true) so unpadded renders sort numerically.
func trailingPageNum(name string) (int, bool) {
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	end := len(stem)
	start := end
	for start > 0 && stem[start-1] >= '0' && stem[start-1] <= '9' {
		start--
	}
	if start == end {
		return 0, false
	}
	n, err := strconv.Atoi(stem[start:end])
	if err != nil {
		return 0, false
	}
	return n, true
}

// tryMarkerExtraction attempts to get text from the gleann-plugin-marker.
// Returns a map of page_number -> text. Non-blocking: returns nil on failure.
func tryMarkerExtraction(pdfPath string) map[int]string {
	// Bug #6: use the env-configured marker URL (default 8766 — matches the
	// real gleann-plugin-marker install) and actually upload the PDF via
	// the standard /convert multipart endpoint.
	url := os.Getenv("GLEANN_MARKER_PLUGIN_URL")
	if url == "" {
		url = "http://localhost:8766"
	}
	url = strings.TrimRight(url, "/")

	healthClient := &http.Client{Timeout: 1 * time.Second}
	resp, err := healthClient.Get(url + "/health")
	if err != nil {
		return nil
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}

	file, err := os.Open(pdfPath)
	if err != nil {
		return nil
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", filepath.Base(pdfPath))
	if err != nil {
		return nil
	}
	if _, err := io.Copy(part, file); err != nil {
		return nil
	}
	if err := writer.Close(); err != nil {
		return nil
	}

	req, err := http.NewRequest(http.MethodPost, url+"/convert", body)
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	client := &http.Client{Timeout: 5 * time.Minute}
	cResp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		return nil
	}
	respData, _ := io.ReadAll(cResp.Body)

	// Marker returns full-document markdown plus per-page metadata. We do
	// not currently get reliable per-page splits from the plugin, so we
	// publish the entire markdown under page 1 — callers can detect that
	// shape and use MarkerOnly mode to short-circuit the VLM pass.
	var parsed struct {
		Markdown string `json:"markdown"`
	}
	if err := json.Unmarshal(respData, &parsed); err != nil || parsed.Markdown == "" {
		return nil
	}
	return map[int]string{1: parsed.Markdown}
}

// pdfPagePrompt generates a prompt for analyzing a PDF page image.
func pdfPagePrompt(pageNum int, markerText string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Analyze this PDF page (page %d). ", pageNum)
	b.WriteString("Identify and describe:\n")
	b.WriteString("1. Any tables — extract the data in markdown table format\n")
	b.WriteString("2. Any charts or figures — describe the data they represent\n")
	b.WriteString("3. Key text content and headings\n")
	b.WriteString("4. Any diagrams or visual elements\n\n")
	b.WriteString("Format your response with clear sections for each element found.")

	if markerText != "" {
		fmt.Fprintf(&b, "\n\nText extraction from this page (may have formatting errors):\n%s", markerText)
	}

	return b.String()
}

// detectTableInDescription checks if the VLM description mentions tables.
func detectTableInDescription(desc string) bool {
	lower := strings.ToLower(desc)
	return strings.Contains(lower, "table") || strings.Contains(lower, "| ") ||
		strings.Contains(lower, "+---") || strings.Contains(lower, "column")
}

// detectChartInDescription checks if the VLM description mentions charts/figures.
func detectChartInDescription(desc string) bool {
	lower := strings.ToLower(desc)
	return strings.Contains(lower, "chart") || strings.Contains(lower, "graph") ||
		strings.Contains(lower, "figure") || strings.Contains(lower, "plot") ||
		strings.Contains(lower, "diagram") || strings.Contains(lower, "bar chart") ||
		strings.Contains(lower, "pie chart") || strings.Contains(lower, "line graph")
}

// CleanupPDFPages removes the temporary page image directory.
func CleanupPDFPages(pages []PDFPageResult) {
	if len(pages) == 0 {
		return
	}
	dir := filepath.Dir(pages[0].ImagePath)
	if strings.Contains(dir, "gleann-pdf-") {
		os.RemoveAll(dir)
	}
}

// ── 4.2 Table Extraction Enhancement ──────────────────────────

// TableExtractionResult holds structured table data extracted from a page image.
type TableExtractionResult struct {
	PageNum int     `json:"page_num"`
	Tables  []Table `json:"tables"`
	RawText string  `json:"raw_text"` // VLM's raw description
}

// Table represents a single extracted table.
type Table struct {
	Caption  string     `json:"caption,omitempty"`
	Headers  []string   `json:"headers"`
	Rows     [][]string `json:"rows"`
	Markdown string     `json:"markdown"` // markdown representation
}

// ExtractTables sends a page image to the VLM with a table-focused prompt
// and parses the response into structured table data.
func (p *Processor) ExtractTables(pageImagePath string, pageNum int) (*TableExtractionResult, error) {
	if p.Model == "" {
		return nil, fmt.Errorf("no multimodal model configured")
	}

	data, err := os.ReadFile(pageImagePath)
	if err != nil {
		return nil, fmt.Errorf("read image: %w", err)
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	prompt := tableExtractionPrompt(pageNum)

	desc, err := p.queryOllama(prompt, encoded)
	if err != nil {
		return nil, err
	}

	result := &TableExtractionResult{
		PageNum: pageNum,
		RawText: desc,
	}

	// Parse tables from the VLM response.
	result.Tables = parseTablesFromMarkdown(desc)
	return result, nil
}

// tableExtractionPrompt generates a focused prompt for table extraction.
func tableExtractionPrompt(pageNum int) string {
	return fmt.Sprintf("Analyze page %d of this document. "+
		"Focus ONLY on tables. For each table found:\n"+
		"1. Output the table caption if visible\n"+
		"2. Output the table in markdown format with | delimiters\n"+
		"3. Ensure all rows have the same number of columns\n"+
		"4. Use --- separator after the header row\n\n"+
		"If no tables are found, output: NO_TABLES_FOUND\n\n"+
		"Output ONLY the markdown tables, nothing else.", pageNum)
}

// parseTablesFromMarkdown extracts Table structs from markdown text.
func parseTablesFromMarkdown(text string) []Table {
	var tables []Table
	lines := strings.Split(text, "\n")

	var current *Table
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Detect table row: must have at least 2 pipe characters.
		if strings.Count(trimmed, "|") >= 2 && !isSeparatorRow(trimmed) {
			cells := splitTableRow(trimmed)
			if current == nil {
				current = &Table{}
				current.Headers = cells
			} else {
				current.Rows = append(current.Rows, cells)
			}
		} else if isSeparatorRow(trimmed) && current != nil {
			// Separator row — skip but keep current table.
			continue
		} else if current != nil && len(current.Headers) > 0 {
			// Non-table line ends the current table.
			current.Markdown = renderTableMarkdown(current)
			tables = append(tables, *current)
			current = nil
		}
	}

	// Close any open table.
	if current != nil && len(current.Headers) > 0 {
		current.Markdown = renderTableMarkdown(current)
		tables = append(tables, *current)
	}

	return tables
}

// isSeparatorRow checks if a line is a markdown table separator (|---|---|).
func isSeparatorRow(line string) bool {
	cleaned := strings.ReplaceAll(line, "|", "")
	cleaned = strings.ReplaceAll(cleaned, "-", "")
	cleaned = strings.ReplaceAll(cleaned, ":", "")
	cleaned = strings.TrimSpace(cleaned)
	return cleaned == "" && strings.Contains(line, "---")
}

// splitTableRow splits a markdown table row into cells.
func splitTableRow(line string) []string {
	// Remove leading/trailing pipes.
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	var cells []string
	for _, p := range parts {
		cells = append(cells, strings.TrimSpace(p))
	}
	return cells
}

// renderTableMarkdown renders a Table back to markdown format.
func renderTableMarkdown(t *Table) string {
	if len(t.Headers) == 0 {
		return ""
	}
	var sb strings.Builder
	// Header.
	sb.WriteString("| ")
	sb.WriteString(strings.Join(t.Headers, " | "))
	sb.WriteString(" |\n")
	// Separator.
	sb.WriteString("|")
	for range t.Headers {
		sb.WriteString(" --- |")
	}
	sb.WriteString("\n")
	// Rows.
	for _, row := range t.Rows {
		sb.WriteString("| ")
		sb.WriteString(strings.Join(row, " | "))
		sb.WriteString(" |\n")
	}
	return sb.String()
}

// ── 4.3 Chart Extraction ──────────────────────────────────────

// ChartExtractionResult holds structured data from a chart/figure.
type ChartExtractionResult struct {
	PageNum int     `json:"page_num"`
	Charts  []Chart `json:"charts"`
	RawText string  `json:"raw_text"`
}

// Chart represents a single extracted chart/figure.
type Chart struct {
	Type        string           `json:"type"`        // "bar", "line", "pie", "scatter", "diagram", "other"
	Title       string           `json:"title"`       // chart title
	Description string           `json:"description"` // detailed description
	DataPoints  []ChartDataPoint `json:"data_points"` // extracted data if possible
	Labels      []string         `json:"labels"`      // axis labels or legend items
}

// ChartDataPoint represents a single data point from a chart.
type ChartDataPoint struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

// ExtractCharts sends a page image to the VLM with a chart-focused prompt
// and parses the response into structured chart data.
func (p *Processor) ExtractCharts(pageImagePath string, pageNum int) (*ChartExtractionResult, error) {
	if p.Model == "" {
		return nil, fmt.Errorf("no multimodal model configured")
	}

	data, err := os.ReadFile(pageImagePath)
	if err != nil {
		return nil, fmt.Errorf("read image: %w", err)
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	prompt := chartExtractionPrompt(pageNum)

	desc, err := p.queryOllama(prompt, encoded)
	if err != nil {
		return nil, err
	}

	result := &ChartExtractionResult{
		PageNum: pageNum,
		RawText: desc,
	}

	result.Charts = parseChartsFromDescription(desc)
	return result, nil
}

// chartExtractionPrompt generates a focused prompt for chart/figure extraction.
func chartExtractionPrompt(pageNum int) string {
	return fmt.Sprintf("Analyze page %d of this document. "+
		"Focus ONLY on charts, graphs, figures, and diagrams.\n\n"+
		"For each chart/figure found, output:\n"+
		"CHART_TYPE: (bar|line|pie|scatter|diagram|other)\n"+
		"CHART_TITLE: <title if visible>\n"+
		"CHART_DESCRIPTION: <detailed description>\n"+
		"DATA_POINTS:\n"+
		"- <label>: <numeric value>\n"+
		"- <label>: <numeric value>\n"+
		"LABELS: <comma-separated axis labels or legend items>\n"+
		"---\n\n"+
		"If no charts/figures found, output: NO_CHARTS_FOUND", pageNum)
}

// parseChartsFromDescription extracts Chart structs from VLM description.
func parseChartsFromDescription(desc string) []Chart {
	if strings.Contains(desc, "NO_CHARTS_FOUND") {
		return nil
	}

	var charts []Chart
	sections := strings.Split(desc, "---")

	for _, section := range sections {
		section = strings.TrimSpace(section)
		if section == "" {
			continue
		}

		chart := Chart{Type: "other"}

		lines := strings.Split(section, "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)

			if strings.HasPrefix(line, "CHART_TYPE:") {
				chart.Type = strings.TrimSpace(strings.TrimPrefix(line, "CHART_TYPE:"))
			} else if strings.HasPrefix(line, "CHART_TITLE:") {
				chart.Title = strings.TrimSpace(strings.TrimPrefix(line, "CHART_TITLE:"))
			} else if strings.HasPrefix(line, "CHART_DESCRIPTION:") {
				chart.Description = strings.TrimSpace(strings.TrimPrefix(line, "CHART_DESCRIPTION:"))
			} else if strings.HasPrefix(line, "LABELS:") {
				labelsStr := strings.TrimSpace(strings.TrimPrefix(line, "LABELS:"))
				for _, l := range strings.Split(labelsStr, ",") {
					l = strings.TrimSpace(l)
					if l != "" {
						chart.Labels = append(chart.Labels, l)
					}
				}
			} else if strings.HasPrefix(line, "- ") && strings.Contains(line, ":") {
				// Data point: "- Revenue: 42.5"
				parts := strings.SplitN(strings.TrimPrefix(line, "- "), ":", 2)
				if len(parts) == 2 {
					val, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
					if err == nil {
						chart.DataPoints = append(chart.DataPoints, ChartDataPoint{
							Label: strings.TrimSpace(parts[0]),
							Value: val,
						})
					}
				}
			}
		}

		// Only add if we got meaningful content.
		if chart.Title != "" || chart.Description != "" || len(chart.DataPoints) > 0 {
			charts = append(charts, chart)
		}
	}

	return charts
}

// RenderPDFPageToBase64 renders a specific page of a PDF and returns it as a base64 string.
func RenderPDFPageToBase64(pdfPath string, pageNum int, dpi int) (string, error) {
	if dpi <= 0 {
		dpi = 150
	}
	outDir, err := os.MkdirTemp("", "gleann-pdf-render-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(outDir)

	var cmd *exec.Cmd
	if path, err := exec.LookPath("pdftoppm"); err == nil {
		cmd = exec.Command(path, "-jpeg", "-r", strconv.Itoa(dpi), "-f", strconv.Itoa(pageNum), "-l", strconv.Itoa(pageNum), "--", safeArgPath(pdfPath), filepath.Join(outDir, "page"))
	} else if path, err := exec.LookPath("mutool"); err == nil {
		cmd = exec.Command(path, "draw", "-o", filepath.Join(outDir, "page-%d.png"), "-r", strconv.Itoa(dpi), safeArgPath(pdfPath), fmt.Sprintf("%d", pageNum))
	} else {
		return "", fmt.Errorf("no PDF renderer found: install poppler-utils (pdftoppm) or mupdf-tools (mutool)")
	}

	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("pdf render failed: %w\n%s", err, string(out))
	}

	images, err := collectPageImages(outDir)
	if err != nil || len(images) == 0 {
		return "", fmt.Errorf("failed to collect rendered page image")
	}

	data, err := os.ReadFile(images[0])
	if err != nil {
		return "", err
	}

	return base64.StdEncoding.EncodeToString(data), nil
}
