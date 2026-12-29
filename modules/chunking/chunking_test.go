package chunking

import (
	"strings"
	"testing"
)

func TestSentenceSplitterSimple(t *testing.T) {
	s := NewSentenceSplitter(10, 2) // Small chunk for testing.
	text := "Hello world. This is a test. Another sentence here. Final one."

	chunks := s.Chunk(text)
	if len(chunks) == 0 {
		t.Fatal("expected at least 1 chunk")
	}

	// All text should be covered.
	combined := strings.Join(chunks, " ")
	if !strings.Contains(combined, "Hello") {
		t.Error("missing 'Hello'")
	}
	if !strings.Contains(combined, "Final") {
		t.Error("missing 'Final'")
	}
}

func TestSentenceSplitterParagraphs(t *testing.T) {
	s := NewSentenceSplitter(20, 5)
	text := "First paragraph with some content.\n\nSecond paragraph with different content.\n\nThird paragraph here."

	chunks := s.Chunk(text)
	if len(chunks) == 0 {
		t.Fatal("expected at least 1 chunk")
	}
}

func TestSentenceSplitterEmpty(t *testing.T) {
	s := NewSentenceSplitter(100, 10)
	chunks := s.Chunk("")
	if len(chunks) != 0 {
		t.Errorf("expected 0 chunks, got %d", len(chunks))
	}
}

func TestSentenceSplitterWithMetadata(t *testing.T) {
	s := NewSentenceSplitter(500, 50)
	meta := map[string]any{"source": "test.txt"}
	items := s.ChunkWithMetadata("This is a test document. With multiple sentences.", meta)

	if len(items) == 0 {
		t.Fatal("expected at least 1 item")
	}

	for _, item := range items {
		if item.Metadata["source"] != "test.txt" {
			t.Error("metadata not preserved")
		}
		if item.Metadata["chunk_index"] == nil {
			t.Error("missing chunk_index")
		}
	}
}

func TestIsCodeFile(t *testing.T) {
	tests := map[string]bool{
		"main.go":      true,
		"app.py":       true,
		"index.ts":     true,
		"readme.md":    false, // markdown files are handled by MarkdownChunker, not CodeChunker
		"photo.jpg":    false,
		"data.csv":     false,
		"Program.java": true,
		"lib.rs":       true,
		"Makefile":     false,
	}

	for file, expected := range tests {
		got := IsCodeFile(file)
		if got != expected {
			t.Errorf("IsCodeFile(%q) = %v, want %v", file, got, expected)
		}
	}
}

func TestSplitSentences(t *testing.T) {
	sentences := splitSentences("Hello world. How are you? I am fine!")
	if len(sentences) != 3 {
		t.Errorf("expected 3 sentences, got %d: %v", len(sentences), sentences)
	}
}

func TestCountWords(t *testing.T) {
	if countWords("hello world foo") != 3 {
		t.Error("expected 3 words")
	}
	if countWords("") != 0 {
		t.Error("expected 0 words")
	}
}

func TestGetOverlapText(t *testing.T) {
	text := "one two three four five"
	overlap := getOverlapText(text, 2)
	if overlap != "four five" {
		t.Errorf("expected 'four five', got %q", overlap)
	}

	// Short text.
	short := getOverlapText("hello", 10)
	if short != "hello" {
		t.Errorf("expected 'hello', got %q", short)
	}
}

func TestSplitParagraphs(t *testing.T) {
	text := "First para.\n\nSecond para.\n\nThird para."
	parts := splitParagraphs(text)
	if len(parts) != 3 {
		t.Errorf("expected 3 paragraphs, got %d", len(parts))
	}
}

func TestNewSentenceSplitterDefaults(t *testing.T) {
	s := NewSentenceSplitter(0, -1)
	if s.ChunkSize != 512 {
		t.Errorf("expected default 512, got %d", s.ChunkSize)
	}
	if s.ChunkOverlap != 50 {
		t.Errorf("expected default 50, got %d", s.ChunkOverlap)
	}
}

func TestSplitOversize_NonPositiveLimitsAreClamped(t *testing.T) {
	// Limits below 1 are raised to 1 word / 1 rune, so every piece is tiny
	// but no input is lost and nothing loops forever.
	parts := splitOversize("ab cd", 0, 0)
	if len(parts) < 2 {
		t.Fatalf("parts = %q, want the text cut into several pieces", parts)
	}
	if got := strings.ReplaceAll(strings.Join(parts, ""), " ", ""); got != "abcd" {
		t.Errorf("rejoined text = %q, want %q (no characters lost)", got, "abcd")
	}
}

func TestGetOverlapText_ZeroAndCJKBudget(t *testing.T) {
	if got := getOverlapText("some words here", 0); got != "" {
		t.Errorf("zero overlap = %q, want empty", got)
	}
	// CJK text with fewer tokens than the overlap budget is returned whole.
	short := "你好世界"
	if got := getOverlapText(short, 50); got != short {
		t.Errorf("short CJK overlap = %q, want the whole text", got)
	}
	// With more tokens than the budget only a suffix is kept.
	long := strings.Repeat("你好世界", 20)
	got := getOverlapText(long, 3)
	if got == "" || len(got) >= len(long) || !strings.HasSuffix(long, got) {
		t.Errorf("long CJK overlap = %q, want a proper non-empty suffix", got)
	}
}
