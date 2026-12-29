package gleann

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCitation_FormatReferences(t *testing.T) {
	// 1. Empty when nothing used
	emptyC := Citations{Used: nil}
	if res := FormatReferences(emptyC, nil); res != "" {
		t.Errorf("expected empty string when c.Used is empty, got %q", res)
	}

	// 2. Lists "[n] source" in ascending order using Metadata["source"],
	//    falling back to Metadata["file"], appends ":<line>" for start_line (int or float64),
	//    mentions ignored invalid citations, and skips numbers beyond len(results) without panicking.
	results := []SearchResult{
		{
			Metadata: map[string]any{
				"source":     "internal/auth/jwt.go",
				"start_line": 40, // int line number
			},
		},
		{
			Metadata: map[string]any{
				"file":       "pkg/api/handler.go", // fallback to "file"
				"start_line": float64(125),         // float64 line number
			},
		},
		{
			Metadata: map[string]any{
				"source": "docs/guide.md", // no start_line
			},
		},
	}

	citations := Citations{
		Used:    []int{1, 2, 3, 99}, // 99 is beyond len(results) -> should be skipped without panic
		Invalid: []int{0, 105},
	}

	formatted := FormatReferences(citations, results)

	expectedLines := []string{
		"References:",
		"  [1] internal/auth/jwt.go:40",
		"  [2] pkg/api/handler.go:125",
		"  [3] docs/guide.md",
		"  (ignored citations to missing passages: [0 105])",
	}
	expectedOutput := strings.Join(expectedLines, "\n") + "\n"

	if formatted != expectedOutput {
		t.Errorf("FormatReferences output mismatch.\nExpected:\n%s\nGot:\n%s", expectedOutput, formatted)
	}
}

func TestCitation_SplitSentences_Helper(t *testing.T) {
	// Direct unit tests for splitSentences helper
	text := "First sentence. Second sentence! Third sentence? Fourth sentence."
	sentences := splitSentences(text)
	expected := []string{
		"First sentence.",
		"Second sentence!",
		"Third sentence?",
		"Fourth sentence.",
	}
	if !reflect.DeepEqual(sentences, expected) {
		t.Errorf("splitSentences mismatch.\nExpected: %v\nGot:      %v", expected, sentences)
	}
}

// attributeTestEmbedder embeds text as counts of a few keywords.
type attributeTestEmbedder struct{ fail bool }

func (e attributeTestEmbedder) Compute(_ context.Context, texts []string) ([][]float32, error) {
	if e.fail {
		return nil, fmt.Errorf("boom")
	}
	vocab := []string{"webhook", "ratelimit", "token", "banana"}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, len(vocab))
		for j, w := range vocab {
			v[j] = float32(strings.Count(strings.ToLower(t), w))
		}
		out[i] = v
	}
	return out, nil
}
func (e attributeTestEmbedder) ComputeSingle(ctx context.Context, t string) ([]float32, error) {
	v, err := e.Compute(ctx, []string{t})
	if err != nil {
		return nil, err
	}
	return v[0], nil
}
func (attributeTestEmbedder) Dimensions() int   { return 4 }
func (attributeTestEmbedder) ModelName() string { return "test" }

func TestAttribute(t *testing.T) {
	results := []SearchResult{
		{Text: "webhook validation rejects private IPs", Metadata: map[string]any{"source": "webhook.go"}},
		{Text: "ratelimit token bucket per client", Metadata: map[string]any{"source": "ratelimit.go"}},
	}
	answer := "Webhook URLs are checked [9]. The ratelimit uses a token bucket. I like banana."
	c, err := AttributeWithPrefixes(context.Background(), attributeTestEmbedder{}, "", "", answer, results, 0.6)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Sentences) != 3 {
		t.Fatalf("sentences = %d, want 3", len(c.Sentences))
	}
	if !reflect.DeepEqual(c.Sentences[0].Refs, []int{1}) || !reflect.DeepEqual(c.Sentences[1].Refs, []int{2}) || len(c.Sentences[2].Refs) != 0 {
		t.Fatalf("refs = %v %v %v", c.Sentences[0].Refs, c.Sentences[1].Refs, c.Sentences[2].Refs)
	}
	if !reflect.DeepEqual(c.Used, []int{1, 2}) || len(c.Invalid) != 0 {
		t.Fatalf("used=%v invalid=%v (inline markers must be ignored)", c.Used, c.Invalid)
	}
	if c.Coverage < 0.66 || c.Coverage > 0.67 {
		t.Fatalf("coverage = %v", c.Coverage)
	}
	// An embedder error is returned.
	if _, err := AttributeWithPrefixes(context.Background(), attributeTestEmbedder{fail: true}, "", "", answer, results, 0); err == nil {
		t.Fatal("expected embedder error")
	}
	// No results or nil embedder: sentences are returned without refs.
	if c, err := AttributeWithPrefixes(context.Background(), nil, "", "", answer, results, 0); err != nil || len(c.Used) != 0 || len(c.Sentences) != 3 {
		t.Fatalf("nil embedder: %+v %v", c, err)
	}
}
