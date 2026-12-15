package embedding

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/modelcatalog"
)

// A catalogue id or file name of an installed embedding model maps to its file, so embedding_model
// "embeddinggemma-2" works with the eif provider (the file is embeddinggemma-2-Q8_0.gguf).
func TestCatalogEmbeddingPath(t *testing.T) {
	t.Setenv("GLEANN_CONFIG_DIR", t.TempDir())
	e, ok := modelcatalog.Find("embeddinggemma-2")
	if !ok {
		t.Fatal("embeddinggemma-2 not in the catalogue")
	}
	if _, ok := catalogEmbeddingPath("embeddinggemma-2"); ok {
		t.Fatal("not installed yet, must not resolve")
	}
	if err := os.MkdirAll(filepath.Dir(e.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path(), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"embeddinggemma-2", e.File} {
		if p, ok := catalogEmbeddingPath(name); !ok || p != e.Path() {
			t.Errorf("%s: %q %v", name, p, ok)
		}
	}
	if _, ok := catalogEmbeddingPath("bge-reranker-v2-m3"); ok {
		t.Error("a reranker is not an embedding model")
	}
}

func TestResolveEIFModelPathDoesNotShadowCatalogWithE5(t *testing.T) {
	t.Setenv("GLEANN_CONFIG_DIR", t.TempDir())
	bilge, ok := modelcatalog.Find("bilge-embedding-1b-nanoquant")
	if !ok {
		t.Fatal("bilge-embedding-1b-nanoquant not in the catalogue")
	}
	modelsDir := filepath.Dir(bilge.Path())
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	e5Path := filepath.Join(modelsDir, "multilingual-e5-small-q8_0.gguf")
	if err := os.WriteFile(e5Path, []byte("e5"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bilge.Path(), []byte("bilge"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Requesting Bilge by catalog ID must resolve to Bilge, never silently fall back to e5.
	got, err := resolveEIFModelPath("bilge-embedding-1b-nanoquant")
	if err != nil {
		t.Fatalf("resolveEIFModelPath(bilge): %v", err)
	}
	if got != bilge.Path() {
		t.Fatalf("resolveEIFModelPath(bilge) = %q, want %q", got, bilge.Path())
	}

	// Requesting an unknown model must return an error, never silently load e5.
	if got, err := resolveEIFModelPath("nonexistent-model"); err == nil {
		t.Fatalf("resolveEIFModelPath(nonexistent) succeeded with %q, want error", got)
	}

	// Empty model name still falls back to the default e5 file when present.
	gotDefault, err := resolveEIFModelPath("")
	if err != nil {
		t.Fatalf("resolveEIFModelPath(\"\"): %v", err)
	}
	if gotDefault != e5Path {
		t.Fatalf("resolveEIFModelPath(\"\") = %q, want %q", gotDefault, e5Path)
	}
}
