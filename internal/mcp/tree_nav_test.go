package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestReadTool_SectionNavigationAndGain(t *testing.T) {
	srv, src := serverWithSource(t)

	// Build a multi-section Markdown document large enough to show clear token savings.
	var sb strings.Builder
	sb.WriteString("# Technical Specification\n\n")
	sb.WriteString("## Overview\n\n")
	for i := 0; i < 40; i++ {
		sb.WriteString("Background paragraph explaining historical context and general architecture overview.\n\n")
	}
	sb.WriteString("## Security Model\n\n")
	sb.WriteString("All tokens use Ed25519 signatures with 15-minute expiry.\n\n")
	sb.WriteString("### Key Rotation\n\n")
	sb.WriteString("Keys rotate every 24 hours with a 1-hour overlap window.\n\n")
	sb.WriteString("## Appendix\n\n")
	for i := 0; i < 40; i++ {
		sb.WriteString("Additional appendix reference table data and compliance checklist items.\n\n")
	}

	docPath := filepath.Join(src, "spec.md")
	if err := os.WriteFile(docPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Read Security Model by short section ID (s0.1).
	out, isErr := callRead(t, srv, map[string]any{
		"path":    docPath,
		"section": "s0.1",
	})
	if isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	if !strings.Contains(out, "Ed25519 signatures") || !strings.Contains(out, "Keys rotate every 24 hours") {
		t.Errorf("expected Security Model + nested Key Rotation, got:\n%s", out)
	}
	if strings.Contains(out, "compliance checklist") {
		t.Errorf("section read should not include unrelated Appendix content")
	}

	// 2. Read by case-insensitive title.
	out2, isErr2 := callRead(t, srv, map[string]any{
		"path":    docPath,
		"section": "key rotation",
	})
	if isErr2 {
		t.Fatalf("unexpected error reading by title: %s", out2)
	}
	if !strings.Contains(out2, "1-hour overlap window") {
		t.Errorf("expected Key Rotation body, got:\n%s", out2)
	}

	// 3. Unknown section returns tool error.
	errOut, isErr3 := callRead(t, srv, map[string]any{
		"path":    docPath,
		"section": "missing-section",
	})
	if !isErr3 || !strings.Contains(errOut, "missing-section") {
		t.Errorf("expected error for missing section, got isErr=%v out=%q", isErr3, errOut)
	}
}

func TestFormatHeadingsOutline_EnrichedWithIDTokensSummary(t *testing.T) {
	headings := []gleann.DocumentHeadingItem{
		{
			ID:      "doc:report.pdf:s0",
			Title:   "Executive Summary",
			Level:   1,
			Tokens:  120,
			Summary: "[p. 1] Key highlights for FY2026.",
			Children: []gleann.DocumentHeadingItem{
				{
					ID:      "doc:report.pdf:s0.0",
					Title:   "Debt Covenants",
					Level:   2,
					Tokens:  450,
					Summary: "[p. 14-15] 2027 senior notes details.",
				},
			},
		},
	}

	var sb strings.Builder
	formatHeadingsOutline(&sb, headings, 0)
	out := sb.String()
	for _, want := range []string{
		"- [H1] Executive Summary (`s0`, ~120 tok) — [p. 1] Key highlights for FY2026.",
		"  - [H2] Debt Covenants (`s0.0`, ~450 tok) — [p. 14-15] 2027 senior notes details.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("enriched outline missing %q:\n%s", want, out)
		}
	}
}
