package embedding

import (
	"path"
	"regexp"
	"strings"

	"github.com/tevfik/gleann/internal/tokenest"
)

// shortModels matches the names of embedding model families that read a short
// input only, as they appear in Ollama, on Hugging Face and as GGUF files. The
// expressions are anchored on purpose: newer members of some families
// (snowflake-arctic-embed2, gte-large-en-v1.5, e5-mistral) read long texts.
var shortModels = []struct {
	name  *regexp.Regexp
	limit int
}{
	{regexp.MustCompile(`^(multilingual-)?e5(-(small|base|large)(-v2)?(-instruct|-unsup)?)?$`), 512},
	{regexp.MustCompile(`^bge-(small|base|large)(-(en|zh)(-v1\.5)?)?$`), 512},
	{regexp.MustCompile(`^mxbai-embed-large(-v1)?$`), 512},
	{regexp.MustCompile(`^snowflake-arctic-embed(-(xs|s|m|l)(-v1\.5)?)?$`), 512},
	{regexp.MustCompile(`^(thenlper-)?gte-(small|base|large)$`), 512},
	{regexp.MustCompile(`^(sentence-transformers-)?all-minilm(-l(6|12)(-v2)?)?$`), 256},
}

// quantSuffix is the quantisation part of a GGUF file name.
var quantSuffix = regexp.MustCompile(`[-._](q\d+(_[0-9a-z]+)*|iq\d+(_[0-9a-z]+)*|f16|f32|bf16|fp16)$`)

// ShortTokenLimit returns the input limit in tokens of a model known to read
// at most 512 tokens, whatever form its name takes ("multilingual-e5-small",
// "intfloat/multilingual-e5-small", ".../multilingual-e5-small-q8_0.gguf",
// "all-minilm:l6-v2"). ok is false for models with a longer or unknown limit.
func ShortTokenLimit(model string) (limit int, ok bool) {
	name := strings.ToLower(strings.TrimSpace(model))
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name, _, _ = strings.Cut(name, ":")
	name = strings.TrimSuffix(name, ".gguf")
	name = quantSuffix.ReplaceAllString(name, "")
	for _, m := range shortModels {
		if m.name.MatchString(name) {
			return m.limit, true
		}
	}
	return 0, false
}

// ChunkTokens is the chunk size, in estimated tokens, for a model that reads
// at most limit tokens: 440 of 512. The rest is room for the estimate being
// low, the passage prefix and the start and end tokens. Measured on QASPER
// against 512 words: 400 loses evidence in the first ten results, 480 leaves
// some Turkish chunks over the limit; 440 does neither and finds more in
// results of equal length.
func ChunkTokens(limit int) int { return limit * 55 / 64 }

// shortCutTokens is where a text for such a model is cut, in estimated tokens,
// when the provider does not cut it itself. It is above ChunkTokens, so a chunk
// of that size with its prefix is sent whole.
func shortCutTokens(limit int) int { return limit * 7 / 8 }

// truncateTokens cuts text to at most n estimated tokens, at a space if any.
func truncateTokens(text string, n int) string {
	end := tokenest.Prefix(text, max(n, 1))
	if end == len(text) {
		return text
	}
	if sp := strings.LastIndexByte(text[:end], ' '); sp > 0 {
		end = sp
	}
	return text[:end]
}
