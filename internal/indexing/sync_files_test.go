package indexing

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func lexicalIndex(t *testing.T, files map[string]string) (docs string, sync func(dir string, names ...string) (string, error), passages func() []string) {
	t.Helper()
	env := newEnv(t)
	docs = filepath.Join(t.TempDir(), "docs")
	for name, text := range files {
		writeFile(t, filepath.Join(docs, filepath.FromSlash(name)), text)
	}
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "s", DocsDir: docs, InstantOnly: true}); err != nil {
		t.Fatal(err)
	}
	sync = func(dir string, names ...string) (string, error) {
		var out bytes.Buffer
		_, err := Sync(context.Background(), SyncOptions{Options: env.options(&out), Name: "s", DocsDir: dir, Files: names})
		return out.String(), err
	}
	return docs, sync, func() []string { return passagesOf(t, env.cfg, "s") }
}

// linkTo returns a symlink to dir under another name.
func linkTo(t *testing.T, dir string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	return link
}

// A file named several times, or in several spellings, is stored once.
func TestSyncFilesNamedTwice(t *testing.T) {
	docs, sync, passages := lexicalIndex(t, map[string]string{"a.md": "# A\n\nquokka\n", "sub/b.md": "# B\n\nzebra\n"})
	before := passages()
	names := []string{"a.md", "a.md", "./a.md", "sub/../a.md", filepath.Join(docs, "a.md")}
	if _, err := sync(docs, names...); err != nil {
		t.Fatal(err)
	}
	if got := passages(); !slices.Equal(got, before) {
		t.Errorf("passages after naming one file %d times: %q", len(names), got)
	}
}

func TestSyncFilesThroughASymlink(t *testing.T) {
	docs, sync, passages := lexicalIndex(t, map[string]string{"a.md": "# A\n\nquokka\n"})
	link := linkTo(t, docs)
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\nwombat\n")
	if _, err := sync(docs, filepath.Join(link, "a.md"), "a.md"); err != nil {
		t.Fatal(err)
	}
	if got := passages(); len(got) != 1 || !strings.HasPrefix(got[0], "a.md\n") || !strings.Contains(got[0], "wombat") {
		t.Errorf("passages: %q", got)
	}
}

func TestSyncFilesTakesADirectory(t *testing.T) {
	docs, sync, passages := lexicalIndex(t, map[string]string{"a.md": "# A\n\nquokka\n", "sub/b.md": "# B\n\nzebra\n", "sub/gone.md": "# G\n\ngone\n"})
	writeFile(t, filepath.Join(docs, "sub", "b.md"), "# B\n\nwombat\n")
	writeFile(t, filepath.Join(docs, "sub", "deep", "c.md"), "# C\n\nnew\n")
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\nnot asked for\n")
	if err := os.Remove(filepath.Join(docs, "sub", "gone.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := sync(docs, "sub"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(passages(), "\n")
	for text, want := range map[string]bool{"wombat": true, "sub/deep/c.md": true, "quokka": true, "zebra": false, "gone": false, "not asked for": false} {
		if strings.Contains(all, text) != want {
			t.Errorf("%q in the index: %v, want %v", text, !want, want)
		}
	}
}

func TestSyncFilesThatCannotBeMeant(t *testing.T) {
	docs, sync, passages := lexicalIndex(t, map[string]string{"a.md": "# A\n\nquokka\n"})
	before := passages()
	other := filepath.Join(t.TempDir(), "o.md")
	writeFile(t, other, "elsewhere\n")
	if _, err := sync(docs, other); err == nil || !strings.Contains(err.Error(), "not in the source directory") {
		t.Errorf("a file of another directory: %v", err)
	}
	if out, err := sync(docs, other, "a.md"); err != nil || !strings.Contains(out, "left out") {
		t.Errorf("next to a good one: %v\n%s", err, out)
	}
	if out, err := sync(docs, "docs/a.md"); err != nil || !strings.Contains(out, "neither on disk nor in the index") {
		t.Errorf("a misspelt path: %v\n%s", err, out)
	}
	if got := passages(); !slices.Equal(got, before) {
		t.Errorf("passages: %q", got)
	}
}

// A source directory that is a symlink is read like its target.
func TestSourceDirectoryIsASymlink(t *testing.T) {
	docs, sync, passages := lexicalIndex(t, map[string]string{"a.md": "# A\n\nquokka\n"})
	link := linkTo(t, docs)
	if out, err := sync(link); err != nil || !strings.Contains(out, "up to date") {
		t.Errorf("nothing changed: %v\n%s", err, out)
	}
	writeFile(t, filepath.Join(docs, "new.md"), "# New\n\nwombat\n")
	if _, err := sync(link); err != nil {
		t.Fatal(err)
	}
	if got := passages(); len(got) != 2 {
		t.Errorf("passages: %q", got)
	}
	env := newEnv(t)
	res, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "l", DocsDir: link, InstantOnly: true})
	if err != nil || res.Chunks != 2 {
		t.Errorf("build: %+v, %v", res, err)
	}
}
