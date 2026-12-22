package gleann

import (
	"os"
	"path/filepath"
	"testing"
)

// The old graph directory of an index "app" is <IndexDir>/app_graph, which is
// also where an index called "app_graph" lives.
func TestIndexNamedLikeAnOldGraphIsNotALeftover(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, "app_graph")
	if err := os.MkdirAll(idx, 0o755); err != nil {
		t.Fatal(err)
	}
	// Without index files it is an old graph directory, as before.
	if !HadOldCodeGraph(dir, "app") || len(MigrationLeftovers(dir, "app")) != 1 ||
		DetectStoreFormat(filepath.Join(dir, "app", "app")) != StoreOld {
		t.Error("a plain app_graph directory must still count as the old graph of app")
	}
	if err := os.WriteFile(filepath.Join(idx, "app_graph.meta.json"), []byte(`{"name":"app_graph"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if HadOldCodeGraph(dir, "app") {
		t.Error("HadOldCodeGraph takes the index app_graph for the graph of app")
	}
	if l := MigrationLeftovers(dir, "app"); len(l) != 0 {
		t.Errorf("MigrationLeftovers = %v: --cleanup would delete another index", l)
	}
	if f := DetectStoreFormat(filepath.Join(dir, "app", "app")); f != StoreNone {
		t.Errorf("DetectStoreFormat = %v, want StoreNone: app does not exist", f)
	}
}
