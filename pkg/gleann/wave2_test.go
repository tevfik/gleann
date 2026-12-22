package gleann

import (
	"context"
	"strings"
	"testing"
)

func TestExtractSignatureStopsOnSingleLineFunc(t *testing.T) {
	src := "package main\n\nfunc Add(a, b int) int { return a + b }\nfunc Next() int { return 0 }\n"
	sig, _ := ExtractSignature(src, 3)
	if strings.Contains(sig, "Next") {
		t.Fatalf("single-line signature leaked next declaration: %q", sig)
	}
	if sig != "func Add(a, b int) int { return a + b }" {
		t.Fatalf("sig = %q", sig)
	}
}

func TestExplainResultLexicalOnlyReturnsWithoutEmbedder(t *testing.T) {
	s := &LeannSearcher{
		meta: IndexMeta{LexicalOnly: true},
	}
	exp, err := s.ExplainResult(context.Background(), "alpha", SearchResult{ID: 1, Text: "alpha beta"}, ExplainOptions{})
	if err != nil {
		t.Fatalf("lexical-only ExplainResult returned error: %v", err)
	}
	if exp == nil || exp.ResultID != 1 {
		t.Fatalf("unexpected explanation: %+v", exp)
	}
}
