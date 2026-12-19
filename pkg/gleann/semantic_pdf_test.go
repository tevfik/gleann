package gleann

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSemanticHeadingPromotionFromPageBasedPDF(t *testing.T) {
	pdfMarkdown := `# annual-10k.pdf

## Page 1

Table of Contents

Item 7. Management Discussion ........... 12
Note 16. Leases ........................ 48

## Page 2

PART II

Item 7. Management Discussion and Analysis

Consolidated revenue grew 15% year over year. For lease maturities, see Note 16.

## Page 3

Note 16. Leases

Operating lease liabilities totaled $42.5 million at year-end.

## Page 4

Appendix A. Glossary

EBITDA means earnings before interest, taxes, depreciation, and amortization.
`

	res := MarkdownToPluginResult(pdfMarkdown, "annual-10k.pdf")
	if res == nil {
		t.Fatal("MarkdownToPluginResult returned nil")
	}

	var headings []string
	var note16Node *PluginNode
	for i := range res.Nodes {
		n := &res.Nodes[i]
		if n.Type == "Section" {
			h, _ := n.Data["heading"].(string)
			headings = append(headings, h)
			if strings.HasPrefix(h, "Note 16") {
				note16Node = n
			}
		}
	}

	joined := strings.Join(headings, " | ")
	for _, want := range []string{"PART II", "Item 7. Management Discussion and Analysis", "Note 16. Leases", "Appendix A. Glossary"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected promoted heading %q in %q", want, joined)
		}
	}
	// TOC dot-leader lines must NOT be promoted as headings.
	if strings.Contains(joined, ".......") {
		t.Errorf("TOC dot-leader line was wrongly promoted as heading: %q", joined)
	}
	if note16Node == nil {
		t.Fatal("Note 16 section node not found")
	}
	// Note 16 must be level 3 (child of Item 7 level 2).
	if lvl, _ := note16Node.Data["level"].(int); lvl != 3 {
		t.Errorf("Note 16 level = %d, want 3", lvl)
	}

	// Verify ExtractMarkdownSection + CrossRef expansion now work on the page-based PDF!
	sec, err := ExtractMarkdownSection(pdfMarkdown, "Note 16")
	if err != nil {
		t.Fatalf("ExtractMarkdownSection(Note 16) failed: %v", err)
	}
	if !strings.Contains(sec.Text, "$42.5 million") {
		t.Errorf("Note 16 text missing expected content: %q", sec.Text)
	}

	// Verify ExpandDocumentSections follows "see Note 16" from Item 7 into Note 16!
	expanded := ExpandDocumentSections(context.Background(), []SearchResult{{
		Text:  "Consolidated revenue grew 15% year over year. For lease maturities, see Note 16.",
		Score: 0.9,
		Metadata: map[string]any{
			"source":        "annual-10k.pdf",
			"section_title": "Item 7. Management Discussion and Analysis",
		},
	}}, SectionExpandConfig{
		LoadDocument: func(_ context.Context, _ string) (string, bool) { return pdfMarkdown, true },
	})
	if len(expanded) < 2 {
		t.Fatalf("expected CrossRef expansion to attach Note 16, got %d results", len(expanded))
	}
	if !strings.Contains(expanded[1].Text, "$42.5 million") {
		t.Errorf("cross-referenced Note 16 content missing: %q", expanded[1].Text)
	}
}

func TestSemanticHeadingPromotionTurkishAndPreservesNormalMarkdown(t *testing.T) {
	// Turkish plain text without Markdown # headings.
	trText := `Bölüm 1. Giriş

Bu yönetmelik veri güvenliği esaslarını belirler.

Madde 14. Denetim

Yıllık denetim raporları yönetim kuruluna sunulur.
`
	secs := parseHeadings(trText)
	if len(secs) != 2 {
		t.Fatalf("expected 2 promoted Turkish sections, got %d (%+v)", len(secs), secs)
	}
	if secs[0].level != 2 || secs[1].level != 3 || secs[1].parentID != secs[0].id {
		t.Errorf("unexpected Turkish hierarchy: %+v", secs)
	}

	// Normal Markdown with real headings must NOT be altered.
	normalMD := "# Guide\n\n## Overview\n\nNote 16 is mentioned in prose.\n\n## Details\n\nMore text.\n"
	normSecs := parseHeadings(normalMD)
	if len(normSecs) != 3 {
		t.Fatalf("normal markdown should keep its 3 headings untouched, got %d", len(normSecs))
	}
}

func TestIsPDFTextQualityAcceptable(t *testing.T) {
	good := "# report.pdf\n\n## Page 1\n\nConsolidated statements of operations for the fiscal year ended December 31, 2025. Gelir artışı %18 olarak gerçekleşmiştir.\n"
	if ok, reason := isPDFTextQualityAcceptable(good); !ok {
		t.Errorf("expected clean PDF text to pass quality check, got reason=%q", reason)
	}

	empty := "# report.pdf\n\n## Page 1\n\n   \n"
	if ok, reason := isPDFTextQualityAcceptable(empty); ok || reason != "empty" {
		t.Errorf("empty PDF text: ok=%v reason=%q, want false/empty", ok, reason)
	}

	mojibake := "# report.pdf\n\n## Page 1\n\n\uFFFD\uFFFD\x01\x02\x03\uFFFD\uE001\uE002 some garbled text with broken CMap \uFFFD\uFFFD\x04\x05\n"
	if ok, reason := isPDFTextQualityAcceptable(mojibake); ok || reason != "high_control_or_replacement_ratio" {
		t.Errorf("mojibake PDF text: ok=%v reason=%q, want false/high_control_or_replacement_ratio", ok, reason)
	}

	symbolNoise := "# report.pdf\n\n## Page 1\n\n!@#$%^&*()_+-=[]{}|;':,./<>?!@#$%^&*()_+-=[]{}|;':,./<>?123\n"
	if ok, reason := isPDFTextQualityAcceptable(symbolNoise); ok || reason != "low_alphanumeric_ratio" {
		t.Errorf("symbol noise PDF text: ok=%v reason=%q, want false/low_alphanumeric_ratio", ok, reason)
	}
}

func TestExtractPDFWithPdftotextAbsentFromPATH(t *testing.T) {
	// Zero-dependency guarantee: when pdftotext is absent from PATH, fallback
	// returns a clean error without panicking so pure-Go behavior is preserved.
	t.Setenv("PATH", t.TempDir())
	if _, err := extractPDFWithPdftotext("nonexistent.pdf"); err == nil {
		t.Fatal("expected error when pdftotext is absent from PATH")
	}
}

func TestExtractPDFWithPdftotextFallbackMock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock requires /bin/sh")
	}
	// Mock pdftotext script on PATH: verify form-feed page splitting and clean markdown output.
	binDir := t.TempDir()
	script := filepath.Join(binDir, "pdftotext")
	body := "#!/bin/sh\nprintf 'Item 7. Management Discussion\\n\\nRevenue rose 18%% in 2025.\\fNote 16. Leases\\n\\nLease liabilities totaled 42M.\\n'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	// Pass an invalid/empty PDF file so pure-Go fails and NativeExtractor falls back to pdftotext.
	fakePDF := filepath.Join(t.TempDir(), "filing.pdf")
	if err := os.WriteFile(fakePDF, []byte("not-a-valid-pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	ext := NewNativeExtractor()
	got, err := ext.Extract(fakePDF)
	if err != nil {
		t.Fatalf("Extract with pdftotext fallback failed: %v", err)
	}
	if !strings.Contains(got, "## Page 1") || !strings.Contains(got, "## Page 2") || !strings.Contains(got, "Note 16. Leases") {
		t.Fatalf("unexpected pdftotext fallback markdown:\n%s", got)
	}
}

func TestPromoteSemanticHeadingsMarkdownIdempotentAndPreservesNormalMarkdown(t *testing.T) {
	pageMD := `# annual-10k.pdf

## Page 1

Table of Contents

Item 7. Management Discussion ........... 12

## Page 2

PART II

Item 7. Management Discussion and Analysis

Revenue grew 15% year over year.

## Page 3

Note 16. Leases

Operating lease liabilities totaled $42.5 million.
`

	promoted := PromoteSemanticHeadingsMarkdown(pageMD)
	for _, want := range []string{
		"--- Page 1 ---",
		"--- Page 2 ---",
		"--- Page 3 ---",
		"## PART II",
		"## Item 7. Management Discussion and Analysis",
		"### Note 16. Leases",
	} {
		if !strings.Contains(promoted, want) {
			t.Errorf("promoted markdown missing %q:\n%s", want, promoted)
		}
	}
	if strings.Contains(promoted, "## Page ") {
		t.Errorf("promoted markdown still contains raw page headings:\n%s", promoted)
	}
	if strings.Contains(promoted, "## Item 7. Management Discussion ...........") {
		t.Errorf("TOC dot-leader line wrongly promoted:\n%s", promoted)
	}

	// Repeated promotion must be strictly idempotent.
	if second := PromoteSemanticHeadingsMarkdown(promoted); second != promoted {
		t.Errorf("PromoteSemanticHeadingsMarkdown is not idempotent:\nfirst:\n%s\nsecond:\n%s", promoted, second)
	}

	// Normal Markdown with real headings must be returned byte-for-byte unchanged.
	normal := "# Guide\n\n## Overview\n\nNote 16 is discussed here.\n"
	if got := PromoteSemanticHeadingsMarkdown(normal); got != normal {
		t.Errorf("normal markdown was modified:\ngot:\n%s\nwant:\n%s", got, normal)
	}
}
