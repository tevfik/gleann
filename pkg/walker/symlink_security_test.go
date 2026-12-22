package walker

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestWalk_FollowSymlinksBlocksEscapeOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	writeFile(t, filepath.Join(root, "inside.txt"), "safe inside\n")
	secretPath := filepath.Join(outside, "secret.txt")
	writeFile(t, secretPath, "top secret\n")

	if err := os.Symlink(filepath.Join(root, "inside.txt"), filepath.Join(root, "link_in.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(secretPath, filepath.Join(root, "link_out.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	files, err := CollectFiles(root, Options{FollowSymlinks: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var rel []string
	for _, f := range files {
		r, _ := filepath.Rel(root, f)
		rel = append(rel, filepath.ToSlash(r))
	}
	sort.Strings(rel)

	got := strings.Join(rel, ",")
	if got != "inside.txt,link_in.txt" {
		t.Fatalf("CollectFiles(FollowSymlinks=true) = %q, want %q", got, "inside.txt,link_in.txt")
	}
}

func TestWalk_ExternalSymlinkReportAndOptIn(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "shared.txt")
	writeFile(t, target, "shared\n")
	writeFile(t, filepath.Join(root, ".gitignore"), "ignored.txt\n")
	link := filepath.Join(root, "shared.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(root, "ignored.txt")); err != nil {
		t.Fatal(err)
	}

	collect := func() (files, skipped []string) {
		t.Helper()
		files, err := CollectFiles(root, Options{
			FollowSymlinks:    true,
			OnExternalSymlink: func(p string) { skipped = append(skipped, filepath.Base(p)) },
		}, func(p string, _ os.DirEntry) bool { return filepath.Ext(p) == ".txt" })
		if err != nil {
			t.Fatal(err)
		}
		return files, skipped
	}

	t.Setenv(ExternalSymlinksEnv, "")
	files, skipped := collect()
	if len(files) != 0 || strings.Join(skipped, ",") != "shared.txt" {
		t.Fatalf("default: files %v, skipped %v; want none and [shared.txt]", files, skipped)
	}

	t.Setenv(ExternalSymlinksEnv, "1")
	files, skipped = collect()
	if len(files) != 1 || filepath.Base(files[0]) != "shared.txt" || len(skipped) != 0 {
		t.Fatalf("opt-in: files %v, skipped %v; want [shared.txt] and none", files, skipped)
	}
}

func TestIsExternalSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "a.txt")
	writeFile(t, target, "a\n")
	inside := filepath.Join(root, "in.txt")
	writeFile(t, inside, "in\n")
	if err := os.Symlink(target, filepath.Join(root, "out.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, filepath.Join(root, "in_link.txt")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		inside:                              false,
		filepath.Join(root, "in_link.txt"):  false,
		filepath.Join(root, "out.txt"):      true,
		filepath.Join(root, "dir", "a.txt"): true,
		target:                              false, // named directly, not a link out of root
	} {
		if got := IsExternalSymlink(root, path); got != want {
			t.Errorf("IsExternalSymlink(%s) = %v, want %v", path, got, want)
		}
	}
}
