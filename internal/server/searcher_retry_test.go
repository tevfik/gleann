package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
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

// An index that is gone, or keeps changing, when a search asks for a newer searcher
// is answered like one that is so from the start; a file the search itself misses
// (a model) is not "index not found".
func TestErrorsOfASearcherLostDuringASearch(t *testing.T) {
	s, _, _, _ := watchTestServer(t)
	_, _, gone := s.borrow("missing")(context.Background())
	for _, tc := range []struct {
		err    error
		lost   bool
		status int
	}{
		{fmt.Errorf("search: %w", gone), true, http.StatusNotFound},
		{fmt.Errorf("search: %w", loadError{ErrModelMismatch}), true, http.StatusConflict},
		{fmt.Errorf("search: %w", gleann.ErrIndexChanged), true, http.StatusServiceUnavailable},
		{fmt.Errorf("model file: %w", fs.ErrNotExist), false, 0},
	} {
		if got := searcherLost(tc.err); got != tc.lost {
			t.Errorf("searcherLost(%v) = %v", tc.err, got)
		}
		if !tc.lost {
			continue
		}
		w := httptest.NewRecorder()
		writeSearcherError(w, httptest.NewRequest(http.MethodPost, "/", nil), "missing", tc.err)
		if w.Code != tc.status {
			t.Errorf("%v: status %d, want %d", tc.err, w.Code, tc.status)
		}
	}
}
