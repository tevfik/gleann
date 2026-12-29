package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ErrLockHeld is wrapped by the error of AcquireLock when another process (or
// handle) holds the lock. Other errors (an unwritable directory) do not wrap
// it: they do not pass by waiting.
var ErrLockHeld = errors.New("lock is held")

// Lock is an exclusive, OS-level lock on an index's lock file,
// <IndexDir>/<name>.lock (RFC 003 section 3.6). It serialises builds and
// syncs of one index across processes; searches and memory-style small
// writes do not take it. The lock belongs to the open file handle, so the
// operating system releases it when the holding process exits or is killed:
// no heartbeat row or stale-lock recovery is needed.
//
// The lock file lives beside the index directory, not inside it: the rebuild
// path renames the whole <name>/ directory aside, and on Windows a directory
// containing an open file cannot be renamed.
type Lock struct {
	f    *os.File
	path string
	// netfs is set when the lock file is on a network file system, where it
	// is never deleted (see ReleaseAndRemove).
	netfs bool
}

// AcquireLock takes the exclusive lock at path, creating the lock file when
// missing. It fails fast with a readable message when another process holds
// the lock; it never waits.
//
// A holder may delete the lock file while it still holds the lock
// (ReleaseAndRemove). A process that opened the file just before that would
// then lock a file nobody can see, and a third process creating the path
// afresh would lock it too. So after locking, the opened file must still be
// the one at path; otherwise the lock is dropped and the attempt repeated.
func AcquireLock(path string) (*Lock, error) {
	return acquireLock(path, nil)
}

// lockAttempts bounds the retries of AcquireLock when the lock file is
// replaced between opening it and locking it.
const lockAttempts = 8

// acquireLock is AcquireLock; afterOpen (tests) runs between opening the lock
// file and locking it.
func acquireLock(path string, afterOpen func()) (*Lock, error) {
	// A first build takes the lock before the index directory exists.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating directory for lock file %s: %w", path, err)
	}
	for range lockAttempts {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, fmt.Errorf("opening lock file %s: %w (if no gleann process is running, check who owns the file or remove it by hand)", path, err)
		}
		if afterOpen != nil {
			afterOpen()
		}
		if err := lockFile(f); err != nil {
			f.Close()
			// The lock file is <IndexDir>/<name>.lock, so its base name names the
			// index. Builds, syncs and migrations all take this same lock.
			name := strings.TrimSuffix(filepath.Base(path), ".lock")
			return nil, fmt.Errorf("index %q is locked: another gleann process is building or syncing it; "+
				"wait for it to finish or stop it (lock %s is held by another process): %w: %w", name, path, ErrLockHeld, err)
		}
		l := &Lock{f: f, path: path, netfs: IsNetworkFS(filepath.Dir(path))}
		if l.atPath() {
			return l, nil
		}
		_ = l.Release()
	}
	return nil, fmt.Errorf("%w: lock file %s keeps being replaced while it is locked", ErrLockHeld, path)
}

// atPath reports whether the open lock file is still the file at its path.
func (l *Lock) atPath() bool {
	fi, err := l.f.Stat()
	if err != nil {
		return false
	}
	pi, err := os.Stat(l.path)
	return err == nil && os.SameFile(fi, pi)
}

// ErrLockTimeout marks an AcquireLockWait that gave up while another process
// still held the lock.
var ErrLockTimeout = errors.New("lock held by another process")

// AcquireLockWait is AcquireLock that polls for up to wait before giving up
// with an error wrapping ErrLockTimeout. It is for short critical sections
// (a metadata read-modify-write), never for the index build lock.
func AcquireLockWait(path string, wait time.Duration) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating directory for lock file %s: %w", path, err)
	}
	netfs := IsNetworkFS(filepath.Dir(path))
	deadline := time.Now().Add(wait)
	var f *os.File
	for {
		if f == nil {
			var err error
			f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
			if err != nil {
				return nil, fmt.Errorf("opening lock file %s: %w", path, err)
			}
		}
		lerr := lockFile(f)
		if lerr == nil {
			l := &Lock{f: f, path: path, netfs: netfs}
			if l.atPath() {
				return l, nil
			}
			_ = l.Release()
			f = nil
			if !time.Now().Before(deadline) {
				return nil, fmt.Errorf("%w: lock file %s kept being replaced within %s", ErrLockTimeout, path, wait)
			}
			continue
		}
		if !time.Now().Before(deadline) {
			f.Close()
			return nil, fmt.Errorf("%w: waited %s for %s: %v", ErrLockTimeout, wait, path, lerr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Release unlocks and closes the lock file. The file itself is left in
// place; RemoveIndex deletes it together with the index's other companion
// files. The OS also releases the lock if the process dies without Release.
func (l *Lock) Release() error {
	return errors.Join(unlockFile(l.f), l.f.Close())
}

// ReleaseAndRemove releases the lock and deletes the lock file, for a holder
// whose index is gone (a failed first build). Where an open file can be
// unlinked (unix) the file is removed while the lock is still held, so no other
// process can lock it in between; AcquireLock notices the removal and retries.
// On Windows an open file cannot be deleted: the lock is released first, then
// the removal is tried, and a file another process has opened meanwhile simply
// stays for it. A file that cannot be removed is not an error (a leftover lock
// file is harmless); only the release error is returned. The file is removed
// only if it is the one this lock holds.
//
// On a network file system the file is left in place: the re-check in
// AcquireLock relies on a stat of the path, which another host may answer from
// its attribute cache after the file is gone.
func (l *Lock) ReleaseAndRemove() error {
	if l.netfs {
		return l.Release()
	}
	own := l.atPath()
	removed := own && os.Remove(l.path) == nil
	err := l.Release()
	if own && !removed && runtime.GOOS == "windows" {
		_ = os.Remove(l.path)
	}
	return err
}
