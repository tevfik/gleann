package gleann

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/store"
)

// ErrNotAnIndex is returned by RemoveIndex when the directory to be removed
// does not hold gleann artefacts and is not empty.
var ErrNotAnIndex = errors.New("not a gleann index")

// isGleannArtefact reports whether entryName inside the directory of index
// name is something gleann writes there: a known index file, or any other
// entry named "<name>.<suffix>". The second rule covers what the list cannot
// keep up with: SQLite's own companions (-journal on a network file system,
// -wal and -shm of a staging database, vacuum files), lock files, CSR files
// and the backups of an interrupted sync.
func isGleannArtefact(entryName, name string) bool {
	return isIndexFile(entryName, name) ||
		strings.HasPrefix(entryName, name+".") ||
		entryName == ".sync-bak" || entryName == "meta.json.tmp"
}

// IsIndexArtefact reports whether entryName inside the directory of index name
// is something gleann writes there; anything else is a person's file.
func IsIndexArtefact(entryName, name string) bool { return isGleannArtefact(entryName, name) }

// isIndexFile reports whether entryName is one of the files that make a
// directory an index of name. RemoveIndex wants at least one of them before
// it deletes a directory: "<name>.<suffix>" alone also matches src/src.go.
func isIndexFile(entryName, name string) bool {
	if strings.HasPrefix(entryName, ".storage-bak-") {
		return true
	}
	if strings.HasSuffix(entryName, ".index") ||
		strings.HasSuffix(entryName, ".index.tmp") ||
		strings.HasSuffix(entryName, ".index.v1") ||
		strings.HasSuffix(entryName, ".index.migrate") {
		return true
	}
	knownSuffixes := []string{
		".meta.json", ".meta.json.tmp", ".meta.json.v1",
		".db", ".db-wal", ".db-shm", ".db.tmp",
		".passages.db", ".passages.db.v1", ".passages.jsonl",
		".lex.db", ".lex.db-wal", ".lex.db-shm", ".lex.db.v1", ".lex.lock",
		".manifest.json", ".manifest.json.v1",
		".delta", ".delta.tmp",
		".sync.json",
	}
	for _, suf := range knownSuffixes {
		if entryName == name+suf {
			return true
		}
	}
	if entryName == "meta.json" || entryName == "passages.jsonl" || entryName == "manifest.json" {
		return true
	}
	return false
}

// RemoveIndex removes an index and all its associated files (vector index, graph database, sync state).
//
// It takes the index lock (<name>.lock) for the removal, so an index that a
// build or sync is writing is refused instead of deleted under it, and deletes
// the lock file while holding it (never after releasing it: a process that
// locked the file meanwhile would be holding one that is no longer at the
// path).
func RemoveIndex(indexDir, name string) error {
	if err := checkPathName(name); err != nil {
		return err
	}
	lock, err := store.AcquireLock(filepath.Join(indexDir, name+".lock"))
	if err != nil {
		return fmt.Errorf("removing index %q: %w", name, err)
	}
	rerr := removeIndex(indexDir, name, false)
	// The lock file is a companion of the index and goes with it, also when
	// part of the removal failed (as it always did).
	if lerr := lock.ReleaseAndRemove(); rerr == nil {
		return lerr
	}
	return rerr
}

// RemoveIndexKeepingLock is RemoveIndex for a caller that holds <name>.lock
// (the index build lock): it removes everything of the index except that lock
// file, which Windows cannot delete while it is open. The caller releases the
// lock and then calls RemoveIndexLockFile.
func RemoveIndexKeepingLock(indexDir, name string) error {
	return removeIndex(indexDir, name, false)
}

// RemoveIndexLockFile removes <name>.lock after its holder released it. It is
// best effort by nature: another process may have taken the lock again, in
// which case Windows refuses and the file stays for that process.
func RemoveIndexLockFile(indexDir, name string) error {
	if err := checkPathName(name); err != nil {
		return err
	}
	return removeLockFile(filepath.Join(indexDir, name+".lock"), os.Remove, fsretry.IsBusy)
}

// removeLockFile deletes a lock file. A failure because another handle holds
// the file open (busy: on Windows, a build or sync holding the lock) is logged
// and ignored, since a leftover lock file is harmless; any other failure (e.g.
// a directory in its place) is reported.
func removeLockFile(path string, remove func(string) error, busy func(error) bool) error {
	err := remove(path)
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	if busy(err) {
		log.Printf("lock file %s left in place: %v", path, err)
		return nil
	}
	return err
}

// RemoveOldGraph removes the Kùzu graph a v1.9 index kept beside its directory,
// with its companions: the write-ahead log, the shadow file and the per-file
// content hash store. An index that is itself called <name>_graph is not a
// leftover of this one and stays.
func RemoveOldGraph(indexDir, name string) error {
	if err := checkPathName(name); err != nil {
		return err
	}
	if !IsIndexDir(indexDir, name+"_graph") {
		if err := os.RemoveAll(filepath.Join(indexDir, name+"_graph")); err != nil {
			return fmt.Errorf("remove graph database: %w", err)
		}
	}
	for _, suffix := range []string{"_graph.wal", "_graph.shadow", "_graph_file_hashes.db"} {
		if err := os.Remove(filepath.Join(indexDir, name+suffix)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", name+suffix, err)
		}
	}
	return nil
}

func removeIndex(indexDir, name string, removeLock bool) error {
	// Never let a crafted name (e.g. "..") escape indexDir: RemoveAll below
	// would otherwise delete arbitrary directories.
	if err := checkPathName(name); err != nil {
		return err
	}
	// 1. Remove the main index directory (contains .index, .passages.jsonl, .meta.json, etc.)
	// Only remove when it holds gleann artefacts or is empty; otherwise refuse and return an error.
	indexPath := filepath.Join(indexDir, name)
	var dirErr error
	if fi, err := os.Lstat(indexPath); err == nil {
		if !fi.IsDir() {
			dirErr = fmt.Errorf("removing index directory: %s: %w", indexPath, ErrNotAnIndex)
		} else {
			entries, readErr := os.ReadDir(indexPath)
			if readErr != nil {
				return fmt.Errorf("reading index directory %s: %w", indexPath, readErr)
			}
			if len(entries) == 0 {
				if err := os.Remove(indexPath); err != nil && !os.IsNotExist(err) {
					dirErr = fmt.Errorf("remove index directory: %w", err)
				}
			} else {
				// One entry gleann did not write is enough to refuse: a
				// wrong refusal costs the user an rm, a wrong removal
				// their files.
				foreign, isIndex := "", false
				for _, entry := range entries {
					if !isGleannArtefact(entry.Name(), name) {
						foreign = entry.Name()
						break
					}
					isIndex = isIndex || isIndexFile(entry.Name(), name)
				}
				switch {
				case foreign != "":
					dirErr = fmt.Errorf("removing index directory: %s holds %q, which gleann did not write: %w", indexPath, foreign, ErrNotAnIndex)
				case !isIndex:
					dirErr = fmt.Errorf("removing index directory: %s holds no index file: %w", indexPath, ErrNotAnIndex)
				default:
					if err := os.RemoveAll(indexPath); err != nil {
						dirErr = fmt.Errorf("remove index directory: %w", err)
					}
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat index directory: %w", err)
	}

	// 2. Remove what an old version left beside the directory: index remove
	// deletes everything of an index, including leftovers.
	if err := RemoveOldGraph(indexDir, name); err != nil {
		if dirErr != nil {
			return dirErr
		}
		return err
	}

	// A rollback copy left by an interrupted sync and the cross-process rewrite
	// lock would otherwise make a later index of this name look half-synced.
	// The copy keeps the file names of this index; an index that is itself
	// called <name>.sync-bak does not, and stays.
	if !IsIndexDir(indexDir, name+".sync-bak") {
		if err := os.RemoveAll(indexPath + ".sync-bak"); err != nil {
			if dirErr != nil {
				return dirErr
			}
			return fmt.Errorf("remove rollback copy: %w", err)
		}
	}
	if err := os.Remove(filepath.Join(indexDir, name+".rewrite.lock")); err != nil && !os.IsNotExist(err) {
		if dirErr != nil {
			return dirErr
		}
		return fmt.Errorf("remove rewrite lock: %w", err)
	}
	// The format-2 build/migrate lock lives beside the index directory (RFC 003
	// section 3.6). The SQLite store, its WAL companions and the .v1 rollback
	// copies are inside <name>/ and go with the directory removed above.
	if removeLock {
		if err := removeLockFile(filepath.Join(indexDir, name+".lock"), os.Remove, fsretry.IsBusy); err != nil {
			if dirErr != nil {
				return dirErr
			}
			return fmt.Errorf("remove index lock: %w", err)
		}
	}
	// Best effort: on Windows the file cannot be deleted while a metadata
	// update holds or polls it, and a leftover lock file is harmless (it is
	// reused or removed with the next index of this name). On POSIX a holder
	// keeps the unlinked file; that only matters while the index is being
	// removed, when metadata writes race the removal anyway.
	if err := os.Remove(filepath.Join(indexDir, name+".meta.lock")); err != nil && !os.IsNotExist(err) {
		log.Printf("remove metadata lock of %q: %v", name, err)
	}
	// The v1.9 lexical sidecar lived inside <name>/; its rebuild lock beside it.
	if err := os.Remove(filepath.Join(indexDir, name+".lex.lock")); err != nil && !os.IsNotExist(err) {
		if dirErr != nil {
			return dirErr
		}
		return fmt.Errorf("remove lexical lock: %w", err)
	}

	// 3. Remove the sync state file if it exists
	syncPath := filepath.Join(indexDir, name+".sync.json")
	if err := os.Remove(syncPath); err != nil && !os.IsNotExist(err) {
		if dirErr != nil {
			return dirErr
		}
		return fmt.Errorf("remove sync state: %w", err)
	}

	return dirErr
}
