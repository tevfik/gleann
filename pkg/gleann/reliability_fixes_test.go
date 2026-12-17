package gleann

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFirstParagraphSkipsBoilerplate(t *testing.T) {
	md := "# Annual Report\n\nTable of Contents\n\nItem 1. Business .......... 4\n\n- 1 -\n\nRevenue increased by 18% year-over-year driven by enterprise subscriptions."
	got := firstParagraph(md, 200)
	if !strings.Contains(got, "Revenue increased by 18%") {
		t.Fatalf("firstParagraph selected boilerplate instead of prose: %q", got)
	}

	// Turkish boilerplate is skipped too.
	mdTR := "# Rapor\n\nİçindekiler\n\nBu belge sistem mimarisini özetlemektedir."
	gotTR := firstParagraph(mdTR, 200)
	if !strings.Contains(gotTR, "Bu belge sistem mimarisini") {
		t.Fatalf("firstParagraph(TR) = %q", gotTR)
	}

	// If only boilerplate exists, fallback keeps it rather than returning empty.
	onlyBoiler := "# Title\n\nTable of Contents"
	if got := firstParagraph(onlyBoiler, 200); got != "Table of Contents" {
		t.Fatalf("fallback = %q, want Table of Contents", got)
	}
}

func TestSectionExpandMultiSearcherPerIndexDir(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	srcB := t.TempDir()

	docPath := filepath.Join(srcB, "guide.md")
	fullDoc := "# Architecture\n\n## Note 16\n\nLease obligations total $42M across operating facilities.\n"
	if err := os.WriteFile(docPath, []byte(fullDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	// Write meta for index "beta" inside dirB/beta/beta.meta.json pointing to srcB.
	if err := os.MkdirAll(filepath.Join(dirB, "beta"), 0o755); err != nil {
		t.Fatal(err)
	}
	metaRaw, _ := json.Marshal(IndexMeta{Name: "beta", SourceDir: srcB})
	if err := os.WriteFile(filepath.Join(dirB, "beta", "beta.meta.json"), metaRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	ms := &MultiSearcher{
		searchers: map[string]*LeannSearcher{
			"alpha": {name: "alpha", config: Config{IndexDir: dirA}},
			"beta":  {name: "beta", config: Config{IndexDir: dirB}},
		},
	}

	idxDir, idxNames, idxDirs := searcherIndexScope(ms)
	if idxDir != dirA || len(idxNames) != 2 || idxNames[0] != "alpha" || idxNames[1] != "beta" {
		t.Fatalf("searcherIndexScope = (%q, %v, %v)", idxDir, idxNames, idxDirs)
	}
	if idxDirs["beta"] != dirB {
		t.Fatalf("idxDirs[beta] = %q, want %q", idxDirs["beta"], dirB)
	}

	// Expanding a chunk from "beta" must resolve via dirB even though idxDir is dirA.
	in := []SearchResult{{
		Text:  "partial snippet",
		Score: 0.9,
		Metadata: map[string]any{
			"source":        "guide.md",
			"section_title": "Note 16",
		},
	}}
	out := ExpandDocumentSections(context.Background(), in, SectionExpandConfig{
		IndexDir:   idxDir,
		IndexNames: idxNames,
		IndexDirs:  idxDirs,
	})
	if len(out) != 1 || !strings.Contains(out[0].Text, "$42M") {
		t.Fatalf("expected beta doc section to expand from dirB, got %+v", out)
	}
}

type staticResultSearcher struct {
	results []SearchResult
}

func (s *staticResultSearcher) Search(_ context.Context, _ string, _ ...SearchOption) ([]SearchResult, error) {
	return s.results, nil
}
func (s *staticResultSearcher) Load(_ context.Context, _ string) error { return nil }
func (s *staticResultSearcher) Close() error                           { return nil }

func TestTreeSearchRetrievalPathAndFallbackMetadata(t *testing.T) {
	// Case 1: LLM returns invalid JSON -> fallback_hybrid with reason=invalid_json.
	badLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": "not json at all"}}},
		})
	}))
	defer badLLM.Close()

	chatCfg := DefaultChatConfig()
	chatCfg.Provider = LLMOpenAI
	chatCfg.BaseURL = badLLM.URL + "/v1"
	chatCfg.Model = "test-llm"
	chat := NewChat(&staticResultSearcher{
		results: []SearchResult{{
			Text:     "fallback chunk",
			Score:    0.8,
			Metadata: map[string]any{"source": "report.md"},
		}},
	}, chatCfg)

	docText := "# Report\n\n## Section 1\n\nImportant revenue details here.\n"
	tsCfg := TreeSearchConfig{
		LoadDocument: func(_ context.Context, _ string) (string, bool) { return docText, true },
	}
	res, choices, err := chat.TreeSearchSelect(context.Background(), "what is revenue?", tsCfg)
	if err != nil {
		t.Fatalf("TreeSearchSelect error: %v", err)
	}
	if len(choices) != 0 {
		t.Fatalf("expected 0 choices on invalid JSON, got %+v", choices)
	}
	if len(res) != 1 || res[0].Metadata["retrieval_path"] != "fallback_hybrid" || res[0].Metadata["tree_fallback_reason"] != "invalid_json" {
		t.Fatalf("unexpected fallback metadata: %+v", res[0].Metadata)
	}

	// Case 2: Valid LLM JSON -> retrieval_path="tree".
	goodLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{
				"content": `{"sections":[{"path":"report.md","id":"s0.0","reason":"revenue section"}]}`,
			}}},
		})
	}))
	defer goodLLM.Close()
	chatCfg.BaseURL = goodLLM.URL + "/v1"
	chat2 := NewChat(&staticResultSearcher{
		results: []SearchResult{{
			Text:     "stage1 chunk",
			Score:    0.8,
			Metadata: map[string]any{"source": "report.md"},
		}},
	}, chatCfg)

	res2, choices2, err := chat2.TreeSearchSelect(context.Background(), "what is revenue?", tsCfg)
	if err != nil {
		t.Fatalf("TreeSearchSelect(valid) error: %v", err)
	}
	if len(choices2) != 1 || len(res2) != 1 || res2[0].Metadata["retrieval_path"] != "tree" {
		t.Fatalf("expected retrieval_path=tree, got choices=%+v meta=%+v", choices2, res2[0].Metadata)
	}
}
