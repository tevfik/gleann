package gleann

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/pkg/configpath"
)

// ResolveEIFLLMPath returns the file the in-process engine loads for the
// configured LLM: a path, a file in the models directory (with or without
// .gguf), a catalogue id, or a name without its quantisation suffix.
func ResolveEIFLLMPath(model string) (string, error) {
	explicit := model != ""
	if !explicit {
		model = "qwen2.5-coder-1.5b-instruct-q4_k_m.gguf"
	}

	// 1. Direct path check
	if _, err := os.Stat(model); err == nil {
		return model, nil
	}

	// 2. Check ~/.gleann/models/ (or $GLEANN_CONFIG_DIR/models)
	modelsDir := configpath.ModelsDir()
	base := filepath.Base(model)
	candidates := []string{
		filepath.Join(modelsDir, model),
		filepath.Join(modelsDir, base),
		filepath.Join(modelsDir, model+".gguf"),
		filepath.Join(modelsDir, base+".gguf"),
	}
	if !explicit {
		candidates = append(candidates, filepath.Join(modelsDir, "qwen2.5-coder-1.5b-instruct-q4_k_m.gguf"))
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}

	// 3. A catalogue id, or the name without its quantisation: the setup screens
	// and the documentation write "llama-3.2-1b-instruct" for
	// Llama-3.2-1B-Instruct-Q4_K_M.gguf.
	if p, ok := modelcatalog.FindFile(model); ok {
		return p, nil
	}

	// Only fall back to arbitrary installed instruct/coder/qwen models when
	// the caller did not name an explicit model.
	if !explicit {
		entries, _ := os.ReadDir(modelsDir)
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
				name := strings.ToLower(e.Name())
				if strings.Contains(name, "coder") || strings.Contains(name, "instruct") || strings.Contains(name, "qwen") {
					return filepath.Join(modelsDir, e.Name()), nil
				}
			}
		}
	}

	return "", fmt.Errorf("eif LLM model not found for %q; provide a valid .gguf path", model)
}
