package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestDefaultIndex(t *testing.T) {
	t.Setenv("GLEANN_INDEX", "")
	root := t.TempDir()
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "app", "lib")
	other := filepath.Join(root, "other")
	for _, d := range []string{lib, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	idx := func(name, dir string) gleann.IndexMeta { return gleann.IndexMeta{Name: name, SourceDir: dir} }
	all := []gleann.IndexMeta{idx("app", app), idx("lib", lib), idx("x", other), idx("x2", other)}
	for _, tc := range []struct {
		cwd     string
		indexes []gleann.IndexMeta
		want    string
	}{
		{app, all, "app"},
		{lib, all, "lib"},
		{root, all, ""},  // above every index
		{other, all, ""}, // two indexes of one directory
		{root, all[:1], "app"},
		{root, nil, ""},
	} {
		t.Chdir(tc.cwd)
		if got := defaultIndex(tc.indexes); got != tc.want {
			t.Errorf("in %s with %d indexes: %q, want %q", tc.cwd, len(tc.indexes), got, tc.want)
		}
	}
	t.Setenv("GLEANN_INDEX", "named")
	if got := defaultIndex(all); got != "named" {
		t.Errorf("GLEANN_INDEX: %q", got)
	}
}
