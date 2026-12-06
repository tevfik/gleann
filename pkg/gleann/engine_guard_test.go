package gleann

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
)

// enginedEmbedder is a recordingEmbedder that names its engine (and numerics revision).
type enginedEmbedder struct {
	*recordingEmbedder
	engine, rev string
}

func (e *enginedEmbedder) EngineName() string { return e.engine }
func (e *enginedEmbedder) EngineRev() string  { return e.rev }

func newEngined(model, engine, rev string) *enginedEmbedder {
	return &enginedEmbedder{recordingEmbedder: &recordingEmbedder{testEmbedder: testEmbedder{dim: 8}, model: model}, engine: engine, rev: rev}
}

const gemma300 = "embeddinggemma-300m-Q8_0.gguf"

func TestEngineFamilyAndMismatch(t *testing.T) {
	for _, c := range []struct {
		built, query string
		want         bool
	}{
		{"eif", "llamacpp", true}, {"llamacpp", "eif", true}, {"openai", "eif", true},
		{"llamacpp", "ollama", false}, {"openai", "llamacpp", false}, {"eif", "eif", false},
		{"", "eif", false}, {"eif", "", false}, {"EIF", "eif", false},
	} {
		if got := engineMismatch(c.built, c.query); got != c.want {
			t.Errorf("engineMismatch(%q, %q) = %v, want %v", c.built, c.query, got, c.want)
		}
	}
	if EmbedderEngine(&testEmbedder{dim: 4}) != "" || EmbedderEngineRev(&testEmbedder{dim: 4}) != "" {
		t.Error("an embedder without EngineName/EngineRev must report an unknown engine")
	}
	for m, want := range map[string]bool{
		"embeddinggemma-300m": true, "/m/embeddinggemma-300M-Q8_0.gguf": true, "embeddinggemma:300m": true, "embeddinggemma": true,
		"embeddinggemma-2": false, "embeddinggemma2-q8": false, "bge-m3": false,
	} {
		if IsEmbeddingGemma300(m) != want {
			t.Errorf("IsEmbeddingGemma300(%q) != %v", m, want)
		}
	}
}

func buildEngineIndex(t *testing.T, dir, name string, emb EmbeddingComputer) {
	t.Helper()
	builder, _ := newTestBuilder(t, dir, 8)
	builder.embedder = emb
	if err := builder.Build(context.Background(), name, []Item{{Text: "alpha", Metadata: map[string]any{"source": "a.md"}}}); err != nil {
		t.Fatal(err)
	}
}

func captureLog(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	return &buf, func() { log.SetOutput(prev) }
}

func loadLog(t *testing.T, dir, name string, emb EmbeddingComputer) string {
	t.Helper()
	initTestHNSW()
	buf, restore := captureLog(t)
	defer restore()
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw", SearchConfig: SearchConfig{HybridAlpha: 0.7}}, emb)
	if err := s.Load(context.Background(), name); err != nil {
		t.Fatal(err)
	}
	s.Close()
	return buf.String()
}

func TestBuildRecordsEngineAndRev(t *testing.T) {
	dir := t.TempDir()
	buildEngineIndex(t, dir, "a", newEngined(gemma300, "eif", GemmaDenseRev))
	buildEngineIndex(t, dir, "b", newEngined(gemma300, "llamacpp", ""))
	buildEngineIndex(t, dir, "c", &testEmbedder{dim: 8})
	for name, want := range map[string][2]string{"a": {"eif", GemmaDenseRev}, "b": {"llamacpp", ""}, "c": {"", ""}} {
		m, err := GetIndexMeta(dir, name)
		if err != nil || m.EmbeddingEngine != want[0] || m.EmbeddingEngineRev != want[1] {
			t.Errorf("%s: engine %q rev %q (%v), want %v", name, m.EmbeddingEngine, m.EmbeddingEngineRev, err, want)
		}
	}
}

// A plain eif-versus-server load says nothing (their vectors agree for the verified models); only the possible
// old eif vectors of EmbeddingGemma-300m warn on Load, and a repair or a build that records the engine silences it.
func TestLoadWarnsOnlyForPossibleOldEIFGemma(t *testing.T) {
	dir := t.TempDir()
	buildEngineIndex(t, dir, "srv", newEngined(gemma300, "llamacpp", ""))
	eif := newEngined(gemma300, "eif", GemmaDenseRev)
	if out := loadLog(t, dir, "srv", eif); strings.Contains(out, "WARNING: Index") {
		t.Errorf("a llamacpp-built index queried by eif warned: %q", out)
	}
	// old meta: no engine recorded
	if err := UpdateIndexMeta(dir, "srv", func(m *IndexMeta) { m.EmbeddingEngine = "" }); err != nil {
		t.Fatal(err)
	}
	out := loadLog(t, dir, "srv", eif)
	if !strings.Contains(out, "gleann index repair srv") || !strings.Contains(out, "v1.24.0 or older") {
		t.Errorf("no conditional repair warning for an engine-less gemma-300m index under eif: %q", out)
	}
	if out := loadLog(t, dir, "srv", newEngined(gemma300, "llamacpp", "")); strings.Contains(out, "WARNING: Index") {
		t.Errorf("warned although the query engine is not eif: %q", out)
	}
	// other models and an old meta of another model never warn
	if err := UpdateIndexMeta(dir, "srv", func(m *IndexMeta) { m.EmbeddingModel = "multilingual-e5-small" }); err != nil {
		t.Fatal(err)
	}
	if out := loadLog(t, dir, "srv", newEngined("multilingual-e5-small", "eif", "")); strings.Contains(out, "WARNING: Index") {
		t.Errorf("warned for another model: %q", out)
	}
}

// Repair (Compact) re-embeds every passage: the meta then names the repairing engine and its revision, and the
// first vectors of a lexical-only index are recorded too.
func TestCompactAndFirstVectorsRecordEngine(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	buildEngineIndex(t, dir, "rep", newEngined(gemma300, "llamacpp", ""))
	if err := UpdateIndexMeta(dir, "rep", func(m *IndexMeta) { m.EmbeddingEngine = "" }); err != nil { // as an old index
		t.Fatal(err)
	}
	builder, _ := newTestBuilder(t, dir, 8)
	builder.embedder = newEngined(gemma300, "eif", GemmaDenseRev)
	if _, err := builder.Compact(ctx, "rep"); err != nil {
		t.Fatal(err)
	}
	m, _ := GetIndexMeta(dir, "rep")
	if m.EmbeddingEngine != "eif" || m.EmbeddingEngineRev != GemmaDenseRev {
		t.Fatalf("after repair: engine %q rev %q", m.EmbeddingEngine, m.EmbeddingEngineRev)
	}
	if out := loadLog(t, dir, "rep", newEngined(gemma300, "eif", GemmaDenseRev)); strings.Contains(out, "WARNING: Index") {
		t.Errorf("a repaired index still warns: %q", out)
	}

	lb, _ := newTestBuilder(t, dir, 8)
	lb.embedder = nil
	if err := lb.BuildLexicalOnly("lex", []Item{{Text: "alpha", Metadata: map[string]any{"source": "a.md"}}}); err != nil {
		t.Fatal(err)
	}
	vb, _ := newTestBuilder(t, dir, 8)
	vb.embedder = newEngined(gemma300, "eif", GemmaDenseRev)
	if _, err := vb.UpdateIndexWithStats(ctx, "lex", []Item{{Text: "beta", Metadata: map[string]any{"source": "b.md"}}}, nil); err != nil {
		t.Fatal(err)
	}
	m, _ = GetIndexMeta(dir, "lex")
	if !m.VectorReady || m.EmbeddingEngine != "eif" || m.EmbeddingEngineRev != GemmaDenseRev {
		t.Fatalf("first vectors of a lexical-only index: ready=%v engine %q rev %q", m.VectorReady, m.EmbeddingEngine, m.EmbeddingEngineRev)
	}
}

// An incremental update keeps the recorded engine, and warns when it appends vectors of another engine family or
// to an index that may hold old eif vectors.
func TestIncrementalUpdateWarnsOnEngineChange(t *testing.T) {
	ctx := context.Background()
	add := func(dir, name string, emb EmbeddingComputer) string {
		buf, restore := captureLog(t)
		defer restore()
		b, _ := newTestBuilder(t, dir, 8)
		b.embedder = emb
		if err := b.UpdateIndex(ctx, name, []Item{{Text: "beta", Metadata: map[string]any{"source": "b.md"}}}, nil); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	dir := t.TempDir()
	buildEngineIndex(t, dir, "x", newEngined("some-model", "llamacpp", ""))
	if out := add(dir, "x", newEngined("some-model", "ollama", "")); strings.Contains(out, "WARNING") {
		t.Errorf("same family warned: %q", out)
	}
	out := add(dir, "x", newEngined("some-model", "eif", ""))
	if !strings.Contains(out, `"eif" engine`) || !strings.Contains(out, "gleann index repair x") {
		t.Errorf("no warning for an update by another engine family: %q", out)
	}
	if m, _ := GetIndexMeta(dir, "x"); m.EmbeddingEngine != "llamacpp" {
		t.Errorf("an incremental update rewrote the engine to %q", m.EmbeddingEngine)
	}

	buildEngineIndex(t, dir, "old", newEngined(gemma300, "llamacpp", ""))
	if err := UpdateIndexMeta(dir, "old", func(m *IndexMeta) { m.EmbeddingEngine = "" }); err != nil {
		t.Fatal(err)
	}
	out = add(dir, "old", newEngined(gemma300, "eif", GemmaDenseRev))
	if !strings.Contains(out, "mixes two vector spaces") || !strings.Contains(out, "gleann index repair old") {
		t.Errorf("no warning for a sync into a possibly old eif gemma index: %q", out)
	}
}
