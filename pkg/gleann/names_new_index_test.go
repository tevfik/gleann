package gleann

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A new index gets only a name that the server accepts too; an index of an
// older version keeps its name.
func TestCheckNewIndexNameFollowsValidateName(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"My Notes", "fatura-İç", "-x", "a/b", ""} {
		if err := CheckNewIndexName(dir, name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("CheckNewIndexName(%q) = %v, want ErrInvalidName", name, err)
		}
	}
	for _, name := range []string{"notes", "a-b_c.1"} {
		if err := CheckNewIndexName(dir, name); err != nil {
			t.Errorf("CheckNewIndexName(%q) = %v", name, err)
		}
	}
	old := filepath.Join(dir, "My Notes")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "My Notes.meta.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckNewIndexName(dir, "My Notes"); err != nil {
		t.Errorf("an existing index is refused: %v", err)
	}
}
