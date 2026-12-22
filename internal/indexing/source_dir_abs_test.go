package indexing

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// The source directory is recorded as an absolute path, so that a later sync
// or watch does not depend on where it is started. An index that recorded a
// relative one is still synced from its directory, and repaired by that.
func TestBuildRecordsAnAbsoluteSourceDir(t *testing.T) {
	env := newEnv(t)
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(work, "docs", "a.md"), "# A\n\nText.\n")
	t.Chdir(work)
	// What the system calls the directory (macOS: /var is a symlink).
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cwd, "docs")
	check := func(step string) {
		t.Helper()
		m, err := gleann.GetIndexMeta(env.cfg.IndexDir, "r")
		if err != nil {
			t.Fatal(err)
		}
		if m.SourceDir != want {
			t.Errorf("%s: source_dir = %q, want %q", step, m.SourceDir, want)
		}
	}
	ctx := context.Background()
	if _, err := Build(ctx, BuildOptions{Options: env.options(nil), Name: "r", DocsDir: "docs"}); err != nil {
		t.Fatal(err)
	}
	check("build")
	if _, err := RebuildIndex(ctx, "r", "docs", env.options(nil)); err != nil {
		t.Fatal(err)
	}
	check("rebuild")

	if err := gleann.UpdateIndexMeta(env.cfg.IndexDir, "r", func(m *gleann.IndexMeta) { m.SourceDir = "docs" }); err != nil {
		t.Fatal(err)
	}
	writeFile(t, "docs/b.md", "# B\n\nMore.\n")
	res, err := Sync(ctx, SyncOptions{Options: env.options(nil), Name: "r"})
	if err != nil || len(res.Changed) != 1 {
		t.Fatalf("sync of an index with a relative source_dir: %+v, %v", res, err)
	}
	check("sync")

	t.Chdir(t.TempDir())
	if res, err := Sync(ctx, SyncOptions{Options: env.options(nil), Name: "r"}); err != nil || !res.UpToDate {
		t.Errorf("sync from another directory: %+v, %v", res, err)
	}
}
