package gleann

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReconcilePassageManager_AbsoluteSourceNotOrphan(t *testing.T) {
	dir := t.TempDir()
	absFile := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(absFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	ps := testPassageStore(filepath.Join(t.TempDir(), "idx"))
	defer ps.Close()
	if _, err := ps.Add([]Item{{
		Text:     "hello world",
		Metadata: map[string]any{"source": absFile},
	}}); err != nil {
		t.Fatal(err)
	}

	orphans, total := ReconcilePassageManager(ps, filepath.Join(t.TempDir(), "other-root"))
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
	if len(orphans) != 0 {
		t.Fatalf("absolute existing file falsely flagged as orphan: %v", orphans)
	}

	missing := filepath.Join(dir, "deleted.txt")
	if _, err := ps.Add([]Item{{
		Text:     "gone",
		Metadata: map[string]any{"source": missing},
	}}); err != nil {
		t.Fatal(err)
	}
	orphans, total = ReconcilePassageManager(ps, filepath.Join(t.TempDir(), "other-root"))
	if total != 2 || len(orphans) != 1 || orphans[0] != missing {
		t.Fatalf("orphans = %v (total=%d), want [%s]", orphans, total, missing)
	}
}
