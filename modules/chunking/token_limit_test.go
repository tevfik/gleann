package chunking

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/tokenest"
)

func checkTokenLimit(t *testing.T, chunks []string, limit int) {
	t.Helper()
	for i, c := range chunks {
		if n := tokenest.Count(c); n > limit {
			t.Errorf("chunk %d has %d tokens, limit %d: %.80q", i, n, limit, c)
		}
	}
}

func TestSplitterMaxTokens(t *testing.T) {
	var paras []string
	for i := range 40 {
		paras = append(paras, strings.TrimSpace(strings.Repeat(fmt.Sprintf("Değerlendirmelerimizden %d numaralı cümle. ", i), 1+i%9)))
	}
	paras = append(paras, strings.Repeat("abcdefgh", 500), strings.Repeat("世界", 700), strings.Repeat("kelime ", 900))
	text := strings.Join(paras, "\n\n")

	s := NewSentenceSplitter(512, 50)
	s.MaxTokens = 100
	chunks := s.Chunk(text)
	checkTokenLimit(t, chunks, 100)

	// Without overlap nothing is lost or repeated.
	s.ChunkOverlap = 0
	chunks = s.Chunk(text)
	checkTokenLimit(t, chunks, 100)
	squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if squeeze(strings.Join(chunks, "")) != squeeze(text) {
		t.Error("the chunks do not add up to the text")
	}
}

func TestSplitterMaxTokensOverlap(t *testing.T) {
	var sents []string
	for i := range 60 {
		sents = append(sents, fmt.Sprintf("Sentence number %d ends here.", i))
	}
	s := NewSentenceSplitter(500, 50)
	s.MaxTokens = 100
	chunks := s.Chunk(strings.Join(sents, " "))
	if len(chunks) < 4 {
		t.Fatalf("%d chunks", len(chunks))
	}
	for i := 1; i < len(chunks); i++ {
		// A tenth of the limit, like 50 of 500 words, in whole words.
		head := strings.Join(strings.Fields(chunks[i])[:4], " ")
		if !strings.Contains(chunks[i-1], head) {
			t.Errorf("chunk %d does not repeat the end of the one before: %.60q", i, chunks[i])
		}
	}
	if got := tailTokens("one two three", 0); got != "" {
		t.Errorf("tail with no room = %q", got)
	}
}

func TestMarkdownMaxTokensCountsHeaderAndTables(t *testing.T) {
	row := func(i, words int) string { return fmt.Sprintf("| r%d | %s |", i, strings.Repeat("hücre ", words)) }
	var b strings.Builder
	b.WriteString("# Yönetmelik\n\n## Uzunca bir başlık metni burada\n\n")
	b.WriteString(strings.Repeat("Değerlendirme sonuçları açıklandı. ", 200))
	b.WriteString("\n\n| ad | açıklama |\n|----|----------|\n")
	for i := range 30 {
		b.WriteString(row(i, 5+i) + "\n")
	}
	b.WriteString(row(99, 400) + "\n\n") // one row beyond the limit
	b.WriteString("| " + strings.Repeat("sütun | ", 150) + "\n|" + strings.Repeat("---|", 150) + "\n" + row(1, 3) + "\n")

	mc := NewMarkdownChunker(512, 50)
	mc.SetMaxTokens(120)
	var texts []string
	cells, cols, tables := 0, 0, 0
	for _, c := range mc.ChunkMarkdown(b.String(), "a.md") {
		texts = append(texts, c.Text)
		cells += strings.Count(c.RawText, "hücre")
		cols += strings.Count(c.RawText, "sütun")
		if strings.HasPrefix(c.RawText, "| ad | açıklama |\n|----|") {
			tables++
		}
	}
	checkTokenLimit(t, texts, 120)
	if want := 30*5 + 29*30/2 + 400 + 3; cells != want || cols != 150 {
		t.Errorf("cells = %d (want %d), columns = %d (want 150)", cells, want, cols)
	}
	if tables < 10 {
		t.Errorf("only %d parts repeat the table header", tables)
	}
}

func FuzzSplitterMaxTokens(f *testing.F) {
	f.Add("One. Two!\n\nThree 表格 | a | b |", uint8(3))
	f.Add(strings.Repeat("x", 300)+"\n\n"+strings.Repeat("1", 90), uint8(1))
	f.Fuzz(func(t *testing.T, text string, limit uint8) {
		text = strings.ToValidUTF8(text, "?")
		s := NewSentenceSplitter(512, 0)
		s.MaxTokens = max(int(limit), 2)
		chunks := s.Chunk(text)
		checkTokenLimit(t, chunks, s.MaxTokens)
		squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
		if squeeze(strings.Join(chunks, "")) != squeeze(text) {
			t.Fatalf("text changed: %q -> %q", text, chunks)
		}
	})
}
