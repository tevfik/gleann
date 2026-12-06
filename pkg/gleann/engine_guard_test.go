package gleann

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
)

// enginedEmbedder is a recordingEmbedder that names its engine.
type enginedEmbedder struct {
	recordingEmbedder
	engine string
}

func (e *enginedEmbedder) EngineName() string { return e.engine }

func TestEngineFamilyAndMismatch(t *testing.T) {
	for _, c := range []struct {
		built, query string
		want         bool
	}{
		{"eif", "llamacpp", true},
		{"llamacpp", "eif", true},
		{"openai", "eif", true},
		{"llamacpp", "ollama", false}, // same ggml family
		{"openai", "llamacpp", false},
		{"eif", "eif", false},
		{"", "eif", false}, // index from before the field: never warn
		{"eif", "", false}, // embedder that does not name an engine
		{"EIF", "eif", false},
	} {
		if got := engineMismatch(c.built, c.query); got != c.want {
			t.Errorf("engineMismatch(%q, %q) = %v, want %v", c.built, c.query, got, c.want)
		}
	}
	if EmbedderEngine(&testEmbedder{dim: 4}) != "" {
		t.Error("an embedder without EngineName must report an unknown engine")
	}
}

func buildEngineIndex(t *testing.T, dir, name, engine string) *enginedEmbedder {
	t.Helper()
	builder, _ := newTestBuilder(t, dir, 8)
	emb := &enginedEmbedder{recordingEmbedder: recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: "embeddinggemma-300m-Q8_0.gguf"}, engine: engine}
	builder.embedder = emb
	if err := builder.Build(context.Background(), name, []Item{{Text: "alpha", Metadata: map[string]any{"source": "a.md"}}}); err != nil {
		t.Fatal(err)
	}
	return emb
}

func loadCapturingLog(t *testing.T, dir, name string, emb EmbeddingComputer) string {
	t.Helper()
	initTestHNSW()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw", SearchConfig: SearchConfig{HybridAlpha: 0.7}}, emb)
	if err := s.Load(context.Background(), name); err != nil {
		t.Fatal(err)
	}
	s.Close()
	return buf.String()
}

// A build records its engine; a search with another engine family warns, the same family or an old meta does not.
func TestEngineRecordedAndWarned(t *testing.T) {
	dir := t.TempDir()
	built := buildEngineIndex(t, dir, "eng", "llamacpp")
	meta, err := GetIndexMeta(dir, "eng")
	if err != nil || meta.EmbeddingEngine != "llamacpp" {
		t.Fatalf("meta engine = %q, %v", meta.EmbeddingEngine, err)
	}

	other := &enginedEmbedder{recordingEmbedder: recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: built.model}, engine: "eif"}
	out := loadCapturingLog(t, dir, "eng", other)
	if !strings.Contains(out, "embedding engine") || !strings.Contains(out, `"llamacpp"`) || !strings.Contains(out, `"eif"`) {
		t.Errorf("no engine warning on a llamacpp index queried by eif: %q", out)
	}

	same := &enginedEmbedder{recordingEmbedder: recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: built.model}, engine: "ollama"}
	if out := loadCapturingLog(t, dir, "eng", same); strings.Contains(out, "embedding engine") {
		t.Errorf("warned for the same engine family: %q", out)
	}

	if err := UpdateIndexMeta(dir, "eng", func(m *IndexMeta) { m.EmbeddingEngine = "" }); err != nil {
		t.Fatal(err)
	}
	if out := loadCapturingLog(t, dir, "eng", other); strings.Contains(out, "embedding engine") {
		t.Errorf("warned for an index without a recorded engine: %q", out)
	}
}

// An embedder that names no engine records nothing (meta field stays absent).
func TestEngineUnnamedNotRecorded(t *testing.T) {
	dir := t.TempDir()
	builder, _ := newTestBuilder(t, dir, 8)
	builder.embedder = &testEmbedder{dim: 8}
	if err := builder.Build(context.Background(), "plain", []Item{{Text: "alpha", Metadata: map[string]any{"source": "a.md"}}}); err != nil {
		t.Fatal(err)
	}
	meta, err := GetIndexMeta(dir, "plain")
	if err != nil || meta.EmbeddingEngine != "" {
		t.Fatalf("engine = %q, %v", meta.EmbeddingEngine, err)
	}
}
