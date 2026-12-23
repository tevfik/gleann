package walker

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Options configures the directory walking behavior.
type Options struct {
	// IncludeSubmodules controls whether Git submodules declared in .gitmodules are traversed.
	// Default is false (submodules skipped).
	IncludeSubmodules bool

	// ExtraIgnores specifies additional gitignore-style patterns to ignore.
	ExtraIgnores []string

	// FollowSymlinks specifies whether symlinked files are followed.
	// Dangling symlinks or symlinks to directories are always skipped, and
	// symlinks to files outside the root are skipped unless
	// FollowExternalSymlinks reports true.
	FollowSymlinks bool

	// OnExternalSymlink, when set, is called for every symlinked file that is
	// skipped only because its target lies outside the root. Ignored files are
	// not reported.
	OnExternalSymlink func(path string)
}

// ExternalSymlinksEnv is the opt-in that lets a walk follow symlinked files
// whose target lies outside the walked directory.
const ExternalSymlinksEnv = "GLEANN_FOLLOW_EXTERNAL_SYMLINKS"

// FollowExternalSymlinks reports whether the user opted in to following
// symlinked files that leave the walked directory. The default is false: a
// link in a checked-out repository could otherwise pull in any readable file
// of the machine.
func FollowExternalSymlinks() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(ExternalSymlinksEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// IsExternalSymlink reports whether path is, or is reached through, a symlink
// that takes it from inside root to a target outside root. A path that is not
// lexically below root is not a link out of it and reports false.
func IsExternalSymlink(root, path string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil || !within(absRoot, absPath) {
		return false
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return false
	}
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return false
	}
	return !within(realRoot, realPath)
}

// within reports whether path is root or lies below it. Both must be absolute.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Walk traverses the directory tree rooted at root using common ignore rules:
// - Default ignored directories (.git, node_modules, vendor, build, dist, .venv, etc.)
// - Submodules in .gitmodules (skipped by default unless opts.IncludeSubmodules is true)
// - Root .git/info/exclude
// - Nested .gitignore and .gleannignore files discovered during traversal
// - Extra ignore patterns passed in opts.ExtraIgnores
func Walk(root string, opts Options, walkFn func(path string, d fs.DirEntry, err error) error) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		realRoot = absRoot
	}
	realRoot = filepath.Clean(realRoot)

	followExternal := FollowExternalSymlinks()

	matcher := NewMatcher(absRoot, opts.IncludeSubmodules, opts.ExtraIgnores)

	// WalkDir does not enter a root that is a symlink: walk its target and
	// report the paths under the name that was asked for.
	walkRoot := absRoot
	if fi, err := os.Lstat(absRoot); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		walkRoot = realRoot
	}

	return filepath.WalkDir(walkRoot, func(path string, d fs.DirEntry, err error) error {
		if walkRoot != absRoot {
			if rel, relErr := filepath.Rel(walkRoot, path); relErr == nil {
				path = filepath.Join(absRoot, rel)
			}
		}
		if err != nil {
			return walkFn(path, d, err)
		}

		relPath, relErr := filepath.Rel(absRoot, path)
		if relErr != nil {
			return relErr
		}

		if d.IsDir() {
			if path != absRoot {
				// Check if this directory should be skipped
				if matcher.ShouldIgnore(relPath, true) {
					return filepath.SkipDir
				}
				// Load any nested ignore files found in this directory
				matcher.LoadDirIgnores(path)
			}
			return nil
		}

		// Opening a named pipe waits for a writer, possibly forever; sockets
		// and devices have no content to index either.
		if t := d.Type(); t&os.ModeSymlink == 0 && !t.IsRegular() {
			return nil
		}

		// Handle symlinks
		if d.Type()&os.ModeSymlink != 0 {
			if !opts.FollowSymlinks {
				return nil
			}
			target, statErr := os.Stat(path)
			if statErr != nil || !target.Mode().IsRegular() {
				return nil // Skip dangling symlinks and links to directories, pipes and devices
			}
			realTarget, evalErr := filepath.EvalSymlinks(path)
			if evalErr != nil {
				return nil
			}
			if !followExternal && !within(realRoot, realTarget) {
				// Skip symlinks pointing outside root
				if opts.OnExternalSymlink != nil && !matcher.ShouldIgnore(relPath, false) {
					opts.OnExternalSymlink(path)
				}
				return nil
			}
		}

		// Check if file should be ignored
		if matcher.ShouldIgnore(relPath, false) {
			return nil
		}

		return walkFn(path, d, nil)
	})
}

// CollectFiles walks root and returns all non-ignored file paths that satisfy the optional filter.
func CollectFiles(root string, opts Options, filter func(path string, d fs.DirEntry) bool) ([]string, error) {
	var files []string
	err := Walk(root, opts, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if filter != nil && !filter(path, d) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	return files, err
}
