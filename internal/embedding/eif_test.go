//go:build eif

package embedding

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func cosineSimilarity(a, b []float32) float32 {
	var dot, normA, normB float32
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (float32(math.Sqrt(float64(normA))) * float32(math.Sqrt(float64(normB))))
}

func testEmbeddingWithModel(t *testing.T, modelName string) {
	comp := NewComputer(Options{
		Provider: ProviderEIF,
		Model:    modelName,
	})

	ctx := context.Background()
	texts := []string{
		"function to sort an array of integers using quicksort",
		"algorithm to order a list of numbers efficiently",
		"delicious recipe for baking fresh Italian pizza dough",
	}

	t0 := time.Now()
	embeddings, err := comp.Compute(ctx, texts)
	elapsed := time.Since(t0)

	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			t.Skipf("[%s] model file not found on disk, skipping: %v", modelName, err)
		}
		t.Fatalf("[%s] EIF Compute failed: %v", modelName, err)
	}

	if len(embeddings) != 3 {
		t.Fatalf("[%s] expected 3 embeddings, got %d", modelName, len(embeddings))
	}

	dim := len(embeddings[0])
	for i, emb := range embeddings {
		if len(emb) != dim {
			t.Errorf("[%s] text %d: expected dim %d, got %d", modelName, i, dim, len(emb))
		}
	}

	sim12 := cosineSimilarity(embeddings[0], embeddings[1])
	sim13 := cosineSimilarity(embeddings[0], embeddings[2])
	sim23 := cosineSimilarity(embeddings[1], embeddings[2])

	t.Logf("[%s] Computed %d embeddings (dim %d) in %v (avg %.2f ms/emb)",
		modelName, len(texts), dim, elapsed, float64(elapsed.Milliseconds())/float64(len(texts)))
	t.Logf("[%s] Sim(1, 2) [Sorting vs Ordering]: %.4f", modelName, sim12)
	t.Logf("[%s] Sim(1, 3) [Sorting vs Pizza]:    %.4f", modelName, sim13)
	t.Logf("[%s] Sim(2, 3) [Ordering vs Pizza]:   %.4f", modelName, sim23)

	if sim12 <= sim13 || sim12 <= sim23 {
		t.Errorf("[%s] Semantic clustering check failed: sim12=%.4f should be greater than sim13=%.4f and sim23=%.4f",
			modelName, sim12, sim13, sim23)
	}
}

func TestEIFComputerBGEM3(t *testing.T) {
	testEmbeddingWithModel(t, "bge-m3")
}

func TestEIFComputerMiniLM_Q8(t *testing.T) {
	testEmbeddingWithModel(t, "minilm.gguf")
}

func TestEIFComputerBGESmall_Q8(t *testing.T) {
	testEmbeddingWithModel(t, "bge-small-en-q8_0.gguf")
}

func TestEIFComputerSnowflakeXS_Q8(t *testing.T) {
	testEmbeddingWithModel(t, "snowflake-xs-q8_0.gguf")
}

func TestEIFComputerGranite30M_Q8(t *testing.T) {
	testEmbeddingWithModel(t, laneTestModel())
}

// The parallel worker pool must produce exactly the vectors a single
// instance does, in input order.
func TestEIFParallelMatchesSerial(t *testing.T) {
	eng, err := GetOrLoadEIF(laneTestModel())
	if err != nil {
		t.Skipf("model not available: %v", err)
	}
	texts := make([]string, 37)
	for i := range texts {
		texts[i] = strings.Repeat("func Example() { return value } // passage ", 1+i%9) + string(rune('a'+i%26))
	}
	got, err := eng.Compute(context.Background(), texts)
	if err != nil {
		t.Fatal(err)
	}
	for i, txt := range texts {
		want, rc := embedOne(eng.bert, txt, eng.Dim())
		if rc != 0 {
			t.Fatalf("serial embed %d failed: %d", i, rc)
		}
		if cs := cosineSimilarity(got[i], want); cs < 0.99999 {
			t.Fatalf("text %d: parallel vs serial cosine %.6f", i, cs)
		}
	}
	if len(eng.extra) == 0 && embedThreads() > 1 {
		t.Fatalf("expected extra worker instances to be created")
	}
}

func TestLongestFirst(t *testing.T) {
	got := longestFirst([]string{"bb", "a", "dddd", "ee", ""})
	if want := []int{2, 0, 3, 1, 4}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
