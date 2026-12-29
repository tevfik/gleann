package gleann

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/tevfik/gleann/internal/testenv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stubTreeSearcher struct {
	results []SearchResult
}

func (s *stubTreeSearcher) Search(_ context.Context, _ string, _ ...SearchOption) ([]SearchResult, error) {
	return s.results, nil
}

func (s *stubTreeSearcher) Close() error { return nil }

func TestLargeSectionAutoSplit_WithPageMarkers(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# Annual Report\n\n")
	sb.WriteString("--- Page 1 ---\n")
	sb.WriteString("Overview paragraph for the executive summary.\n\n")
	sb.WriteString("## Detailed Operations\n\n")
	// Generate ~28,000 chars across Pages 2..6 so it exceeds LargeSectionThresholdChars (12,000).
	for p := 2; p <= 6; p++ {
		fmt.Fprintf(&sb, "--- Page %d ---\n\n", p)
		for k := 0; k < 20; k++ {
			fmt.Fprintf(&sb, "Page %d paragraph %d: operational metrics, regional throughput, and capital allocation notes repeated for size testing.\n\n", p, k)
		}
	}
	sb.WriteString("## Appendix\n\n--- Page 7 ---\nFinal appendix note.\n")

	doc := sb.String()
	res := MarkdownToPluginResult(doc, "reports/annual.pdf")
	if res == nil {
		t.Fatal("expected non-nil PluginResult")
	}

	var splitParts []PluginNode
	var opsNode *PluginNode
	for i := range res.Nodes {
		n := res.Nodes[i]
		if n.Type != "Section" {
			continue
		}
		id, _ := n.Data["id"].(string)
		if strings.Contains(id, ".p") {
			splitParts = append(splitParts, n)
		}
		if heading, _ := n.Data["heading"].(string); heading == "Detailed Operations" {
			opsNode = &res.Nodes[i]
		}
	}

	if opsNode == nil {
		t.Fatal("expected Detailed Operations section node")
	}
	if len(splitParts) < 2 {
		t.Fatalf("expected >= 2 auto-split child parts for oversized section, got %d", len(splitParts))
	}

	// Verify start_char/end_char and [p. N-M] page range summaries on split parts.
	for _, part := range splitParts {
		sc, _ := part.Data["start_char"].(int)
		ec, _ := part.Data["end_char"].(int)
		sum, _ := part.Data["summary"].(string)
		if ec <= sc {
			t.Errorf("part %v has invalid char range %d..%d", part.Data["id"], sc, ec)
		}
		if !strings.Contains(sum, "[p. ") {
			t.Errorf("expected page range tag in split part summary, got %q", sum)
		}
		if strings.Contains(sum, "--- Page") {
			t.Errorf("split part summary should skip raw page marker lines, got %q", sum)
		}
	}

	// Verify ExtractMarkdownSection can read an individual split part cleanly.
	partID := shortSectionID(splitParts[0].Data["id"].(string))
	sec, err := ExtractMarkdownSection(doc, partID)
	if err != nil {
		t.Fatalf("ExtractMarkdownSection(%q): %v", partID, err)
	}
	if sec.Tokens == 0 || !strings.Contains(sec.Text, "operational metrics") {
		t.Errorf("unexpected extracted split part: tokens=%d len=%d", sec.Tokens, len(sec.Text))
	}
}

func TestLargeUnheadedDocument_AutoSplit(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&sb, "Paragraph %d: unheaded legal clause covering compliance, settlement dates, and indemnification procedures.\n\n", i)
	}
	doc := sb.String()
	if len(doc) <= LargeSectionThresholdChars {
		t.Fatalf("test fixture too short: %d <= %d", len(doc), LargeSectionThresholdChars)
	}

	res := MarkdownToPluginResult(doc, "contracts/terms.txt")
	secCount := 0
	for _, n := range res.Nodes {
		if n.Type == "Section" {
			secCount++
		}
	}
	if secCount < 2 {
		t.Fatalf("expected large unheaded document to auto-split into >=2 sections, got %d", secCount)
	}
}

func TestExtractMarkdownSection_ResolutionAndNesting(t *testing.T) {
	md := strings.Join([]string{
		"# System Architecture",
		"",
		"High-level overview of the platform.",
		"",
		"## Storage Layer",
		"",
		"SQLite and HNSW storage details.",
		"",
		"### Write-Ahead Log",
		"",
		"WAL checkpointing runs every 1000 pages.",
		"",
		"## Query Engine",
		"",
		"Hybrid BM25 and vector RRF scoring.",
		"",
		"## Query Cache",
		"",
		"LRU cache for repeated queries.",
	}, "\n")

	// 1. Short ID on parent includes nested child (### Write-Ahead Log).
	sec, err := ExtractMarkdownSection(md, "s0.0")
	if err != nil {
		t.Fatalf("by short ID s0.0: %v", err)
	}
	if sec.Title != "Storage Layer" {
		t.Errorf("got title %q, want Storage Layer", sec.Title)
	}
	if !strings.Contains(sec.Text, "WAL checkpointing runs every 1000 pages.") {
		t.Errorf("expected parent section to include nested child content, got:\n%s", sec.Text)
	}
	if strings.Contains(sec.Text, "Hybrid BM25") {
		t.Errorf("parent section should not bleed into sibling section")
	}

	// 2. Full graph node ID format "doc:<path>:<id>".
	secFull, err := ExtractMarkdownSection(md, "doc:docs/arch.md:s0.0.0")
	if err != nil {
		t.Fatalf("by full graph ID: %v", err)
	}
	if secFull.Title != "Write-Ahead Log" {
		t.Errorf("got title %q, want Write-Ahead Log", secFull.Title)
	}

	// 3. Case-insensitive exact title match.
	secTitle, err := ExtractMarkdownSection(md, "query engine")
	if err != nil {
		t.Fatalf("by exact title: %v", err)
	}
	if !strings.Contains(secTitle.Text, "Hybrid BM25") {
		t.Errorf("unexpected text for Query Engine: %q", secTitle.Text)
	}

	// 4. Unambiguous substring match.
	secSub, err := ExtractMarkdownSection(md, "Write-Ahead")
	if err != nil {
		t.Fatalf("by unambiguous substring: %v", err)
	}
	if secSub.Title != "Write-Ahead Log" {
		t.Errorf("got title %q, want Write-Ahead Log", secSub.Title)
	}

	// 5. Ambiguous substring returns helpful error listing candidates.
	if _, err := ExtractMarkdownSection(md, "Query"); err == nil {
		t.Fatal("expected error for ambiguous substring 'Query'")
	} else if !strings.Contains(err.Error(), "Query Engine") || !strings.Contains(err.Error(), "Query Cache") {
		t.Errorf("expected error to list ambiguous candidates, got: %v", err)
	}
}

func TestParseTreeSelection_Robustness(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  int
	}{
		{
			name:  "fenced JSON object",
			input: "Sure, here are the sections:\n```json\n{\"sections\":[{\"path\":\"a.md\",\"id\":\"s0.1\",\"reason\":\"matches\"},{\"path\":\"a.md\",\"id\":\"s0.1\",\"reason\":\"dup\"}]}\n```",
			want:  1,
		},
		{
			name:  "bare JSON array capped by maxSections",
			input: `[{"path":"a.md","id":"s0"},{"path":"a.md","id":"s1"},{"path":"a.md","id":"s2"},{"path":"a.md","id":"s3"}]`,
			want:  2,
		},
		{
			name:  "malformed text",
			input: "I am not sure which section to pick.",
			want:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseTreeSelection(tc.input, 2)
			if len(got) != tc.want {
				t.Errorf("ParseTreeSelection() len = %d, want %d (got=%+v)", len(got), tc.want, got)
			}
		})
	}
}

func TestTreeSearch_EndToEndWithMockLLM(t *testing.T) {
	report := strings.Join([]string{
		"# FY2026 Financial Report",
		"",
		"## Executive Summary",
		"",
		"Revenue grew 18% YoY. For details on 2027 debt covenants, see Appendix B.",
		"",
		"## Operating Expenses",
		"",
		"R&D spending reached $110M in FY2026.",
		"",
		"## Appendix B: Debt Maturity Schedule",
		"",
		"The 2027 senior notes carry a principal of $420M at 4.75% fixed coupon with a 3.0x leverage covenant.",
	}, "\n")

	// Track OpenAI requests: call 1 = Stage 2 TOC selector, call 2 = Stage 3 synthesis.
	callCount := 0
	var stage2Prompt, stage3Prompt string
	srv := httptest.NewServer(testenv.NoPlans(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var req struct {
			Stream   bool          `json:"stream"`
			Messages []ChatMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastMsg := ""
		if len(req.Messages) > 0 {
			lastMsg = req.Messages[len(req.Messages)-1].Content
		}

		w.Header().Set("Content-Type", "application/json")
		if callCount == 1 {
			stage2Prompt = lastMsg
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role":    "assistant",
						"content": "```json\n{\"sections\":[{\"path\":\"fy2026_report.md\",\"id\":\"s0.2\",\"reason\":\"Appendix B holds 2027 debt covenants\"}]}\n```",
					},
				}},
			})
			return
		}
		stage3Prompt = lastMsg
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": "The 2027 senior notes are $420M at 4.75% with a 3.0x leverage covenant.",
				},
			}},
		})
	})))
	defer srv.Close()

	// Stage 1 hybrid search only returned the Executive Summary chunk (no $420M figure!).
	searcher := &stubTreeSearcher{
		results: []SearchResult{{
			Text:     "Revenue grew 18% YoY. For details on 2027 debt covenants, see Appendix B.",
			Score:    0.85,
			Metadata: map[string]any{"source": "fy2026_report.md"},
		}},
	}
	chat := NewChat(searcher, ChatConfig{
		Provider: LLMOpenAI,
		Model:    "test-model",
		BaseURL:  srv.URL,
		APIKey:   "test-key",
	})

	cfg := TreeSearchConfig{
		LoadDocument: func(_ context.Context, source string) (string, bool) {
			if source == "fy2026_report.md" {
				return report, true
			}
			return "", false
		},
	}

	answer, used, choices, err := chat.AskWithTreeSearch(context.Background(), "What are the 2027 debt covenants?", cfg)
	if err != nil {
		t.Fatalf("AskWithTreeSearch: %v", err)
	}
	if callCount != 2 {
		t.Fatalf("expected 2 LLM calls (Stage 2 selector + Stage 3 synthesis), got %d", callCount)
	}
	if !strings.Contains(stage2Prompt, "Appendix B: Debt Maturity Schedule") {
		t.Errorf("Stage 2 prompt missing TOC heading:\n%s", stage2Prompt)
	}
	if !strings.Contains(stage3Prompt, "$420M at 4.75%") {
		t.Errorf("Stage 3 prompt missing extracted Appendix B content:\n%s", stage3Prompt)
	}
	if len(choices) != 1 || choices[0].ID != "s0.2" {
		t.Errorf("unexpected choices: %+v", choices)
	}
	if len(used) != 1 || used[0].Metadata["section_id"] != "s0.2" {
		t.Errorf("unexpected grounded results: %+v", used)
	}
	if !strings.Contains(answer, "$420M") {
		t.Errorf("unexpected final answer: %q", answer)
	}
}

func TestTreeSearch_GracefulFallbackOnMalformedLLM(t *testing.T) {
	callCount := 0
	srv := httptest.NewServer(testenv.NoPlans(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Content-Type", "application/json")
		content := "not valid json at all"
		if callCount == 2 {
			content = "Fallback answer using Stage 1 hybrid context."
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": content},
			}},
		})
	})))
	defer srv.Close()

	searcher := &stubTreeSearcher{
		results: []SearchResult{{
			Text:     "Stage 1 hybrid snippet.",
			Score:    0.9,
			Metadata: map[string]any{"source": "doc.md"},
		}},
	}
	chat := NewChat(searcher, ChatConfig{
		Provider: LLMOpenAI,
		Model:    "test-model",
		BaseURL:  srv.URL,
		APIKey:   "test-key",
	})

	cfg := TreeSearchConfig{
		LoadDocument: func(_ context.Context, _ string) (string, bool) {
			return "# Title\n\n## Section A\n\nBody text.", true
		},
	}

	answer, used, choices, err := chat.AskWithTreeSearch(context.Background(), "anything?", cfg)
	if err != nil {
		t.Fatalf("expected graceful fallback without error, got: %v", err)
	}
	if choices != nil {
		t.Errorf("expected nil choices on fallback, got %+v", choices)
	}
	if len(used) != 1 || used[0].Text != "Stage 1 hybrid snippet." {
		t.Errorf("expected Stage 1 hybrid results on fallback, got %+v", used)
	}
	if !strings.Contains(answer, "Fallback answer") {
		t.Errorf("unexpected answer: %q", answer)
	}
}

func TestTreeSearch_Streaming(t *testing.T) {
	callCount := 0
	srv := httptest.NewServer(testenv.NoPlans(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		if callCount == 1 {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role":    "assistant",
						"content": `{"sections":[{"path":"guide.md","id":"s0.0","reason":"relevant"}]}`,
					},
				}},
			})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Streamed \"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer.\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	})))
	defer srv.Close()

	searcher := &stubTreeSearcher{
		results: []SearchResult{{
			Text:     "Intro snippet",
			Score:    0.8,
			Metadata: map[string]any{"source": "guide.md"},
		}},
	}
	chat := NewChat(searcher, ChatConfig{
		Provider: LLMOpenAI,
		Model:    "test-model",
		BaseURL:  srv.URL,
		APIKey:   "test-key",
	})
	cfg := TreeSearchConfig{
		LoadDocument: func(_ context.Context, _ string) (string, bool) {
			return "# Guide\n\n## Install\n\nRun `go install`.", true
		},
	}

	var streamed strings.Builder
	used, choices, err := chat.AskStreamWithTreeSearch(context.Background(), "How to install?", cfg, func(tok string) {
		streamed.WriteString(tok)
	})
	if err != nil {
		t.Fatalf("AskStreamWithTreeSearch: %v", err)
	}
	if streamed.String() != "Streamed answer." {
		t.Errorf("streamed = %q, want %q", streamed.String(), "Streamed answer.")
	}
	if len(choices) != 1 || choices[0].ID != "s0.0" {
		t.Errorf("unexpected choices: %+v", choices)
	}
	if len(used) != 1 || used[0].Metadata["section_title"] != "Install" {
		t.Errorf("unexpected used results: %+v", used)
	}
}

func TestTreeSearch_PreserveHybridAnchors(t *testing.T) {
	srv := httptest.NewServer(testenv.NoPlans(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": `{"sections":[{"path":"report.md","id":"s0.0","reason":"picked intro"}]}`,
				},
			}},
		})
	})))
	defer srv.Close()

	doc := "# Report\n\n## Intro\n\nExecutive overview text.\n\n## Appendix\n\nDebt covenant is $420M.\n"
	stage1 := []SearchResult{
		{Text: "Executive overview text.", Score: 0.95, Metadata: map[string]any{"source": "report.md", "section_id": "s0.0"}},
		{Text: "Debt covenant is $420M.", Score: 0.90, Metadata: map[string]any{"source": "report.md", "section_id": "s0.1"}},
		{Text: "Quarterly EBITDA was $90M.", Score: 0.85, Metadata: map[string]any{"source": "notes.md", "section_id": "s1.0"}},
	}
	chat := NewChat(&stubTreeSearcher{results: stage1}, ChatConfig{
		Provider: LLMOpenAI,
		Model:    "test-model",
		BaseURL:  srv.URL,
		APIKey:   "test-key",
	})
	baseCfg := TreeSearchConfig{
		MaxContextChars: 400,
		LoadDocument: func(_ context.Context, source string) (string, bool) {
			if source == "report.md" {
				return doc, true
			}
			return "", false
		},
	}

	// Zero keeps legacy pure-tree behavior.
	legacy, _, err := chat.TreeSearchSelect(context.Background(), "debt covenant?", baseCfg)
	if err != nil {
		t.Fatalf("legacy TreeSearchSelect: %v", err)
	}
	if len(legacy) != 1 || legacy[0].Metadata["retrieval_path"] != "tree" {
		t.Fatalf("expected legacy single tree result, got %+v", legacy)
	}

	// Positive PreserveHybridAnchors deduplicates s0.0 and preserves s0.1 & s1.0 as anchors.
	anchorCfg := baseCfg
	anchorCfg.PreserveHybridAnchors = 2
	anchored, _, err := chat.TreeSearchSelect(context.Background(), "debt covenant?", anchorCfg)
	if err != nil {
		t.Fatalf("anchored TreeSearchSelect: %v", err)
	}
	if len(anchored) != 3 {
		t.Fatalf("expected 1 tree + 2 hybrid anchors, got %d: %+v", len(anchored), anchored)
	}
	if anchored[0].Metadata["retrieval_path"] != "tree" {
		t.Fatalf("first result should be tree, got %+v", anchored[0].Metadata)
	}
	if anchored[1].Metadata["retrieval_path"] != "tree_hybrid_anchor" || !strings.Contains(anchored[1].Text, "$420M") {
		t.Fatalf("second result should be deduplicated anchor s0.1, got %+v", anchored[1])
	}
	if anchored[2].Metadata["retrieval_path"] != "tree_hybrid_anchor" || !strings.Contains(anchored[2].Text, "$90M") {
		t.Fatalf("third result should be anchor s1.0, got %+v", anchored[2])
	}
	// Stage 1 metadata must not be mutated.
	if _, exists := stage1[1].Metadata["retrieval_path"]; exists {
		t.Fatalf("stage1 metadata was mutated: %+v", stage1[1].Metadata)
	}
}
