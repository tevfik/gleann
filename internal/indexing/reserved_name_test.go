package indexing

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// Build and RebuildIndex (watch mode) refuse to create an index with the name
// of a companion file of another index; one that exists, or that the caller
// has just removed to build it again, may keep its name.
func TestReservedNamesAreRefusedForNewIndexesOnly(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\nText.\n")
	ctx := context.Background()
	const name = "app.sync-bak"
	opts := BuildOptions{Options: env.options(nil), Name: name, DocsDir: docs}

	if _, err := Build(ctx, opts); !errors.Is(err, gleann.ErrInvalidName) {
		t.Errorf("build: %v, want ErrInvalidName", err)
	}
	if _, err := RebuildIndex(ctx, name, docs, env.options(nil)); !errors.Is(err, gleann.ErrInvalidName) {
		t.Errorf("rebuild: %v, want ErrInvalidName", err)
	}
	if left, _ := os.ReadDir(env.cfg.IndexDir); len(left) != 0 {
		t.Errorf("refused builds left %v", left)
	}

	again := opts
	again.ReplacesIndex = true
	if _, err := Build(ctx, again); err != nil {
		t.Errorf("build of a removed index: %v", err)
	}
	if _, err := Build(ctx, opts); err != nil {
		t.Errorf("build of an existing index: %v", err)
	}
	if _, err := RebuildIndex(ctx, name, docs, env.options(nil)); err != nil {
		t.Errorf("rebuild of an existing index: %v", err)
	}
}
