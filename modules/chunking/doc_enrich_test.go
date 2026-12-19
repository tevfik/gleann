package chunking

import (
	"strings"
	"testing"
)

func TestMarkdownChunker_EnrichDocContext_DisabledParity(t *testing.T) {
	md := "# Item 7\n\n## Results of Operations\n\nConsolidated Revenue\n(in millions)\n\n| Metric | 2023 |\n| --- | --- |\n| Sales | 100 |\n"
	mc := NewMarkdownChunker(500, 0)
	chunks := mc.ChunkMarkdown(md, "acme_2023_10k.pdf")
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	for _, ch := range chunks {
		if strings.Contains(ch.Text, "[Doc:") || strings.Contains(ch.Text, "[Table:") {
			t.Errorf("disabled EnrichDocContext must not inject prefixes: %q", ch.Text)
		}
	}
}

func TestMarkdownChunker_EnrichDocContext_DisambiguatesColliding10KHeadings(t *testing.T) {
	md := "# Item 7\n\n## Results of Operations\n\nOperating income increased 12% year over year.\n"
	mc := NewMarkdownChunker(500, 0)
	mc.EnrichDocContext = true

	acme := mc.ChunkMarkdown(md, "filings/acme_2023_10k.pdf")
	beta := mc.ChunkMarkdown(md, "filings/beta_2022_10k.pdf")
	if len(acme) == 0 || len(beta) == 0 {
		t.Fatalf("expected chunks for both filings")
	}
	if !strings.HasPrefix(acme[0].Text, "[Doc: acme 2023 10k]") {
		t.Errorf("acme chunk missing doc prefix: %q", acme[0].Text)
	}
	if !strings.HasPrefix(beta[0].Text, "[Doc: beta 2022 10k]") {
		t.Errorf("beta chunk missing doc prefix: %q", beta[0].Text)
	}
	if acme[0].Text == beta[0].Text {
		t.Errorf("colliding 10-K headings were not disambiguated")
	}
}

func TestMarkdownChunker_EnrichDocContext_RepeatsTableCaptionAndUnits(t *testing.T) {
	var rows strings.Builder
	for i := 0; i < 12; i++ {
		rows.WriteString("| Operating segment line item number | 123.4 | 456.7 |\n")
	}
	md := "# Results\n\nConsolidated Statements of Income\n(in millions, except per share data)\n\n| Line Item | 2023 | 2022 |\n| --- | --- | --- |\n" + rows.String()

	mc := NewMarkdownChunker(35, 0)
	mc.EnrichDocContext = true
	chunks := mc.ChunkMarkdown(md, "acme_2023_10k.pdf")

	tableChunks := 0
	for _, ch := range chunks {
		if isTbl, _ := ch.Metadata["is_table"].(bool); !isTbl {
			continue
		}
		tableChunks++
		if !strings.Contains(ch.Text, "[Table:") || !strings.Contains(ch.Text, "in millions") {
			t.Errorf("table sub-chunk %d missing [Table: ... | in millions]: %q", tableChunks, ch.Text)
		}
		if capStr, _ := ch.Metadata["table_caption"].(string); capStr == "" {
			t.Errorf("table sub-chunk %d missing table_caption metadata", tableChunks)
		}
		if unitStr, _ := ch.Metadata["table_units"].(string); !strings.Contains(strings.ToLower(unitStr), "in millions") {
			t.Errorf("table sub-chunk %d missing table_units metadata: %q", tableChunks, unitStr)
		}
	}
	if tableChunks < 2 {
		t.Fatalf("expected split table with >=2 sub-chunks, got %d", tableChunks)
	}
}

func TestMarkdownChunker_EnrichDocContext_NoDuplicateTitleWhenH1Matches(t *testing.T) {
	doc := &StructuredDocument{
		Document: DocumentMeta{Title: "Acme Annual Report", Format: "pdf"},
		Sections: []MarkdownSection{
			{ID: "s0", Heading: "Acme Annual Report", Level: 1, Content: "Executive summary text."},
		},
	}
	mc := NewMarkdownChunker(500, 0)
	mc.EnrichDocContext = true
	chunks := mc.ChunkDocument(doc)
	if len(chunks) != 1 {
		t.Fatalf("len = %d, want 1", len(chunks))
	}
	if strings.Contains(chunks[0].Text, "[Doc: Acme Annual Report]") {
		t.Errorf("should not duplicate title when H1 already equals doc title: %q", chunks[0].Text)
	}
}
