package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestAcquireLockWait_ReopensAfterUnlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an open lock file cannot be removed on Windows")
	}
	lockPath := filepath.Join(t.TempDir(), "test.lock")
	l1, err := AcquireLockWait(lockPath, time.Second)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if l1.path != lockPath {
		t.Fatalf("l1.path = %q, want %q", l1.path, lockPath)
	}

	// Simulate an unlinked/replaced lock file while l1 is held.
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	l2, err := AcquireLockWait(lockPath, time.Second)
	if err != nil {
		_ = l1.Release()
		t.Fatalf("second lock after unlink: %v", err)
	}
	if !l2.atPath() {
		t.Fatal("l2 should point at current lock path")
	}
	_ = l2.Release()
	_ = l1.Release()
}
