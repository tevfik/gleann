package indexing

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A build with a mode records it, a sync without one keeps to it (also when it
// has to rebuild the index), and a build of everything clears it.
func TestBuildModeIsRecordedAndUsedBySync(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.go"), "package a\n\nfunc A() {}\n")
	build := func(mode Mode) {
		t.Helper()
		o := env.options(nil)
		o.Mode = mode
		if _, err := Build(context.Background(), BuildOptions{Options: o, Name: "m", DocsDir: docs}); err != nil {
			t.Fatalf("build %q: %v", mode, err)
		}
	}
	recorded := func() string {
		t.Helper()
		m, err := gleann.GetIndexMeta(env.cfg.IndexDir, "m")
		if err != nil {
			t.Fatal(err)
		}
		return m.Mode
	}
	build(ModeCode)
	if got := recorded(); got != "code" {
		t.Fatalf("mode = %q, want code", got)
	}
	writeFile(t, filepath.Join(docs, "t.csv"), "name,value\nquokka,7\n")
	if err := os.Remove(filepath.Join(env.cfg.IndexDir, "m", "m.db")); err != nil {
		t.Fatal(err) // forces the full rebuild
	}
	res, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "m"})
	if err != nil || !res.FullRebuild {
		t.Fatalf("sync: %+v, %v", res, err)
	}
	list, err := gleann.ListStoredPassages(context.Background(), env.cfg.IndexDir, "m", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if p.Source == "t.csv" {
			t.Error("a sync of a code index took in a document")
		}
	}
	if got := recorded(); got != "code" {
		t.Errorf("mode after the rebuild = %q, want code", got)
	}
	build(ModeAll)
	if got := recorded(); got != "" {
		t.Errorf("mode after a full build = %q, want none", got)
	}
}
