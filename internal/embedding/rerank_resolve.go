package embedding

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ResolveRerankModelPath (all builds, so `gleann doctor` can use it) finds a reranker GGUF: a path, or a file in
// ~/.gleann/models named model, model.gguf, or model-<quant>.gguf (Q8_0 is
// preferred), or a catalog id such as "ms-marco-minilm-l6". Unlike the embedding resolver it never falls back to another
// model: an embedding model loaded as a reranker would give meaningless scores.
func ResolveRerankModelPath(model string) (string, error) {
	if model == "" {
		model = gleann.DefaultEIFRerankModel
	}
	if fi, err := os.Stat(model); err == nil && !fi.IsDir() {
		return model, nil
	}
	dir := modelcatalog.Dir()
	base := filepath.Base(model)
	for _, c := range []string{base, base + ".gguf"} {
		if fi, err := os.Stat(filepath.Join(dir, c)); err == nil && !fi.IsDir() {
			return filepath.Join(dir, c), nil
		}
	}
	// A catalog id or file name (gleann models download <id>).
	if e, ok := modelcatalog.Find(model); ok && e.Kind == modelcatalog.Reranker {
		if e.Installed() {
			return e.Path(), nil
		}
		return "", fmt.Errorf("reranker model %q is not downloaded (run: gleann models download %s)", model, e.ID)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, base+"[-_.]*.gguf"))
	if len(matches) > 0 {
		// Q8_0 first (the type bitllm.c validates rerankers with), then by name.
		sort.SliceStable(matches, func(i, j int) bool {
			qi := strings.Contains(strings.ToLower(matches[i]), "q8_0")
			qj := strings.Contains(strings.ToLower(matches[j]), "q8_0")
			if qi != qj {
				return qi
			}
			return matches[i] < matches[j]
		})
		return matches[0], nil
	}
	return "", fmt.Errorf("reranker model %q not found (give a path, or put a Q8_0 GGUF such as %s-Q8_0.gguf in %s)", model, base, dir)
}
