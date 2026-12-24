package tui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// GLEANN_CONFIG_DIR can name any directory; `uninstall --all` must delete only
// one that is gleann's.
func TestUninstallDataDir(t *testing.T) {
	mk := func(t *testing.T, dir string, files ...string) {
		t.Helper()
		for _, f := range append(files, ".") {
			p := filepath.Join(dir, f)
			if strings.HasSuffix(f, "/") || f == "." {
				if err := os.MkdirAll(p, 0o755); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	mk(t, home, "Documents/thesis.txt", "config.json")
	mk(t, filepath.Join(root, "project"), "config.json", "plugins/", "main.go")
	mk(t, filepath.Join(root, "other"), "lib/", "logs/")
	mk(t, filepath.Join(root, "own"), "config.json", "config.json.bak", "indexes/a/a.db", "vault/", "auth/admin.token")
	mk(t, filepath.Join(root, "empty"))
	mk(t, filepath.Join(home, ".gleann"), "config.json", "my-script.sh")
	if err := os.Symlink(home, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks: %v", err)
	}

	for _, tc := range []struct {
		env    string
		remove bool
	}{
		{"~", false},
		{home, false},
		{root, false},
		{string(filepath.Separator), false},
		{filepath.Join(root, "link"), false},
		{filepath.Join(root, "project"), false},
		{filepath.Join(root, "other"), false},
		{filepath.Join(root, "own"), true},
		{filepath.Join(root, "empty"), true},
		{"", true},
	} {
		t.Setenv("GLEANN_CONFIG_DIR", tc.env)
		dir := DataDir()
		err := CheckDataDir(dir)
		if tc.remove != (err == nil) {
			t.Errorf("CheckDataDir(%q) = %v, want removable %v", tc.env, err, tc.remove)
			continue // never delete what the check got wrong
		}
		if err != nil && !errors.Is(err, ErrNotDataDir) {
			t.Errorf("CheckDataDir(%q) = %v, want ErrNotDataDir", tc.env, err)
		}
		if !tc.remove && !strings.HasPrefix(dir, root) {
			continue // the file system root
		}
		captureStdout(t, func() { removeDataDir(dir) })
		if _, serr := os.Stat(dir); errors.Is(serr, fs.ErrNotExist) != tc.remove {
			t.Errorf("%q: after the removal: %v, want removed %v", tc.env, serr, tc.remove)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "Documents", "thesis.txt")); err != nil {
		t.Error("a file in the home directory is gone")
	}
}
