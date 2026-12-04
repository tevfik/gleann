package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLockInProcess(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "idx.lock")
	l1, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("first AcquireLock: %v", err)
	}
	// A second open of the same lock file conflicts even in one process:
	// flock/LockFileEx locks belong to the open handle, not the process.
	if _, err := AcquireLock(lockPath); err == nil || !strings.Contains(err.Error(), "held by another process") {
		t.Fatalf("second AcquireLock err = %v, want held-by-another-process", err)
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	l2, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock after Release: %v", err)
	}
	l2.Release()
}

func TestAcquireLockWaitTimesOutThenSucceeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.meta.lock")
	held, err := AcquireLock(path)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := AcquireLockWait(path, 100*time.Millisecond); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("want ErrLockTimeout, got %v", err)
	}
	if time.Since(start) < 90*time.Millisecond {
		t.Fatal("did not wait")
	}
	go func() { time.Sleep(50 * time.Millisecond); _ = held.Release() }()
	l, err := AcquireLockWait(path, 5*time.Second)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	_ = l.Release()
}

func TestReleaseAndRemoveDeletesTheLockFile(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "idx.lock")
	l, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.ReleaseAndRemove(); err != nil {
		t.Fatalf("ReleaseAndRemove: %v", err)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock file still there: %v", err)
	}
	// The name is free again.
	l2, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock after ReleaseAndRemove: %v", err)
	}
	l2.Release()
}

// A lock file that someone else replaced is not removed by a holder of the old
// one: ReleaseAndRemove deletes only the file its lock holds.
func TestReleaseAndRemoveLeavesAReplacedFile(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "idx.lock")
	l, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	other := lockPath + ".other"
	if err := os.WriteFile(other, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		l.Release()
		t.Skip("an open lock file cannot be replaced on windows")
	}
	if err := os.Rename(other, lockPath); err != nil {
		t.Fatal(err)
	}
	if err := l.ReleaseAndRemove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("a file this lock does not hold was removed: %v", err)
	}
}

// A process that opened the lock file just before its holder removed it and
// released the lock must not end up holding a file nobody can see: the next
// process creating the path would lock another file and both would "hold" the
// index. AcquireLock re-checks after locking and retries on the file at path.
func TestAcquireLockRetriesWhenTheFileWasRemovedUnderIt(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "idx.lock")
	holder, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	first := true
	l, err := acquireLock(lockPath, func() {
		if first {
			first = false
			// This is the other process's window: it has the file open and has
			// not locked it yet.
			holder.ReleaseAndRemove()
		}
	})
	if err != nil {
		t.Fatalf("acquireLock: %v", err)
	}
	defer l.Release()
	if !l.atPath() {
		t.Fatal("the lock is held on a file that is not at the lock path")
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock path missing while locked: %v", err)
	}
	// And it really is exclusive for everyone else.
	if _, err := AcquireLock(lockPath); err == nil {
		t.Fatal("a second process got the lock while it is held")
	}
}

// A lock file that is on a network file system is never deleted: the re-check
// after locking cannot be trusted there.
func TestReleaseAndRemoveKeepsTheFileOnANetworkFS(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "idx.lock")
	l, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	l.netfs = true
	if err := l.ReleaseAndRemove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("the lock file was removed on a network file system: %v", err)
	}
}

func TestAcquireLockErrorsAreSpecificAndHinted(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "idx.lock")
	l, err := AcquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	if _, err := AcquireLock(lockPath); !errors.Is(err, ErrLockHeld) {
		t.Fatalf("err = %v, want ErrLockHeld", err)
	}
	dir := t.TempDir()
	_, err = AcquireLock(dir) // a directory where the lock file should be
	if err == nil || errors.Is(err, ErrLockHeld) || !strings.Contains(err.Error(), "remove it by hand") {
		t.Fatalf("err = %v, want an open failure with a hint", err)
	}
}
