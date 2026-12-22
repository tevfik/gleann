package embedding

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/pkg/configpath"
)

// catalogEmbeddingPath maps a catalogue id or file name of an embedding model
// (gleann models download <id>) to its file in the models directory, when the
// file is there. The catalogue file name need not match the id ("embeddinggemma-2"
// is stored as embeddinggemma-2-Q8_0.gguf), which the eif name guesses cannot know.
func catalogEmbeddingPath(model string) (string, bool) {
	e, ok := modelcatalog.Find(model)
	if !ok || e.Kind != modelcatalog.Embedding {
		return "", false
	}
	if fi, err := os.Stat(e.Path()); err == nil && !fi.IsDir() {
		return e.Path(), true
	}
	return "", false
}

// ResolveEIFModelPath returns the file the in-process engine loads for the
// configured embedding model.
func ResolveEIFModelPath(model string) (string, error) {
	modelsDir := configpath.ModelsDir()

	if model != "" {
		// 1. Direct path check.
		if fi, err := os.Stat(model); err == nil && !fi.IsDir() {
			return model, nil
		}

		// 2. Check ~/.gleann/models/ (or $GLEANN_CONFIG_DIR/models) for files
		// matching the requested model name.
		base := filepath.Base(model)
		candidates := []string{
			filepath.Join(modelsDir, model),
			filepath.Join(modelsDir, base),
			filepath.Join(modelsDir, model+".gguf"),
			filepath.Join(modelsDir, base+".gguf"),
			filepath.Join(modelsDir, model+"-q8_0.gguf"),
			filepath.Join(modelsDir, base+"-q8_0.gguf"),
			filepath.Join(modelsDir, model+"_q8_0.gguf"),
			filepath.Join(modelsDir, base+"_q8_0.gguf"),
			filepath.Join(modelsDir, model+".eifm"),
			filepath.Join(modelsDir, base+".eifm"),
			filepath.Join(modelsDir, model+"_bert.eifm"),
			filepath.Join(modelsDir, base+"_bert.eifm"),
		}
		for _, c := range candidates {
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
				return c, nil
			}
		}

		// 2b. A catalogue id or file name whose file is not named after the id
		// (e.g. "bilge-embedding-1b-nanoquant" -> Bilge-embedding-1B-NanoQuant-1bit.gguf).
		if p, ok := catalogEmbeddingPath(model); ok {
			return p, nil
		}

		return "", fmt.Errorf("EIF model not found for %q (checked direct path and %s)", model, modelsDir)
	}

	// 3. Only when no model name was requested, fall back to well-known defaults.
	defaults := []string{
		filepath.Join(modelsDir, "minilm.gguf"),
		filepath.Join(modelsDir, "minilm_bert.eifm"),
		filepath.Join(modelsDir, "multilingual-e5-small-q8_0.gguf"),
	}
	for _, c := range defaults {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, nil
		}
	}

	return "", fmt.Errorf("EIF model not found (no default model in %s)", modelsDir)
}
