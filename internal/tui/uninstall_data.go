package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotDataDir is returned by CheckDataDir for a directory that uninstall must
// not delete.
var ErrNotDataDir = errors.New("not only gleann data")

// dataDirEntries are the names gleann gives to files and directories in its
// config directory. A name added elsewhere and missing here only makes
// `uninstall --all` refuse a custom GLEANN_CONFIG_DIR.
var dataDirEntries = map[string]bool{
	"auth": true, "bin": true, "cache": true, "chatsessions": true, "config.json": true, "conversations": true,
	"indexes": true, "lib": true, "logs": true, "memory": true, "models": true, "plugins": true, "plugins.json": true,
	"roles": true, "runtime": true, "screenshots": true, "server.lock": true, "server.log": true, "server.pid": true, "sound.json": true, "vault": true,
}

// DataDir returns the directory `gleann uninstall --all` deletes: the resolved
// config directory (GLEANN_CONFIG_DIR, else ~/.gleann).
func DataDir() string { return gleannConfigDir() }

// CheckDataDir reports whether dir may be deleted with all its content. The
// default ~/.gleann belongs to gleann. GLEANN_CONFIG_DIR can name any directory
// (`~`, a project), so there one entry that gleann did not write is enough to
// refuse, and so are a directory without a trace of gleann and one that contains
// the home directory. A directory that does not exist is an fs.ErrNotExist.
func CheckDataDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory: %w", dir, ErrNotDataDir)
	}
	home, herr := os.UserHomeDir()
	if herr != nil || home == "" {
		return fmt.Errorf("the home directory is unknown, so %s cannot be checked: %w", dir, ErrNotDataDir)
	}
	// Compared as files, so that a symlink or another spelling does not hide
	// the home directory. The walk up ends at the file system root.
	for p := resolvedPath(home); ; p = filepath.Dir(p) {
		if pi, err := os.Stat(p); err == nil && os.SameFile(fi, pi) {
			return fmt.Errorf("%s contains your home directory: %w", dir, ErrNotDataDir)
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	if di, err := os.Stat(filepath.Join(home, ".gleann")); err == nil && os.SameFile(fi, di) {
		return nil
	}

	entries, err := os.ReadDir(abs)
	if err != nil {
		return err
	}
	var foreign []string
	own := false
	for _, e := range entries {
		n := e.Name()
		// config.json.lock, plugins.json.bak and the like
		if dataDirEntries[n] || strings.HasPrefix(n, "config.json.") || strings.HasPrefix(n, "plugins.json.") {
			own = own || n == "config.json" || n == "plugins.json" || n == "indexes" || n == "vault"
			continue
		}
		foreign = append(foreign, n)
	}
	switch {
	case len(foreign) > 0:
		if len(foreign) > 5 {
			foreign = append(foreign[:5], "...")
		}
		return fmt.Errorf("%s also holds files gleann did not write (%s): %w", dir, strings.Join(foreign, ", "), ErrNotDataDir)
	case !own && len(entries) > 0:
		return fmt.Errorf("%s holds no gleann configuration or index: %w", dir, ErrNotDataDir)
	}
	return nil
}

// resolvedPath is the absolute path without symlinks, or path itself when it
// cannot be resolved.
func resolvedPath(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	if p, err := filepath.Abs(path); err == nil {
		path = p
	}
	return path
}

// removeDataDir deletes the config directory with everything in it, or says why
// it does not.
func removeDataDir(dir string) {
	err := CheckDataDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fmt.Println("  (no data directory found)")
		return
	case err != nil:
		fmt.Fprintf(os.Stderr, "  ✗ Data not removed: %v\n", err)
		fmt.Fprintf(os.Stderr, "    Delete what you do not need in %s by hand.\n", dir)
		return
	}
	fmt.Printf("🗑  Removing all data in %s...\n", dir)
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "  ✗ Failed to remove %s: %v\n", dir, err)
		return
	}
	fmt.Printf("  ✓ Removed %s\n", dir)
}
