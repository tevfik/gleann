package doccheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestBenchTaskFilesExist keeps the answers of the retrieval benchmark on
// files of the repository: a renamed file would count as a miss for ever.
func TestBenchTaskFilesExist(t *testing.T) {
	root := repoRoot(t)
	files, err := filepath.Glob(filepath.Join(root, "bench", "tasks", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no task files: %v", err)
	}
	for _, f := range files {
		var tasks []struct {
			ID        string   `json:"id"`
			GoldFiles []string `json:"gold_files"`
		}
		if err := json.Unmarshal([]byte(readFile(t, f)), &tasks); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
		for _, task := range tasks {
			for _, gold := range task.GoldFiles {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(gold))); err != nil {
					t.Errorf("%s: the answer of %s is %s, which does not exist", filepath.Base(f), task.ID, gold)
				}
			}
		}
	}
}
