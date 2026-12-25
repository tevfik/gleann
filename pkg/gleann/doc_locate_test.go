package gleann

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two projects have a file of the same relative path: the one the user stands
// in decides, not the alphabet, and elsewhere the index has to be named.
func TestLocateDocument_SamePathInSeveralIndexes(t *testing.T) {
	root := t.TempDir()
	cfg := DefaultConfig()
	cfg.IndexDir = filepath.Join(root, "idx")
	for _, name := range []string{"aaa", "bbb"} {
		src := filepath.Join(root, name)
		for _, d := range []string{"docs", "sub"} {
			if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range []string{"docs/x.md", "docs/" + name + ".md"} {
			if err := os.WriteFile(filepath.Join(src, f), []byte("# "+name), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		b, err := NewBuilder(cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		b.SetSourceDir(src)
		items := []Item{{Text: name, Metadata: map[string]any{"source": "docs/x.md"}}, {Text: name, Metadata: map[string]any{"source": "docs/" + name + ".md"}}}
		if name == "aaa" { // on disk in bbb, but indexed in aaa only
			items = append(items, Item{Text: name, Metadata: map[string]any{"source": "docs/new.md"}})
		} else if err := os.WriteFile(filepath.Join(src, "docs", "new.md"), []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := b.BuildPassages(name, items); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ cwd, path, index, source string }{
		{"bbb", "docs/x.md", "bbb", "docs/x.md"},
		{"bbb/docs", "x.md", "bbb", "docs/x.md"},
		{"bbb/sub", "docs/x.md", "bbb", "docs/x.md"},
		{"bbb/sub", "docs/new.md", "bbb", "docs/new.md"},
		{"bbb/sub", "docs/aaa.md", "aaa", "docs/aaa.md"},
		{"bbb", "nosuch.md", "bbb", "nosuch.md"},
		{"aaa", filepath.Join(root, "bbb", "docs", "x.md"), "bbb", "docs/x.md"},
		{".", "docs/bbb.md", "bbb", "docs/bbb.md"},
	} {
		t.Chdir(filepath.Join(root, tc.cwd))
		idx, src, err := LocateDocument(cfg.IndexDir, "", tc.path)
		if err != nil || idx != tc.index || src != tc.source {
			t.Errorf("in %s: %s -> %q %q %v, want %q %q", tc.cwd, tc.path, idx, src, err, tc.index, tc.source)
		}
	}
	t.Chdir(root)
	if _, _, err := LocateDocument(cfg.IndexDir, "", "docs/x.md"); err == nil || !strings.Contains(err.Error(), "aaa, bbb") {
		t.Errorf("ambiguous path: %v", err)
	}
	if idx, _, err := LocateDocument(cfg.IndexDir, "bbb", "docs/x.md"); err != nil || idx != "bbb" {
		t.Errorf("named index: %q %v", idx, err)
	}
}
