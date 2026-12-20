package gleann

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSelectRerankerText_PrefixParityWhenDisabled(t *testing.T) {
	text := "# Header\n\n" + strings.Repeat("filler words here ", 300) + "needle answer 2023"
	got := selectRerankerText("needle answer 2023", text, 100, false)
	want := truncateRunes(text, 100)
	if got != want {
		t.Fatalf("disabled query-biased window changed truncation output")
	}
}

func TestSelectRerankerText_CentersOnDeepAnswerAndKeepsBreadcrumb(t *testing.T) {
	header := "# Acme 10-K > ## Item 7 > ### Liquidity"
	prefix := strings.Repeat("routine disclosure boilerplate paragraph text. ", 95) // ~4500 chars
	target := "In FY2023 free cash flow reached 418 million dollars after restructuring charges."
	suffix := strings.Repeat(" additional generic footnote disclaimer wording.", 30)
	full := header + "\n\n" + prefix + target + suffix

	got := selectRerankerText("Acme FY2023 free cash flow", full, 1000, true)
	if utf8.RuneCountInString(got) > 1000 {
		t.Fatalf("window length %d exceeds 1000 runes", utf8.RuneCountInString(got))
	}
	if !strings.HasPrefix(got, header+"\n\n") {
		t.Errorf("breadcrumb header was not preserved: %q", got[:min(len(got), 80)])
	}
	if !strings.Contains(got, "418 million dollars") {
		t.Errorf("deep answer missing from query-biased window: %q", got)
	}
}

func TestSelectRerankerText_NoMatchFallbackAndUnicodeSafety(t *testing.T) {
	turkish := "# Özet > ## Gelir\n\n" + strings.Repeat("işlem hacmi büyümesi sürüyor ", 80)
	got := selectRerankerText("completelyabsentterm", turkish, 120, true)
	if !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 produced")
	}
	if utf8.RuneCountInString(got) > 120 {
		t.Fatalf("unicode window length %d exceeds 120 runes", utf8.RuneCountInString(got))
	}
	if !strings.HasPrefix(got, "# Özet > ## Gelir\n\n") {
		t.Errorf("expected header + head fallback, got %q", got)
	}
}

func TestSelectRerankerText_PrefersMultiTermCluster(t *testing.T) {
	body := "debt covenant mentions once. " +
		strings.Repeat("neutral filler sentences without keywords. ", 50) +
		"The FY2024 EBITDA debt covenant ratio cap is 3.5x. " +
		strings.Repeat("more neutral trailing sentences. ", 30)
	got := selectRerankerText("FY2024 EBITDA debt covenant ratio", body, 400, true)
	if !strings.Contains(got, "3.5x") {
		t.Fatalf("expected multi-term cluster containing 3.5x, got %q", got)
	}
}

func TestSelectRerankerText_LatencyUnder1msFor20LongDocs(t *testing.T) {
	doc := "# Report > ## Financials\n\n" + strings.Repeat("filler accounting prose line ", 170) + "FY2023 operating income 925 million"
	docs := make([]string, 20)
	for i := range docs {
		docs[i] = doc
	}
	start := time.Now()
	for _, d := range docs {
		_ = selectRerankerText("FY2023 operating income", d, 1200, true)
	}
	elapsed := time.Since(start)
	if elapsed > 250*time.Millisecond {
		t.Fatalf("windowing 20x5000-char docs took %v (expected < 1ms locally, < 250ms CI under -race)", elapsed)
	}
	t.Logf("windowing 20x5000-char docs elapsed: %v", elapsed)
}

func TestCrossEncoderReranker_QueryBiasedWindowPreservesResultText(t *testing.T) {
	var sentDocs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req jinaRerankRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		sentDocs = req.Documents
		_ = json.NewEncoder(w).Encode(jinaRerankResponse{
			Results: []jinaResult{{Index: 0, RelevanceScore: 0.9}},
		})
	}))
	defer srv.Close()

	fullText := "# Filing\n\n" + strings.Repeat("filler words ", 300) + "FY2023 capital expenditure 77 million"
	rr := NewReranker(RerankerConfig{
		Provider:          RerankerJina,
		Model:             "test",
		BaseURL:           srv.URL,
		APIKey:            "test-key",
		MaxDocChars:       500,
		QueryBiasedWindow: true,
	})
	in := []SearchResult{{ID: 1, Text: fullText}}
	out, err := rr.Rerank(context.Background(), "FY2023 capital expenditure", in, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(sentDocs) != 1 || !strings.Contains(sentDocs[0], "77 million") {
		t.Fatalf("mock reranker did not receive centered window: %q", sentDocs)
	}
	if utf8.RuneCountInString(sentDocs[0]) > 500 {
		t.Fatalf("sent doc exceeded 500 runes: %d", utf8.RuneCountInString(sentDocs[0]))
	}
	if out[0].Text != fullText {
		t.Fatalf("reranker mutated original SearchResult.Text")
	}
}
