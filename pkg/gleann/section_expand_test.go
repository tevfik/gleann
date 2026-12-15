package gleann

import (
	"context"
	"strings"
	"testing"
)

func TestExtractCrossReferences(t *testing.T) {
	text := "For maturity terms, refer to Appendix B. For margin adjustments, see Note 14 and bkz. Ek 2. Also see Appendix B again."
	got := ExtractCrossReferences(text)
	want := []string{"Appendix B", "Note 14", "Ek 2"}
	if len(got) != len(want) {
		t.Fatalf("ExtractCrossReferences = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ref[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestExpandDocumentSections_MergeAndCrossRef(t *testing.T) {
	doc := strings.Join([]string{
		"# Annual Report",
		"",
		"## Executive Summary",
		"",
		"Revenue grew 14.2%. For exact bond covenants, refer to Appendix B.",
		"",
		"## Key Rotation",
		"",
		"Routine keys rotate every 24 hours.",
		"",
		"### Emergency Revocation",
		"",
		"Step 1: taint. Step 2: mint. Step 3: purge. Step 4: wait 180 seconds.",
		"",
		"## Appendix B: Debt Maturity Schedule",
		"",
		"Series 2028 notes: $420M at 4.75% with 3.25x leverage ceiling.",
	}, "\n")

	// Simulate 2 separate chunks hitting the same section + 1 chunk hitting Executive Summary.
	results := []SearchResult{
		{
			Text:     "Revenue grew 14.2%. For exact bond covenants, refer to Appendix B.",
			Score:    0.95,
			Metadata: map[string]any{"source": "report.md", "section_id": "s0.0"},
		},
		{
			Text:     "Routine keys rotate every 24 hours.",
			Score:    0.88,
			Metadata: map[string]any{"source": "report.md", "section_id": "s0.1"},
		},
		{
			Text:     "Step 1: taint.",
			Score:    0.85,
			Metadata: map[string]any{"source": "report.md", "section_id": "s0.1"},
		},
	}

	expanded := ExpandDocumentSections(context.Background(), results, SectionExpandConfig{
		LoadDocument: func(_ context.Context, src string) (string, bool) {
			if src == "report.md" {
				return doc, true
			}
			return "", false
		},
	})

	// Expect:
	// - [0] Executive Summary
	// - [1] Cross-referenced Appendix B inserted right after Executive Summary (0 LLM calls!)
	// - [2] Key Rotation merged & deduplicated (2 chunks -> 1 intact section including Emergency Revocation!)
	if len(expanded) != 3 {
		t.Fatalf("expected 3 expanded results (2 merged + 1 cross-ref), got %d: %+v", len(expanded), expanded)
	}
	if !strings.Contains(expanded[1].Text, "$420M at 4.75%") {
		t.Errorf("expected cross-referenced Appendix B right after Executive Summary, got:\n%s", expanded[1].Text)
	}
	if expanded[1].Metadata["cross_ref_from"] != "Appendix B" {
		t.Errorf("expected cross_ref_from=Appendix B, got %v", expanded[1].Metadata["cross_ref_from"])
	}
	if !strings.Contains(expanded[2].Text, "wait 180 seconds") {
		t.Errorf("expected merged parent section to include nested Emergency Revocation, got:\n%s", expanded[2].Text)
	}
}

func TestOllamaContextWindowForMessages_PreventsSilentTruncation(t *testing.T) {
	t.Setenv("GLEANN_OLLAMA_NUM_CTX", "")

	// Small prompt stays at 0 (model default, backwards compatible).
	small := []ChatMessage{{Role: "user", Content: "Hello"}}
	if got := ollamaContextWindowForMessages(2048, small); got != 0 {
		t.Errorf("small prompt got %d, want 0", got)
	}

	// Large RAG prompt (~12,000 chars = ~4,000 tok + 2048 maxTokens) widens num_ctx automatically.
	large := []ChatMessage{{Role: "user", Content: strings.Repeat("word ", 2400)}}
	got := ollamaContextWindowForMessages(2048, large)
	if got < 8192 || got > DefaultOllamaContextWindow {
		t.Errorf("large prompt got num_ctx=%d, want between 8192 and %d", got, DefaultOllamaContextWindow)
	}
}
