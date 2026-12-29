package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"go.etcd.io/bbolt"
)

func TestTracker(t *testing.T) {
	// Setup temp dir and files
	tmpDir, err := os.MkdirTemp("", "vault_test")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "vault.db")
	tracker, err := NewTracker(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer tracker.Close()

	ctx := context.Background()

	// 1. Create a dummy file
	testFile := filepath.Join(tmpDir, "test.txt")
	content := []byte("hello leannvault")
	if err := os.WriteFile(testFile, content, 0644); err != nil {
		t.Fatal(err)
	}

	// 2. Upsert it
	hash, err := tracker.UpsertFile(ctx, testFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Upserted hash: %s", hash)

	// 3. Find path by hash
	path, err := tracker.GetPathByHash(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if path != testFile {
		t.Fatalf("Expected path %s, got %s", testFile, path)
	}

	// 4. Find hash by path
	gotHash, err := tracker.GetHashByPath(ctx, testFile)
	if err != nil {
		t.Fatal(err)
	}
	if gotHash != hash {
		t.Fatalf("Expected hash %s, got %s", hash, gotHash)
	}

	// 5. Simulate rename (move)
	newFile := filepath.Join(tmpDir, "test_moved.txt")
	if err := os.Rename(testFile, newFile); err != nil {
		t.Fatal(err)
	}

	// Note: In real life Watcher triggers an Upsert on Create event.
	// We simulate the re-scan.
	newHash, err := tracker.UpsertFile(ctx, newFile)
	if err != nil {
		t.Fatal(err)
	}
	if newHash != hash {
		t.Fatalf("Hash should not change upon move. Expected %s, got %s", hash, newHash)
	}

	// Check path by hash points to the new place
	path, err = tracker.GetPathByHash(ctx, hash)
	if err != nil {
		t.Fatal(err)
	}
	if path != newFile {
		t.Fatalf("Expected moved path %s, got %s", newFile, path)
	}
}

func TestDetectChangedFiles(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "vault.db")
	tracker, err := NewTracker(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer tracker.Close()

	ctx := context.Background()

	f1 := filepath.Join(tmpDir, "file1.txt")
	f2 := filepath.Join(tmpDir, "file2.txt")
	_ = os.WriteFile(f1, []byte("content 1"), 0644)
	_ = os.WriteFile(f2, []byte("content 2"), 0644)

	// Phase 1: Not tracked yet -> both should be detected as changed
	changed, deleted, err := tracker.DetectChangedFiles(ctx, tmpDir, []string{f1, f2})
	if err != nil {
		t.Fatalf("DetectChangedFiles: %v", err)
	}
	if len(changed) != 2 || len(deleted) != 0 {
		t.Fatalf("Expected 2 changed, 0 deleted, got changed=%v, deleted=%v", changed, deleted)
	}

	// Upsert both
	_, _ = tracker.UpsertFile(ctx, f1)
	_, _ = tracker.UpsertFile(ctx, f2)

	// Phase 2: Tracked & unchanged -> 0 changed, 0 deleted
	changed, deleted, err = tracker.DetectChangedFiles(ctx, tmpDir, []string{f1, f2})
	if err != nil {
		t.Fatalf("DetectChangedFiles: %v", err)
	}
	if len(changed) != 0 || len(deleted) != 0 {
		t.Fatalf("Expected 0 changed, 0 deleted, got changed=%v, deleted=%v", changed, deleted)
	}

	// Phase 3: Modify f1 content
	_ = os.WriteFile(f1, []byte("content 1 - modified"), 0644)

	changed, deleted, err = tracker.DetectChangedFiles(ctx, tmpDir, []string{f1, f2})
	if err != nil {
		t.Fatalf("DetectChangedFiles: %v", err)
	}
	if len(changed) != 1 || changed[0] != f1 {
		t.Fatalf("Expected [f1] changed, got %v", changed)
	}
	if len(deleted) != 0 {
		t.Fatalf("Expected 0 deleted, got %v", deleted)
	}

	// Re-track f1
	_, _ = tracker.UpsertFile(ctx, f1)

	// Phase 4: Delete f2, add f3
	_ = os.Remove(f2)
	f3 := filepath.Join(tmpDir, "file3.txt")
	_ = os.WriteFile(f3, []byte("content 3"), 0644)

	changed, deleted, err = tracker.DetectChangedFiles(ctx, tmpDir, []string{f1, f3})
	if err != nil {
		t.Fatalf("DetectChangedFiles: %v", err)
	}
	if len(changed) != 1 || changed[0] != f3 {
		t.Fatalf("Expected [f3] changed, got %v", changed)
	}
	if len(deleted) != 1 || deleted[0] != f2 {
		t.Fatalf("Expected [f2] deleted, got %v", deleted)
	}

	// Clean up deleted path
	_ = tracker.RemovePath(ctx, f2)
	_, deleted, err = tracker.DetectChangedFiles(ctx, tmpDir, []string{f1, f3})
	if err != nil {
		t.Fatalf("DetectChangedFiles: %v", err)
	}
	if len(deleted) != 0 {
		t.Fatalf("Expected 0 deleted after cleanup, got %v", deleted)
	}
}

func TestTracker_LockDoesNotDeleteDB(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "vault.db")

	tracker1, err := NewTracker(dbPath)
	if err != nil {
		t.Fatalf("first NewTracker: %v", err)
	}
	defer tracker1.Close()

	ctx := context.Background()
	testFile := filepath.Join(tmpDir, "sample.txt")
	_ = os.WriteFile(testFile, []byte("content"), 0644)
	if _, err := tracker1.UpsertFile(ctx, testFile); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	infoBefore, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}

	// Attempt second open while tracker1 holds the lock.
	tracker2, err := NewTracker(dbPath)
	if err == nil {
		tracker2.Close()
		t.Fatal("expected error opening locked db, got nil")
	}

	// Verify that the file was NOT deleted.
	infoAfter, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("db file was deleted or cannot be stated: %v", err)
	}
	if infoAfter.Size() != infoBefore.Size() {
		t.Fatalf("db file size changed unexpectedly: before=%d, after=%d", infoBefore.Size(), infoAfter.Size())
	}
}

// GetPathByHash finds the path the file with the given hash was last seen at.
func (t *Tracker) GetPathByHash(ctx context.Context, hash string) (string, error) {
	var path string
	err := t.view(func(tx *bbolt.Tx) error {
		b := tx.Bucket(bucketFiles)
		val := b.Get([]byte(hash))
		if val == nil {
			return fmt.Errorf("hash not found: %s", hash)
		}
		var record FileRecord
		if err := json.Unmarshal(val, &record); err != nil {
			return err
		}
		path = record.Path
		return nil
	})
	return path, err
}

// GetHashByPath finds the hash mapped to a path (if tracking).
func (t *Tracker) GetHashByPath(ctx context.Context, path string) (string, error) {
	var hash string
	err := t.view(func(tx *bbolt.Tx) error {
		b := tx.Bucket(bucketPaths)
		val := b.Get([]byte(path))
		if val == nil {
			return fmt.Errorf("path not found: %s", path)
		}
		hash = string(val)
		return nil
	})
	return hash, err
}

// The store keys files by hash and paths by name; an empty key is not a
// valid bbolt key, so an upsert with no hash or no path fails and, being one
// transaction, writes nothing.
func TestUpsert_EmptyKeysAreRejected(t *testing.T) {
	tr := newTestTracker(t)
	ctx := context.Background()

	if err := tr.UpsertRecord(ctx, "", "/a/b.md", 1, 1); err == nil {
		t.Error("UpsertRecord with an empty hash succeeded")
	}
	if err := tr.UpsertRecord(ctx, "h", "", 1, 1); err == nil {
		t.Error("UpsertRecord with an empty path succeeded")
	}
	if p, err := tr.GetPathByHash(ctx, "h"); err == nil {
		t.Errorf("the hash of the failed upsert was stored: %q", p)
	}

	// The same inside a batch: the bad record rolls back the good one.
	err := tr.BatchUpsertRecords(ctx, []FileRecord{
		{Hash: "good", Path: "/a/good.md"},
		{Hash: "", Path: "/a/nohash.md"},
	})
	if err == nil {
		t.Error("BatchUpsertRecords with an empty hash succeeded")
	}
	err = tr.BatchUpsertRecords(ctx, []FileRecord{{Hash: "h2", Path: ""}})
	if err == nil {
		t.Error("BatchUpsertRecords with an empty path succeeded")
	}
	if p, err := tr.GetPathByHash(ctx, "good"); err == nil {
		t.Errorf("a record of the failed batch was stored: %q", p)
	}
}

// A path entry whose files bucket vanished reads as untracked.
func TestGetRecordByPath_FilesBucketMissing(t *testing.T) {
	tr := newTestTracker(t)
	ctx := context.Background()
	if err := tr.UpsertRecord(ctx, "h", "/m/a.md", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := tr.update(func(tx *bbolt.Tx) error { return tx.DeleteBucket(bucketFiles) }); err != nil {
		t.Fatal(err)
	}
	if rec, err := tr.GetRecordByPath(ctx, "/m/a.md"); err != nil || rec != nil {
		t.Fatalf("GetRecordByPath = %+v, %v; want untracked", rec, err)
	}
}

// UpsertFile reports a tracker whose database is closed.
func TestUpsertFile_ClosedTracker(t *testing.T) {
	tr, err := NewTracker(filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "a.md")
	if err := os.WriteFile(f, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.UpsertFile(context.Background(), f); err == nil {
		t.Fatal("UpsertFile on a closed tracker succeeded")
	}
}

// removedWorkingDir leaves the process in a working directory that no longer
// exists, so filepath.Abs of a relative path fails. It skips where the
// platform will not let a directory be removed under the process, or still
// reports a working directory.
func removedWorkingDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PWD", "")
	if err := os.Remove(dir); err != nil {
		t.Skipf("cannot remove the working directory: %v", err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Skip("this platform still reports a working directory after its removal")
	}
}

// Without a working directory relative paths cannot be made absolute; every
// lookup falls back to the cleaned relative path instead of failing.
func TestTracker_RelativePathsWithoutWorkingDirectory(t *testing.T) {
	tr := newTestTracker(t)
	ctx := context.Background()
	if err := tr.UpsertRecord(ctx, "ha", filepath.Join("rel", "a.md"), 1, 1); err != nil {
		t.Fatal(err)
	}
	removedWorkingDir(t)

	a := filepath.Join("rel", "a.md")
	rec, err := tr.GetRecordByPath(ctx, a)
	if err != nil || rec == nil || rec.Hash != "ha" {
		t.Fatalf("GetRecordByPath = %+v, %v", rec, err)
	}
	paths, err := tr.ListPathsInDir(ctx, "rel")
	if err != nil || !reflect.DeepEqual(paths, []string{a}) {
		t.Fatalf("ListPathsInDir = %v, %v", paths, err)
	}

	b := filepath.Join("rel", "b.md")
	changed, deleted, err := tr.DetectChangedFiles(ctx, "rel", []string{b})
	if err != nil || !reflect.DeepEqual(changed, []string{b}) || !reflect.DeepEqual(deleted, []string{a}) {
		t.Fatalf("DetectChangedFiles = %v, %v, %v", changed, deleted, err)
	}

	if err := tr.RemovePath(ctx, a); err != nil {
		t.Fatal(err)
	}
	if rec, err := tr.GetRecordByPath(ctx, a); err != nil || rec != nil {
		t.Fatalf("path still tracked after RemovePath: %+v, %v", rec, err)
	}
}

// A closed error channel ends the watcher loop, like a closed event channel.
func TestWatcherLoop_ErrorChannelClosed(t *testing.T) {
	tr := newTestTracker(t)
	w, ev, errs := fakeWatcher(tr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	// Each select of a live loop sees the closed error channel and a waiting
	// sender ready and picks one at random, so a loop that honours the
	// closed channel stops taking events within a few sends (all twenty
	// being taken has probability 2^-20). A loop that ignored the closed
	// channel would take every one.
	close(errs)
	gone := filepath.Join(t.TempDir(), "gone.md")
	for i := 0; i < 20; i++ {
		select {
		case ev <- fsnotify.Event{Name: gone, Op: fsnotify.Chmod}:
		case <-time.After(200 * time.Millisecond):
			return
		}
	}
	t.Fatal("watcher loop still running after its error channel closed")
}
