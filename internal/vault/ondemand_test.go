package vault

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Two on-demand trackers on one database take turns: neither keeps the
// exclusive lock between its operations.
func TestOnDemandTrackersShareTheDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.db")
	var trackers []*Tracker
	for range 2 {
		tr, err := NewOnDemandTracker(path)
		if err != nil {
			t.Fatal(err)
		}
		trackers = append(trackers, tr)
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := string(rune('a' + i))
			if err := trackers[i%2].UpsertRecord(ctx, "h"+name, "/d/"+name, 1, 1); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	paths, err := trackers[0].ListPathsInDir(ctx, "/d")
	if err != nil || len(paths) != 20 {
		t.Fatalf("%d paths, err %v", len(paths), err)
	}
	for _, tr := range trackers {
		if tr.db != nil || tr.refs != 0 {
			t.Errorf("database still open: refs %d", tr.refs)
		}
		if err := tr.Close(); err != nil {
			t.Error(err)
		}
		if err := tr.UpsertRecord(ctx, "h", "/d/z", 1, 1); err == nil {
			t.Error("a closed tracker accepted a record")
		}
	}
}

func TestHoldKeepsTheDatabaseOpen(t *testing.T) {
	tr, err := NewOnDemandTracker(filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	release, err := tr.Hold()
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.UpsertRecord(context.Background(), "h", "/p", 1, 1); err != nil {
		t.Fatal(err)
	}
	if tr.db == nil {
		t.Error("closed during a hold")
	}
	release()
	release()
	if tr.db != nil || tr.refs != 0 {
		t.Errorf("open after the hold: refs %d", tr.refs)
	}
}

// An error of the system says nothing about the content: the database stays.
func TestOpenErrorOfTheSystemKeepsTheDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault.db") // opening a directory fails
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTracker(dir); err == nil {
		t.Fatal("opened a directory")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("removed: %v", err)
	}
}
