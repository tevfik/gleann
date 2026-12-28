package vault

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// While the files are hashed the database is free: that can take minutes.
func TestDetectChangedFilesHashesWithoutTheDatabase(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "docs", "slow")
	if err := os.Mkdir(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(file, 0o600); err != nil { // reading it waits for a writer
		t.Skip(err)
	}
	ctx := context.Background()
	var trackers [2]*Tracker
	for i := range trackers {
		tr, err := NewOnDemandTracker(filepath.Join(dir, "vault.db"))
		if err != nil {
			t.Fatal(err)
		}
		trackers[i] = tr
	}
	if err := trackers[0].UpsertRecord(ctx, "old", file, 1, 1); err != nil {
		t.Fatal(err)
	}
	done := make(chan []string, 1)
	go func() {
		changed, _, err := trackers[0].DetectChangedFiles(ctx, filepath.Dir(file), []string{file})
		if err != nil {
			t.Error(err)
		}
		done <- changed
	}()
	var w *os.File
	for end := time.Now().Add(10 * time.Second); w == nil; time.Sleep(5 * time.Millisecond) {
		var err error // opens once the other side reads
		if w, err = os.OpenFile(file, os.O_WRONLY|syscall.O_NONBLOCK, 0); err != nil && time.Now().After(end) {
			t.Fatal(err)
		}
	}
	if err := trackers[1].UpsertRecord(ctx, "h", "/elsewhere", 1, 1); err != nil {
		t.Errorf("the database is locked while a file is read: %v", err)
	}
	w.Close()
	if changed := <-done; len(changed) != 1 {
		t.Errorf("changed: %v", changed)
	}
}
