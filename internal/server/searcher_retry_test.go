package server

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A search waits while the index changes several times in a row, and gives up
// when that does not end.
func TestSearchWaitsForAnIndexThatIsWritten(t *testing.T) {
	s, h, _, _ := watchTestServer(t)
	changes, loads := 6, 0
	s.loadHook = func(string) error {
		if loads++; loads <= changes {
			s.mu.Lock()
			s.searcherGen++
			s.mu.Unlock()
		}
		return nil
	}
	s.invalidateAllSearchers()
	if len(watchSearch(t, h, "pandas")) == 0 {
		t.Error("nothing found")
	}
	if loads <= changes {
		t.Errorf("%d loads, want more than %d", loads, changes)
	}

	changes = 1 << 30
	s.invalidateAllSearchers()
	defer func(d time.Duration) { searcherRetryTime = d }(searcherRetryTime)
	searcherRetryTime = 100 * time.Millisecond
	if _, _, err := s.acquireSearcher(context.Background(), "watched"); !errors.Is(err, errSearcherBusy) {
		t.Errorf("an index that keeps changing gave %v", err)
	}
}
