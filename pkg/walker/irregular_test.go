//go:build !windows

package walker

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// Opening a named pipe blocks until someone writes to it, so a walk that
// returns one hangs the build.
func TestWalkSkipsPipes(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.txt"), 0o644); err != nil {
		t.Skipf("cannot create a named pipe: %v", err)
	}
	for _, l := range [][2]string{{"pipe.txt", "to-pipe.txt"}, {"a.txt", "to-a.txt"}} {
		if err := os.Symlink(l[0], filepath.Join(dir, l[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := Walk(dir, Options{FollowSymlinks: true}, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			got = append(got, filepath.Base(path))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"a.txt", "to-a.txt"}; !slices.Equal(got, want) {
		t.Errorf("Walk returned %v, want %v", got, want)
	}
}
