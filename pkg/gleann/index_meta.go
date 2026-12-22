package gleann

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/metafault"
	"github.com/tevfik/gleann/internal/store"
)

// ListIndexes returns all available indexes in the configured directory.
func ListIndexes(indexDir string) ([]IndexMeta, error) {
	entries, err := os.ReadDir(indexDir)
	if err != nil {
		if os.IsNotExist(err) {
			// Windows reports reading a regular file as a directory as "path
			// not found", which IsNotExist accepts: tell that apart from an
			// index directory that does not exist yet.
			if fi, statErr := os.Stat(indexDir); statErr == nil && !fi.IsDir() {
				return nil, fmt.Errorf("read index directory: %s is not a directory", indexDir)
			}
			return nil, nil
		}
		return nil, fmt.Errorf("read index directory: %w", err)
	}

	var indexes []IndexMeta
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		metaPath := filepath.Join(indexDir, entry.Name(), entry.Name()+".meta.json")
		data, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var meta IndexMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			continue
		}
		indexes = append(indexes, meta)
	}

	return indexes, nil
}

// GetIndexMeta reads the metadata for a specific index.
func GetIndexMeta(indexDir, name string) (*IndexMeta, error) {
	if err := checkPathName(name); err != nil {
		return nil, err
	}
	metaPath := filepath.Join(indexDir, name, name+".meta.json")
	data, err := fsretry.ReadFile(metaPath)
	if err != nil {
		return nil, fmt.Errorf("read index metadata: %w", err)
	}
	var meta IndexMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("unmarshal index metadata: %w", err)
	}
	return &meta, nil
}

// metaLocks serialises read-modify-write cycles of one index's metadata file
// within the process (keyed by the file path).
var metaLocks sync.Map // string -> *sync.Mutex

// canonicalLockKey names a metadata file the same way however the index
// directory is spelled (relative, absolute, through a symlink). The file's
// directory is resolved, not the file, which always exists for a valid update.
func canonicalLockKey(metaPath string) string {
	dir, base := filepath.Split(metaPath)
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return filepath.Join(dir, base)
}

// metaFileLockWait bounds how long a metadata update waits for another
// process (a CLI rebuild, a running server) to finish its own update of the
// same file; the critical section is a read and a rename, so it is short.
const metaFileLockWait = 5 * time.Second

// lockMeta takes the in-process lock of one metadata file and then a
// cross-process file lock <indexDir>/<name>.meta.lock (waiting up to
// metaFileLockWait), and returns the function that releases both. The lock
// file sits beside the index directory like the index lock, which a rebuild
// renames aside; it is not the index lock because that one fails fast and
// is held for a whole build.
func lockMeta(metaPath string) (unlock func(), err error) {
	mu, _ := metaLocks.LoadOrStore(canonicalLockKey(metaPath), &sync.Mutex{})
	m := mu.(*sync.Mutex)
	m.Lock()
	name := strings.TrimSuffix(filepath.Base(metaPath), ".meta.json")
	lockPath := filepath.Join(filepath.Dir(filepath.Dir(metaPath)), name+".meta.lock")
	fl, err := store.AcquireLockWait(lockPath, metaFileLockWait)
	if err != nil {
		m.Unlock()
		return nil, fmt.Errorf("locking metadata of index %q (another gleann process is updating it): %w", name, err)
	}
	return func() {
		_ = fl.Release()
		m.Unlock()
	}, nil
}

// MergeUserMeta sets the user-editable fields of dst (SourceDir, AutoWatch,
// Tags, Description, MCPExposed) after a rebuild, so an edit made while it ran
// is not undone. snapshot is what the rebuild started from (the values to carry
// over), baseline is what the file holds when nothing has edited it since (the
// snapshot itself, or the zero value when the rebuild wrote a fresh file), and
// current is the file now (nil if unreadable). A field of current that differs
// from the baseline was edited meanwhile and wins, even when it was set to its
// zero value; otherwise the snapshot's value is used. Nil arguments act as an
// empty IndexMeta.
func MergeUserMeta(dst, snapshot, baseline, current *IndexMeta) {
	zero := IndexMeta{}
	if snapshot == nil {
		snapshot = &zero
	}
	if baseline == nil {
		baseline = &zero
	}
	if current == nil {
		current = baseline
	}
	pick := func(edited bool) *IndexMeta {
		if edited {
			return current
		}
		return snapshot
	}
	// SourceDir and AutoWatch are one unit (the watch toggle sets both): an
	// edit of either takes both from current, so they never end up mixed.
	watch := pick(current.SourceDir != baseline.SourceDir || current.AutoWatch != baseline.AutoWatch)
	dst.SourceDir = watch.SourceDir
	dst.AutoWatch = watch.AutoWatch
	dst.Tags = pick(!slices.Equal(current.Tags, baseline.Tags)).Tags
	dst.Description = pick(current.Description != baseline.Description).Description
	dst.MCPExposed = pick(!sameBoolPtr(current.MCPExposed, baseline.MCPExposed)).MCPExposed
}

func sameBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// replaceIndexMeta writes the whole metadata file of an index under the same
// per-index lock and atomic temp-file replace as UpdateIndexMeta (for a writer
// that composes the complete file itself, such as a full build). compose gets
// the file as it is now (nil when it cannot be read) and returns what to write,
// so the writer can keep edits made since it started. The caller has validated
// name.
func replaceIndexMeta(indexDir, name string, compose func(current *IndexMeta) (*IndexMeta, error)) error {
	metaPath := filepath.Join(indexDir, name, name+".meta.json")
	unlock, err := lockMeta(metaPath)
	if err != nil {
		return err
	}
	defer unlock()
	current, _ := GetIndexMeta(indexDir, name)
	next, err := compose(current)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}
	if err := writeMetaFile(metaPath, name, data); err != nil {
		return fmt.Errorf("%w: %w", ErrIndexMetaWrite, err)
	}
	return nil
}

// staleMetaTempAge is how old a leftover temporary metadata file must be before
// the next update removes it (a live update finishes in milliseconds).
const staleMetaTempAge = time.Hour

// removeStaleMetaTemps deletes the temporary files a crashed update of this
// index left behind: exactly <name>.meta.json.<digits>.tmp (what os.CreateTemp
// makes in writeMetaFile), older than staleMetaTempAge. Errors are ignored: it
// is housekeeping and must never fail an update.
func removeStaleMetaTemps(dir, name string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := name + ".meta.json."
	for _, e := range entries {
		n := e.Name()
		if len(n) <= len(prefix)+len(".tmp") || !strings.HasPrefix(n, prefix) || !strings.HasSuffix(n, ".tmp") || e.IsDir() {
			continue
		}
		mid := n[len(prefix) : len(n)-len(".tmp")]
		if strings.Trim(mid, "0123456789") != "" {
			continue
		}
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > staleMetaTempAge {
			_ = os.Remove(filepath.Join(dir, n))
		}
	}
}

// ErrIndexMetaWrite marks a failure to write the updated metadata, as opposed
// to failing to read the existing one: a caller that maps "not exist" to "no
// such index" must not do so for a write error (the temp file or directory
// vanishing is a server fault, not a missing index).
var ErrIndexMetaWrite = errors.New("writing index metadata")

// UpdateIndexMeta atomically updates the metadata file of an existing index.
// Concurrent updates of one index are serialised so none is lost, and each
// writes through its own temporary file, so they cannot clobber each other.
func UpdateIndexMeta(indexDir, name string, updateFn func(*IndexMeta)) error {
	_, err := UpdateIndexMetaResult(indexDir, name, updateFn)
	return err
}

// UpdateIndexMetaResult is UpdateIndexMeta that also returns the metadata as
// written, so the caller needs no second read (which would run outside the
// lock and could collide with another update's replace on Windows).
func UpdateIndexMetaResult(indexDir, name string, updateFn func(*IndexMeta)) (*IndexMeta, error) {
	return UpdateIndexMetaIf(indexDir, name, func(meta *IndexMeta) error {
		updateFn(meta)
		return nil
	})
}

// UpdateIndexMetaIf is UpdateIndexMetaResult with an update that can refuse:
// when updateFn returns an error, nothing is written and that error is
// returned. It sees the metadata that the write would replace, so a decision
// made on it (an access check) cannot be out of date.
func UpdateIndexMetaIf(indexDir, name string, updateFn func(*IndexMeta) error) (*IndexMeta, error) {
	if err := checkPathName(name); err != nil {
		return nil, err
	}
	metaPath := filepath.Join(indexDir, name, name+".meta.json")
	// A missing index must not leave a lock file behind: check before locking
	// (GetIndexMeta below checks again under the lock).
	if _, err := os.Stat(filepath.Dir(metaPath)); err != nil {
		return nil, fmt.Errorf("read index metadata: %w", err)
	}
	unlock, err := lockMeta(metaPath)
	if err != nil {
		return nil, err
	}
	defer unlock()

	meta, err := GetIndexMeta(indexDir, name)
	if err != nil {
		return nil, err
	}
	if err := updateFn(meta); err != nil {
		return nil, err
	}
	meta.UpdatedAt = time.Now()

	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal index metadata: %w", err)
	}
	if err := writeMetaFile(metaPath, name, data); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrIndexMetaWrite, err)
	}
	return meta, nil
}

// writeMetaFile replaces metaPath with data through a unique temporary file.
func writeMetaFile(metaPath, name string, data []byte) error {
	if err := metafault.Check(metaPath); err != nil {
		return fmt.Errorf("write temp metadata: %w", err)
	}
	removeStaleMetaTemps(filepath.Dir(metaPath), name, time.Now())
	tmp, err := os.CreateTemp(filepath.Dir(metaPath), name+".meta.json.*.tmp")
	if err != nil {
		return fmt.Errorf("write temp metadata: %w", err)
	}
	tmpPath := tmp.Name()
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp metadata: %w", werr)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp metadata: %w", err)
	}
	if err := fsretry.Rename(tmpPath, metaPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace index metadata: %w", err)
	}
	return nil
}

// ListIndexesByTag returns all indexes containing the given tag.
func ListIndexesByTag(indexDir, tag string) ([]IndexMeta, error) {
	all, err := ListIndexes(indexDir)
	if err != nil {
		return nil, err
	}
	var matched []IndexMeta
	for _, idx := range all {
		if idx.HasTag(tag) {
			matched = append(matched, idx)
		}
	}
	return matched, nil
}
