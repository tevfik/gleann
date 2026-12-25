// Package chunking provides text splitting utilities for indexing.
package chunking

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/tokenest"
)

// Chunk represents a piece of text and its associated metadata.
type Chunk struct {
	Text     string
	Metadata map[string]any
}

// SentenceSplitter splits text into chunks by sentences.
type SentenceSplitter struct {
	ChunkSize    int
	ChunkOverlap int

	// MaxTokens, when positive, limits a chunk by its estimated tokens
	// (tokenest) instead of by ChunkSize words: an embedding model with a short
	// input does not see what lies beyond its limit. The overlap keeps the
	// ratio ChunkOverlap/ChunkSize, and is dropped where it does not fit.
	MaxTokens int

	// plainMarks makes a page marker line ordinary text, see
	// MarkdownChunker.SetPageMarks.
	plainMarks bool
}

func (s *SentenceSplitter) isMark(line string) bool { return !s.plainMarks && isPageMarker(line) }

func (s *SentenceSplitter) splitAtMarks(text string) []string {
	if s.plainMarks {
		return []string{text}
	}
	return splitAtPageMarkers(text)
}

// NewSentenceSplitter creates a new sentence splitter with the given parameters.
func NewSentenceSplitter(chunkSize, chunkOverlap int) *SentenceSplitter {
	if chunkSize <= 0 {
		chunkSize = 512
	}
	if chunkOverlap < 0 {
		chunkOverlap = 50
	}
	return &SentenceSplitter{
		ChunkSize:    chunkSize,
		ChunkOverlap: chunkOverlap,
	}
}

// Chunk splits text into chunks.
func (s *SentenceSplitter) Chunk(text string) []string {
	if text == "" {
		return nil
	}

	// Try paragraph splitting first.
	paragraphs := splitParagraphs(text)
	if len(paragraphs) <= 1 {
		// Fall back to sentence splitting.
		return s.chunkBySentences(text)
	}

	var chunks []string
	var currentChunk strings.Builder
	currentLen := 0
	limit := s.limit()

	for _, para := range paragraphs {
		paraLen := s.size(para)
		if s.oversize(para) {
			// A paragraph that alone exceeds the limit: flush what is pending
			// and split it by sentences, hard-splitting where needed.
			if currentLen > 0 {
				chunks = append(chunks, strings.TrimSpace(currentChunk.String()))
				currentChunk.Reset()
				currentLen = 0
			}
			chunks = append(chunks, s.chunkBySentences(para)...)
			continue
		}
		if currentLen+paraLen > limit && currentLen > 0 {
			chunks = append(chunks, strings.TrimSpace(currentChunk.String()))
			// Overlap: keep some of the previous content.
			overlapText := s.overlapText(currentChunk.String(), paraLen)
			currentChunk.Reset()
			if overlapText != "" {
				currentChunk.WriteString(overlapText)
				currentChunk.WriteString("\n\n")
				currentLen = s.size(overlapText)
			} else {
				currentLen = 0
			}
		}
		if currentLen > 0 {
			currentChunk.WriteString("\n\n")
		}
		currentChunk.WriteString(para)
		currentLen += paraLen
	}

	if currentLen > 0 {
		chunks = append(chunks, strings.TrimSpace(currentChunk.String()))
	}

	return chunks
}

// ChunkWithMetadata splits text and preserves source metadata.
func (s *SentenceSplitter) ChunkWithMetadata(text string, metadata map[string]any) []Chunk {
	chunks := s.Chunk(text)
	items := make([]Chunk, len(chunks))
	for i, chunk := range chunks {
		meta := make(map[string]any)
		for k, v := range metadata {
			meta[k] = v
		}
		meta["chunk_index"] = i
		meta["total_chunks"] = len(chunks)
		items[i] = Chunk{
			Text:     chunk,
			Metadata: meta,
		}
	}
	return items
}

// chunkBySentences splits text into chunks by sentences.
func (s *SentenceSplitter) chunkBySentences(text string) []string {
	var sentences []string
	for _, part := range s.splitAtMarks(text) {
		if s.isMark(part) {
			sentences = append(sentences, part)
			continue
		}
		for _, sent := range splitSentences(part) {
			// Text without sentence punctuation (logs, minified text, CJK) arrives
			// as one huge "sentence": hard-split it at the size limit.
			sentences = append(sentences, s.hardSplit(sent)...)
		}
	}
	if len(sentences) == 0 {
		return nil
	}

	var chunks []string
	var currentChunk strings.Builder
	currentLen := 0
	limit := s.limit()

	afterMarker := false
	for _, sent := range sentences {
		sentLen := s.size(sent)
		marker := s.isMark(sent)
		sep := " "
		if marker || afterMarker {
			sep = "\n" // a page marker counts only on a line of its own
		}
		afterMarker = marker
		if currentLen+sentLen > limit && currentLen > 0 {
			chunks = append(chunks, strings.TrimSpace(currentChunk.String()))
			overlapText := s.overlapText(currentChunk.String(), sentLen)
			currentChunk.Reset()
			if overlapText != "" {
				currentChunk.WriteString(overlapText)
				currentChunk.WriteString(sep)
				currentLen = s.size(overlapText)
			} else {
				currentLen = 0
			}
		}
		if currentLen > 0 {
			currentChunk.WriteString(sep)
		}
		currentChunk.WriteString(sent)
		currentLen += sentLen
	}

	if currentLen > 0 {
		chunks = append(chunks, strings.TrimSpace(currentChunk.String()))
	}

	return chunks
}

// CodeChunker splits code files into logical chunks based on structure.
type CodeChunker struct {
	ChunkSize    int
	ChunkOverlap int
}

// NewCodeChunker creates a new code chunker.
func NewCodeChunker(chunkSize, chunkOverlap int) *CodeChunker {
	if chunkSize <= 0 {
		chunkSize = 512
	}
	return &CodeChunker{
		ChunkSize:    chunkSize,
		ChunkOverlap: chunkOverlap,
	}
}

// Chunk splits code into logical chunks (by function/class boundaries).
func (c *CodeChunker) Chunk(code string) []string {
	lines := strings.Split(code, "\n")
	if len(lines) == 0 {
		return nil
	}

	var chunks []string
	var currentChunk strings.Builder
	currentLines := 0

	for _, line := range lines {
		// Detect function/class boundaries.
		isBoundary := isCodeBoundary(line)

		if isBoundary && currentLines >= c.ChunkSize/10 {
			// Start new chunk at boundary.
			if currentLines > 0 {
				chunks = append(chunks, strings.TrimRight(currentChunk.String(), "\n"))
			}
			currentChunk.Reset()
			currentLines = 0
		}

		currentChunk.WriteString(line)
		currentChunk.WriteString("\n")
		currentLines++

		// Also split if chunk is too large.
		if currentLines >= c.ChunkSize/5 {
			chunks = append(chunks, strings.TrimRight(currentChunk.String(), "\n"))
			currentChunk.Reset()
			currentLines = 0
		}
	}

	if currentLines > 0 {
		chunks = append(chunks, strings.TrimRight(currentChunk.String(), "\n"))
	}

	return chunks
}

// ChunkWithMetadata splits code and preserves metadata.
func (c *CodeChunker) ChunkWithMetadata(code string, metadata map[string]any) []Chunk {
	chunks := c.Chunk(code)
	items := make([]Chunk, len(chunks))
	for i, chunk := range chunks {
		meta := make(map[string]any)
		for k, v := range metadata {
			meta[k] = v
		}
		meta["chunk_index"] = i
		meta["total_chunks"] = len(chunks)
		items[i] = Chunk{
			Text:     chunk,
			Metadata: meta,
		}
	}
	return items
}

// isCodeBoundary detects if a line is a function/class/method boundary.
func isCodeBoundary(line string) bool {
	trimmed := strings.TrimSpace(line)
	// Common code boundaries.
	prefixes := []string{
		"func ", "def ", "class ", "type ", "pub fn ",
		"public ", "private ", "protected ",
		"function ", "const ", "var ", "let ",
		"impl ", "trait ", "interface ",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(trimmed, p) {
			return true
		}
	}
	return false
}

// IsCodeFile checks if a filename looks like a source code file.
func IsCodeFile(filename string) bool {
	codeExts := map[string]bool{
		".go": true, ".py": true, ".js": true, ".jsx": true,
		".ts": true, ".tsx": true, ".mts": true, ".cts": true, ".mjs": true, ".cjs": true, ".java": true, ".c": true,
		".cpp": true, ".cc": true, ".cxx": true, ".h": true,
		".hpp": true, ".rs": true, ".rb": true, ".php": true,
		".swift": true, ".kt": true, ".kts": true, ".scala": true,
		".cs": true, ".r": true, ".lua": true, ".sh": true,
		".bash": true, ".zsh": true, ".zig": true, ".vue": true,
		".svelte": true, ".m": true, ".mm": true,
	}

	for ext := range codeExts {
		if strings.HasSuffix(strings.ToLower(filename), ext) {
			return true
		}
	}
	return false
}

// --- Helper functions ---

func splitParagraphs(text string) []string {
	parts := strings.Split(text, "\n\n")
	var paragraphs []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	return paragraphs
}

func splitSentences(text string) []string {
	var sentences []string
	var current strings.Builder

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		current.WriteRune(runes[i])

		// Detect sentence end: period/question/exclamation followed by space or end.
		if runes[i] == '.' || runes[i] == '?' || runes[i] == '!' || runes[i] == '。' || runes[i] == '！' || runes[i] == '？' {
			// CJK full-stops are not followed by a space.
			cjkStop := runes[i] == '。' || runes[i] == '！' || runes[i] == '？'
			if cjkStop || i+1 >= len(runes) || unicode.IsSpace(runes[i+1]) {
				s := strings.TrimSpace(current.String())
				if s != "" {
					sentences = append(sentences, s)
				}
				current.Reset()
			}
		}
	}

	remaining := strings.TrimSpace(current.String())
	if remaining != "" {
		sentences = append(sentences, remaining)
	}

	return sentences
}

// maxRunesPerWord bounds a chunk in characters (ChunkSize * maxRunesPerWord) so
// that text without spaces cannot slip past the word-based limit.
const maxRunesPerWord = 16

// oversize reports whether text alone exceeds the chunk size.
func (s *SentenceSplitter) oversize(text string) bool {
	return s.size(text) > s.limit()
}

// limit is the most a chunk may hold, in the unit of size.
func (s *SentenceSplitter) limit() int {
	if s.MaxTokens > 0 {
		return s.MaxTokens
	}
	return s.ChunkSize
}

// size measures text against limit: estimated tokens with MaxTokens, else
// words (weight).
func (s *SentenceSplitter) size(text string) int {
	if s.MaxTokens > 0 {
		return tokenest.Count(text)
	}
	return weight(text)
}

// hardSplit cuts text at the limit, if it is larger.
func (s *SentenceSplitter) hardSplit(text string) []string {
	if s.MaxTokens > 0 {
		return splitTokens(text, s.MaxTokens)
	}
	return splitOversize(text, s.ChunkSize, s.ChunkSize*maxRunesPerWord)
}

// overlapText is the end of chunk to repeat before the next piece, which has
// the given size. Page markers are left out: the chunk before has them already,
// and the overlap would cut them or put them inside a line.
func (s *SentenceSplitter) overlapText(chunk string, next int) string {
	if !s.plainMarks {
		chunk = withoutPageMarkers(chunk)
	}
	if s.MaxTokens <= 0 {
		return getOverlapText(chunk, s.ChunkOverlap)
	}
	room := min(s.MaxTokens*s.ChunkOverlap/max(s.ChunkSize, 1), s.MaxTokens-next)
	return tailTokens(chunk, room)
}

// tailTokens returns the last whole words of text within limit estimated
// tokens, or "" when not even one fits.
func tailTokens(text string, limit int) string {
	starts := tokenStarts(text)
	from := len(text)
	for i := len(starts) - 1; i >= 0; i-- {
		// A word is at least one token, so this stops after limit steps.
		if tokenest.Count(text[starts[i]:]) > limit {
			break
		}
		from = starts[i]
	}
	return strings.TrimSpace(text[from:])
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func containsCJK(text string) bool {
	for _, r := range text {
		if isCJK(r) {
			return true
		}
	}
	return false
}

// tokenStarts returns the byte offsets at which a token starts. A token is a
// whitespace-separated field, except that every CJK character counts as a token
// of its own (CJK text has no spaces).
func tokenStarts(text string) []int {
	var starts []int
	prev := 0 // 0 space, 1 word, 2 CJK
	for i, r := range text {
		k := runeKind(r)
		if k == 2 || (k == 1 && prev != 1) {
			starts = append(starts, i)
		}
		prev = k
	}
	return starts
}

func runeKind(r rune) int {
	switch {
	case unicode.IsSpace(r):
		return 0
	case isCJK(r):
		return 2
	default:
		return 1
	}
}

// weight is the size of text for packing: its token count, or its length in
// characters divided by maxRunesPerWord when that is larger (text without spaces).
func weight(text string) int {
	w := countWords(text)
	if r := (utf8.RuneCountInString(text) + maxRunesPerWord - 1) / maxRunesPerWord; r > w {
		return r
	}
	return w
}

func countWords(text string) int {
	return len(tokenStarts(text))
}

// splitOversize cuts text into pieces of at most maxWords tokens and maxRunes
// characters. It breaks at the last newline in a piece, else at the last
// space, else hard at the limit. It only cuts between runes, so UTF-8
// sequences stay intact. Text within the limits is returned unchanged.
func splitOversize(text string, maxWords, maxRunes int) []string {
	if maxWords < 1 {
		maxWords = 1
	}
	if maxRunes < 1 {
		maxRunes = 1
	}
	if countWords(text) <= maxWords && utf8.RuneCountInString(text) <= maxRunes {
		return []string{text}
	}
	rs := []rune(text)
	var out []string
	add := func(from, to int) {
		if p := strings.TrimSpace(string(rs[from:to])); p != "" {
			out = append(out, p)
		}
	}
	start := 0
	for start < len(rs) {
		words, prev, cut := 0, 0, len(rs)
		for i := start; i < len(rs); i++ {
			k := runeKind(rs[i])
			if k == 2 || (k == 1 && prev != 1) {
				words++
			}
			if words > maxWords || i-start >= maxRunes {
				cut = i
				break
			}
			prev = k
		}
		if cut == len(rs) {
			add(start, cut)
			break
		}
		brk := breakBefore(rs, start, cut)
		add(start, brk)
		start = brk
	}
	return out
}

func getOverlapText(text string, overlapWords int) string {
	if overlapWords <= 0 {
		return ""
	}
	if starts := tokenStarts(text); len(starts) > 0 && containsCJK(text) {
		if len(starts) <= overlapWords {
			return tailRunes(text, overlapWords*maxRunesPerWord)
		}
		return text[starts[len(starts)-overlapWords]:]
	}
	words := strings.Fields(text)
	if len(words) <= overlapWords {
		return tailRunes(text, overlapWords*maxRunesPerWord)
	}
	return strings.Join(words[len(words)-overlapWords:], " ")
}

// tailRunes returns at most the last n runes of text (never cutting inside a
// UTF-8 sequence). It keeps the overlap of a chunk made of a few huge tokens
// from duplicating the whole chunk.
func tailRunes(text string, n int) string {
	if n < 1 || utf8.RuneCountInString(text) <= n {
		return text
	}
	rs := []rune(text)
	return string(rs[len(rs)-n:])
}

// breakBefore returns where to cut rs[start:] at or before cut: after the last
// newline, else after the last space, else at cut.
func breakBefore(rs []rune, start, cut int) int {
	sp := -1
	for i := cut - 1; i > start; i-- {
		if rs[i] == '\n' {
			return i + 1
		}
		if sp < 0 && unicode.IsSpace(rs[i]) {
			sp = i
		}
	}
	if sp > start {
		return sp + 1
	}
	return cut
}

// splitTokens is splitOversize for a limit in estimated tokens.
func splitTokens(text string, limit int) []string {
	var out []string
	for {
		n := tokenest.Prefix(text, limit)
		if n == len(text) {
			if p := strings.TrimSpace(text); p != "" {
				out = append(out, p)
			}
			return out
		}
		if n == 0 { // a limit below one rune: still make progress
			_, n = utf8.DecodeRuneInString(text)
		}
		rs := []rune(text[:n])
		brk := len(string(rs[:breakBefore(rs, 0, len(rs))]))
		if p := strings.TrimSpace(text[:brk]); p != "" {
			out = append(out, p)
		}
		text = text[brk:]
	}
}
