package gleann

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// MaxNameLength is the maximum length of an index or plugin name.
const MaxNameLength = 128

// ErrInvalidName is returned (wrapped) by ValidateName for unsafe names.
var ErrInvalidName = errors.New("invalid name")

// validNameRe allows ASCII letters, digits, '.', '_' and '-', and requires the
// first character to be alphanumeric (so names can never start with '-' and be
// parsed as a CLI flag, nor start with '.' and refer to hidden/parent dirs).
var validNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidateName checks that name is safe to use as an index or plugin name.
//
// Index and plugin names are joined into filesystem paths (indexDir/name,
// ~/.gleann/plugins/name) and passed as positional arguments to the gleann
// binary, so they must be a single, non-hidden path component that cannot be
// mistaken for a flag. ValidateName rejects:
//   - empty names and names longer than MaxNameLength
//   - "." and ".."
//   - names containing path separators or other characters outside
//     [A-Za-z0-9._-]
//   - names not starting with an ASCII letter or digit (e.g. "-x", ".hidden")
//
// External entry points (HTTP handlers, MCP tools) should call this before
// touching the filesystem.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: name is empty", ErrInvalidName)
	}
	if len(name) > MaxNameLength {
		return fmt.Errorf("%w: name exceeds %d characters", ErrInvalidName, MaxNameLength)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("%w: %q contains a path separator", ErrInvalidName, name)
	}
	if !validNameRe.MatchString(name) {
		return fmt.Errorf("%w: %q (allowed: letters, digits, '.', '_', '-'; must start with a letter or digit)", ErrInvalidName, name)
	}
	return nil
}

// companionSuffixes are the endings of the files and directories that gleann
// keeps, or kept, beside the directory of an index: its locks (.lock,
// .meta.lock, .rewrite.lock, .lex.lock), rollback copy, sync state and the
// companions of the old graph database. "_graph" is not among them: every use
// of that directory checks IsIndexDir, and such index names are common.
var companionSuffixes = []string{".lock", ".sync-bak", ".sync.json", "_graph.wal", "_graph.shadow", "_graph_file_hashes.db"}

// CheckNewIndexName refuses (ErrInvalidName) to create an index with a name
// that ValidateName does not accept, because the server, the web UI and the MCP
// tools could then neither search nor delete it, or with the name of a companion
// file of another index, whose builds or deletes would then fail. An index that
// exists keeps its name.
func CheckNewIndexName(indexDir, name string) error {
	if err := ValidateName(name); err != nil && (checkPathName(name) != nil || !IsIndexDir(indexDir, name)) {
		return err
	}
	for _, suffix := range companionSuffixes {
		if strings.HasSuffix(strings.ToLower(name), suffix) && !IsIndexDir(indexDir, name) {
			return fmt.Errorf("%w: %q: a new index may not end in %q, gleann uses that name for a file of index %q", ErrInvalidName, name, suffix, name[:len(name)-len(suffix)])
		}
	}
	return nil
}

// IsIndexDir reports whether <indexDir>/<name> holds the files of an index
// called name. Names such as "app_graph" and "app.sync-bak" are valid index
// names, and also those of the old graph directory and of the rollback copy of
// an index "app": code that removes or reads such a companion checks here
// first that it is not another index.
func IsIndexDir(indexDir, name string) bool {
	base := filepath.Join(indexDir, name, name)
	for _, ext := range []string{".meta.json", ".db"} {
		if _, err := os.Lstat(base + ext); err == nil {
			return true
		}
	}
	return false
}

// CheckIndexPathName refuses a name that would lead out of the index directory
// when it is joined into a path (see checkPathName). It accepts names that
// ValidateName does not, which older versions allowed.
func CheckIndexPathName(name string) error { return checkPathName(name) }

// checkPathName is the defensive check used inside pkg/gleann wherever a
// name is joined into a filesystem path. It is deliberately more lenient than
// ValidateName so that indexes created by older versions with unusual (but
// harmless) names such as spaces remain usable from the CLI, while still
// making directory traversal impossible.
func checkPathName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: name is empty", ErrInvalidName)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("%w: %q contains a path separator", ErrInvalidName, name)
	}
	return nil
}
