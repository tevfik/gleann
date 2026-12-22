package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

// A request that waits for a lock may find that the index belongs to another
// tenant by the time it gets it: the access check is repeated under the lock.
func TestIndexWritesRecheckAccessUnderTheLock(t *testing.T) {
	// Holds the lock that builds, syncs, updates and deletes take.
	indexLock := func(t *testing.T, dir string) func() {
		unlock, err := indexing.LockIndex(context.Background(), dir, "x")
		must(t, err)
		return unlock
	}
	// Holds the lock of metadata updates, as another process does.
	metaLock := func(t *testing.T, dir string) func() {
		l, err := store.AcquireLock(filepath.Join(dir, "x.meta.lock"))
		must(t, err)
		return func() { _ = l.Release() }
	}
	for _, tc := range []struct {
		method, path, body string
		lock               func(*testing.T, string) func()
	}{
		{http.MethodPatch, "/api/indexes/x", `{"tags":["team"],"description":"mine now"}`, metaLock},
		{http.MethodDelete, "/api/indexes/x", "", indexLock},
		{http.MethodPost, "/api/indexes/x/update", `{"items":[{"text":"more"}]}`, indexLock},
		{http.MethodPost, "/api/indexes/x/watch", `{"enable":true,"dir":"DOCS"}`, metaLock},
		{http.MethodPost, "/api/indexes/x/watch", `{"enable":false}`, metaLock},
	} {
		t.Run(tc.method+" "+tc.path+" "+tc.body, func(t *testing.T) {
			s, h, cfg := newBuildServer(t)
			docs, err := json.Marshal(docsUnderRoot(t))
			must(t, err)
			tc.body = strings.ReplaceAll(tc.body, `"DOCS"`, string(docs))
			t.Cleanup(func() {
				if ai := s.getAutoIndexer(); ai != nil {
					ai.Stop()
				}
			})
			buildTagged(t, h, "x", "team")
			t.Setenv("GLEANN_TAGS", "team")

			unlock := tc.lock(t, cfg.IndexDir)
			res := make(chan *httptest.ResponseRecorder, 1)
			go func() { res <- doJSON(h, tc.method, tc.path, tc.body, nil) }()
			select {
			case w := <-res:
				t.Fatalf("the request did not wait for the lock: %d %s", w.Code, w.Body.String())
			case <-time.After(500 * time.Millisecond):
			}
			// The index changes hands: its metadata now carries other tags.
			writeTaggedMeta(t, cfg.IndexDir, "x", "other")
			before := treeDigest(t, filepath.Join(cfg.IndexDir, "x"))
			unlock()

			if w := <-res; w.Code != http.StatusForbidden {
				t.Errorf("status %d %s, want 403", w.Code, w.Body.String())
			}
			if _, err := gleann.GetIndexMeta(cfg.IndexDir, "x"); err != nil {
				t.Fatalf("the index is gone: %v", err)
			}
			if treeDigest(t, filepath.Join(cfg.IndexDir, "x")) != before {
				t.Error("the refused request changed the index")
			}
			if ai := s.getAutoIndexer(); ai != nil && len(ai.WatchedIndexes()) != 0 {
				t.Errorf("the refused request left a watch on %v", ai.WatchedIndexes())
			}
		})
	}
}
