package vault

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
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

// A tracker in constant use (a watcher during a checkout, several operations at
// once) lets others have the database.
func TestBusyTrackerLetsOthersIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.db")
	busy, err := NewOnDemandTracker(path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewOnDemandTracker(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	use := func(op func() error) {
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for ctx.Err() == nil {
					if err := op(); err != nil {
						t.Error(err)
						return
					}
				}
			}()
		}
	}
	use(func() error { return busy.UpsertRecord(context.Background(), "h", "/d/a", 1, 1) })
	use(func() error {
		_, err := busy.GetRecordByPath(context.Background(), "/d/a")
		return err
	})
	use(func() error {
		release, err := busy.Hold()
		if err != nil {
			return err
		}
		defer release()
		return busy.UpsertRecord(context.Background(), "h2", "/d/b", 1, 1)
	})
	for range 3 {
		time.Sleep(50 * time.Millisecond) // the busy one has the database again
		if err := other.UpsertRecord(context.Background(), "x", "/d/x", 1, 1); err != nil {
			t.Error(err)
		}
	}
	cancel()
	wg.Wait()
	if busy.db != nil || busy.refs != 0 || busy.holds != 0 {
		t.Errorf("still open: refs %d, holds %d", busy.refs, busy.holds)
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
