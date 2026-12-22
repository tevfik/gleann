package embedding

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/tokenest"
)

func TestShortTokenLimit(t *testing.T) {
	for model, want := range map[string]int{
		"multilingual-e5-small":                      512,
		"intfloat/multilingual-e5-large-instruct":    512,
		"/m/models/multilingual-e5-small-q8_0.gguf":  512,
		`C:\models\Multilingual-E5-Base.Q4_K_M.gguf`: 512,
		"yoeven/multilingual-e5-large-instruct:q8_0": 512,
		"e5-small":                                512,
		"bge-small-en-v1.5":                       512,
		"BAAI/bge-large-zh-v1.5":                  512,
		"mxbai-embed-large:latest":                512,
		"mixedbread-ai/mxbai-embed-large-v1":      512,
		"snowflake-arctic-embed:335m":             512,
		"Snowflake/snowflake-arctic-embed-m-v1.5": 512,
		"thenlper/gte-base":                       512,
		"all-minilm:l6-v2":                        256,
		"sentence-transformers/all-MiniLM-L6-v2":  256,
		"all-MiniLM-L12-v2-f16.gguf":              256,
		"":                                        0,
		"bge-m3":                                  0,
		"embeddinggemma-300M-Q8_0.gguf":           0,
		"snowflake-arctic-embed2":                 0,
		"Snowflake/snowflake-arctic-embed-l-v2.0": 0,
		"Snowflake/snowflake-arctic-embed-m-long": 0,
		"Alibaba-NLP/gte-large-en-v1.5":           0,
		"intfloat/e5-mistral-7b-instruct":         0,
		"nomic-embed-text":                        0,
		"text-embedding-3-small":                  0,
		"some-multilingual-e5-small-like-model-we-know-nothing-about": 0,
	} {
		if got, ok := ShortTokenLimit(model); got != want || ok != (want > 0) {
			t.Errorf("ShortTokenLimit(%q) = %d, %v, want %d", model, got, ok, want)
		}
	}
	if got := GetModelTokenLimit("multilingual-e5-small"); got != 512 {
		t.Errorf("GetModelTokenLimit = %d", got)
	}
	if ChunkTokens(512) != 440 || ChunkTokens(256) != 220 {
		t.Errorf("ChunkTokens = %d, %d", ChunkTokens(512), ChunkTokens(256))
	}
}

// A chunk of the size gleann cuts for such a model reaches the server whole; a
// longer text is cut near the limit, not at the 800 bytes of an unknown model.
func TestShortModelCut(t *testing.T) {
	c := &Computer{provider: ProviderLlamaCPP, model: "multilingual-e5-small"}
	text := strings.Repeat("Belgelerin parçalanması sırasında ", 400)
	chunk := text[:tokenest.Prefix(text, ChunkTokens(512))]
	if got := c.cutText("passage: "+chunk, 1); got != "passage: "+chunk {
		t.Errorf("a chunk of 440 tokens was cut to %d of %d bytes", len(got), len(chunk))
	}
	if ChunkTokens(256)+tokenest.Count("passage: ") > shortCutTokens(256) {
		t.Error("a chunk for a 256-token model is cut")
	}
	if n := tokenest.Count(c.cutText(text, 1)); n < 440 || n > 448 {
		t.Errorf("long text cut at %d tokens", n)
	}
	if n := tokenest.Count(c.cutText(text, 2)); n > 224 {
		t.Errorf("retry cut at %d tokens", n)
	}
	// Vectors of the old, shorter cut are not reused.
	if c.cacheSalt() == "" {
		t.Error("the cache key does not name the new cut")
	}
	c.maxChars = intp(100)
	if got := c.cutText(text, 1); len(got) > 100 {
		t.Errorf("explicit cap ignored: %d bytes", len(got))
	}
	if s := (&Computer{provider: ProviderOllama, model: "bge-m3"}).cacheSalt(); s != "" {
		t.Errorf("bge-m3 lost its cache keys: %q", s)
	}
}

// One text over the server's limit must not shorten the others of its batch.
func TestShortModelRetryKeepsFittingTextsWhole(t *testing.T) {
	const serverLimit = 1500 // bytes
	got := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		var data []item
		for i, s := range req.Input {
			if len(s) > serverLimit {
				http.Error(w, `{"error":{"message":"input exceeds the available context size"}}`, http.StatusBadRequest)
				return
			}
			data = append(data, item{i, []float32{1, 0}})
		}
		for _, s := range req.Input {
			got[s] = true
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	fits := strings.TrimSpace(strings.Repeat("word ", 290))
	long := strings.TrimSpace(strings.Repeat("words ", 300))
	c := NewComputer(Options{Provider: ProviderLlamaCPP, Model: "multilingual-e5-small", BaseURL: srv.URL, Concurrency: 1})
	if _, err := c.Compute(context.Background(), []string{fits, long}); err != nil {
		t.Fatal(err)
	}
	if !got[fits] {
		t.Error("the text that fits was shortened")
	}
	if got[long] || len(got) != 2 {
		t.Errorf("server embedded %d texts", len(got))
	}
}
