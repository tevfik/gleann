package gleann

import (
	"strings"
	"testing"
)

// --- MarkdownToPluginResult tests ---

func TestMarkdownToPluginResult_BasicHeadings(t *testing.T) {
	md := "# Title\n\nSome intro text.\n\n## Background\n\nBackground details.\n\n## Methods\n\nMethod details."
	result := MarkdownToPluginResult(md, "report.pdf")

	if result == nil {
		t.Fatal("expected non-nil result")
	}

	// 1 Document + 3 Sections = 4 nodes.
	if len(result.Nodes) != 4 {
		t.Fatalf("expected 4 nodes, got %d", len(result.Nodes))
	}

	// Document node.
	doc := result.Nodes[0]
	if doc.Type != "Document" {
		t.Errorf("expected Document type, got %s", doc.Type)
	}
	if doc.Data["title"] != "Title" {
		t.Errorf("expected title 'Title', got %v", doc.Data["title"])
	}
	if doc.Data["format"] != "pdf" {
		t.Errorf("expected format 'pdf', got %v", doc.Data["format"])
	}

	// Section nodes.
	sec1 := result.Nodes[1]
	if sec1.Type != "Section" {
		t.Errorf("expected Section type, got %s", sec1.Type)
	}
	if sec1.Data["heading"] != "Title" {
		t.Errorf("expected heading 'Title', got %v", sec1.Data["heading"])
	}
	if sec1.Data["level"] != 1 {
		t.Errorf("expected level 1, got %v", sec1.Data["level"])
	}

	sec2 := result.Nodes[2]
	if sec2.Data["heading"] != "Background" {
		t.Errorf("expected 'Background', got %v", sec2.Data["heading"])
	}
}

func TestMarkdownToPluginResult_Edges(t *testing.T) {
	md := "# Title\n\nText.\n\n## Sub\n\nSub text.\n\n### Sub-Sub\n\nDeep text."
	result := MarkdownToPluginResult(md, "doc.docx")

	// 3 sections → 3 edges.
	if len(result.Edges) != 3 {
		t.Fatalf("expected 3 edges, got %d", len(result.Edges))
	}

	// Title → HAS_SECTION from Document.
	if result.Edges[0].Type != "HAS_SECTION" {
		t.Errorf("expected HAS_SECTION, got %s", result.Edges[0].Type)
	}
	if result.Edges[0].From != "doc:doc.docx" {
		t.Errorf("expected doc:doc.docx, got %s", result.Edges[0].From)
	}

	// Sub → HAS_SUBSECTION from Title.
	if result.Edges[1].Type != "HAS_SUBSECTION" {
		t.Errorf("expected HAS_SUBSECTION, got %s", result.Edges[1].Type)
	}

	// Sub-Sub → HAS_SUBSECTION from Sub.
	if result.Edges[2].Type != "HAS_SUBSECTION" {
		t.Errorf("expected HAS_SUBSECTION, got %s", result.Edges[2].Type)
	}
}

func TestMarkdownToPluginResult_NoHeadings(t *testing.T) {
	md := "Just plain text without any headings."
	result := MarkdownToPluginResult(md, "plain.txt")

	// Only Document node, no sections.
	if len(result.Nodes) != 1 {
		t.Fatalf("expected 1 node (Document only), got %d", len(result.Nodes))
	}
	if len(result.Edges) != 0 {
		t.Errorf("expected 0 edges, got %d", len(result.Edges))
	}
}

func TestMarkdownToPluginResult_WordCount(t *testing.T) {
	md := "# Title\n\none two three four five"
	result := MarkdownToPluginResult(md, "test.md")

	wc := result.Nodes[0].Data["word_count"].(int)
	if wc != 7 { // "# Title one two three four five" = 7 tokens in Fields
		t.Errorf("expected word_count ~7, got %d", wc)
	}
}

func TestMarkdownToPluginResult_SectionIDs(t *testing.T) {
	md := "# A\n\nText.\n\n## B\n\nText.\n\n## C\n\nText.\n\n### D\n\nText."
	result := MarkdownToPluginResult(md, "test.pdf")

	// s0 = A, s0.0 = B, s0.1 = C, s0.1.0 = D
	expectedIDs := []string{"doc:test.pdf:s0", "doc:test.pdf:s0.0", "doc:test.pdf:s0.1", "doc:test.pdf:s0.1.0"}
	for i, expected := range expectedIDs {
		got, ok := result.Nodes[i+1].Data["id"].(string)
		if !ok {
			t.Errorf("node %d: id not string", i+1)
			continue
		}
		if got != expected {
			t.Errorf("node %d: expected id %s, got %s", i+1, expected, got)
		}
	}
}

func TestMarkdownToPluginResult_Summary(t *testing.T) {
	longPara := strings.Repeat("word ", 100) // 500 chars
	md := "# Title\n\n" + longPara
	result := MarkdownToPluginResult(md, "test.pdf")

	sec := result.Nodes[1]
	summary, ok := sec.Data["summary"].(string)
	if !ok {
		t.Fatal("expected summary to be string")
	}
	if len(summary) > 210 { // 200 + "..."
		t.Errorf("summary too long: %d chars", len(summary))
	}
	if !strings.HasSuffix(summary, "...") {
		t.Errorf("expected summary to end with '...', got: %s", summary[len(summary)-10:])
	}
}

func TestMarkdownToPluginResult_FormatInference(t *testing.T) {
	tests := []struct {
		path   string
		format string
	}{
		{"doc.pdf", "pdf"},
		{"sheet.xlsx", "xlsx"},
		{"slides.pptx", "pptx"},
		{"readme.md", "md"},
		{"noext", "md"}, // default
	}

	for _, tc := range tests {
		result := MarkdownToPluginResult("# Test\n\nContent.", tc.path)
		got := result.Nodes[0].Data["format"]
		if got != tc.format {
			t.Errorf("path=%s: expected format %s, got %v", tc.path, tc.format, got)
		}
	}
}

// --- parseHeadings tests ---

func TestParseHeadings_Hierarchy(t *testing.T) {
	md := "# H1\n\nText1.\n\n## H2\n\nText2.\n\n### H3\n\nText3."
	sections := parseHeadings(md)

	if len(sections) != 3 {
		t.Fatalf("expected 3 sections, got %d", len(sections))
	}

	// H1 is root.
	if sections[0].parentID != "" {
		t.Errorf("H1 should have no parent, got %s", sections[0].parentID)
	}

	// H2 parent is H1.
	if sections[1].parentID != sections[0].id {
		t.Errorf("H2 parent should be %s, got %s", sections[0].id, sections[1].parentID)
	}

	// H3 parent is H2.
	if sections[2].parentID != sections[1].id {
		t.Errorf("H3 parent should be %s, got %s", sections[1].id, sections[2].parentID)
	}
}

func TestParseHeadings_SiblingOrder(t *testing.T) {
	md := "# Root\n\n## First\n\nA.\n\n## Second\n\nB.\n\n## Third\n\nC."
	sections := parseHeadings(md)

	if len(sections) != 4 {
		t.Fatalf("expected 4 sections, got %d", len(sections))
	}

	// Siblings should have sequential order.
	if sections[1].order != 0 {
		t.Errorf("First should be order 0, got %d", sections[1].order)
	}
	if sections[2].order != 1 {
		t.Errorf("Second should be order 1, got %d", sections[2].order)
	}
	if sections[3].order != 2 {
		t.Errorf("Third should be order 2, got %d", sections[3].order)
	}
}

func TestParseHeadings_EmptyContent(t *testing.T) {
	md := "# Title\n\n## Empty\n\n## WithContent\n\nSome content here."
	sections := parseHeadings(md)

	if len(sections) != 3 {
		t.Fatalf("expected 3 sections, got %d", len(sections))
	}

	// "Empty" section should have empty content.
	if sections[1].content != "" {
		t.Errorf("expected empty content for 'Empty', got: %q", sections[1].content)
	}
	// "WithContent" should have content.
	if sections[2].content == "" {
		t.Error("expected non-empty content for 'WithContent'")
	}
}

// --- firstParagraph tests ---

func TestFirstParagraph_Short(t *testing.T) {
	text := "Short paragraph."
	got := firstParagraph(text, 200)
	if got != "Short paragraph." {
		t.Errorf("expected 'Short paragraph.', got %q", got)
	}
}

func TestFirstParagraph_Long(t *testing.T) {
	text := strings.Repeat("word ", 100)
	got := firstParagraph(text, 50)
	if len(got) > 55 { // 50 + some buffer for "..."
		t.Errorf("expected truncated text, got %d chars", len(got))
	}
	if !strings.HasSuffix(got, "...") {
		t.Error("expected '...' suffix")
	}
}

func TestFirstParagraph_SkipsHeadings(t *testing.T) {
	text := "## Heading\n\nActual content."
	got := firstParagraph(text, 200)
	if got != "Actual content." {
		t.Errorf("expected 'Actual content.', got %q", got)
	}
}

func TestFirstParagraph_Empty(t *testing.T) {
	got := firstParagraph("", 200)
	if got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

// --- MarkItDownExtractor tests ---

// --- DocExtractor tests ---

// --- Integration test (skipped if markitdown not available) ---

// ── DocExtractor.Extract — layer fallthrough tests ──────────────

// ── MarkdownToPluginResult — additional coverage ────────────────

func TestMarkdownToPluginResult_SubsectionEdges(t *testing.T) {
	md := "# Main\n\nContent\n\n## Sub1\n\nSub content\n\n### SubSub\n\nDeep content\n"
	result := MarkdownToPluginResult(md, "test.md")
	if result == nil {
		t.Fatal("nil result")
	}
	hasSubsection := false
	for _, e := range result.Edges {
		if e.Type == "HAS_SUBSECTION" {
			hasSubsection = true
			break
		}
	}
	if !hasSubsection {
		t.Error("expected HAS_SUBSECTION edge for nested headings")
	}
}

func TestMarkdownToPluginResult_NoExtension(t *testing.T) {
	result := MarkdownToPluginResult("hello", "README")
	if result == nil {
		t.Fatal("nil result")
	}
	if result.Nodes[0].Data["format"] != "md" {
		t.Errorf("expected default format 'md', got %v", result.Nodes[0].Data["format"])
	}
}

func TestMarkdownToPluginResult_DifferentFormat(t *testing.T) {
	result := MarkdownToPluginResult("hello", "test.docx")
	if result == nil {
		t.Fatal("nil result")
	}
	if result.Nodes[0].Data["format"] != "docx" {
		t.Errorf("expected format 'docx', got %v", result.Nodes[0].Data["format"])
	}
}

func TestMarkdownToPluginResult_HashAndSummary(t *testing.T) {
	md := "# Title\n\nFirst paragraph that serves as summary.\n\nMore content.\n"
	result := MarkdownToPluginResult(md, "test.md")
	if result.Nodes[0].Data["hash"] == "" {
		t.Error("expected non-empty hash")
	}
	if result.Nodes[0].Data["summary"] == "" {
		t.Error("expected non-empty summary")
	}
}

// ── parseHeadings — more edge cases ─────────────────────────────

func TestParseHeadings_MixedLevels(t *testing.T) {
	md := "# H1\n\n## H2\n\n#### H4 (skip H3)\n\n## Another H2\n"
	sections := parseHeadings(md)
	if len(sections) < 3 {
		t.Errorf("expected at least 3 sections, got %d", len(sections))
	}
}

func TestParseHeadings_ContentBetweenHeadings(t *testing.T) {
	md := "# First\n\nParagraph 1\n\nParagraph 2\n\n# Second\n\nMore text\n"
	sections := parseHeadings(md)
	if len(sections) < 2 {
		t.Errorf("expected at least 2 sections, got %d", len(sections))
	}
	// First section should have content
	found := false
	for _, s := range sections {
		if s.heading == "First" && len(s.content) > 0 {
			found = true
		}
	}
	if !found {
		t.Error("expected first section to have content")
	}
}

// ── firstParagraph — additional ─────────────────────────────────

func TestFirstParagraph_WithCode(t *testing.T) {
	md := "```go\nfunc main() {}\n```\n\nActual paragraph.\n"
	result := firstParagraph(md, 100)
	if result == "" {
		t.Error("expected non-empty result")
	}
}

func TestFirstParagraph_AllHeadings(t *testing.T) {
	md := "# H1\n\n## H2\n\n### H3\n"
	result := firstParagraph(md, 100)
	// Should return something even if all lines are headings
	_ = result // Just don't crash
}
