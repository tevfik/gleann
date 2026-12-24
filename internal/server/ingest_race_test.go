package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/tevfik/gleann/pkg/memory"
)

// Facts with metadata or a lifetime are stored while other requests list and
// delete blocks: nothing is lost, and the race detector stays quiet.
func TestUnifiedIngestWithOptionsInParallel(t *testing.T) {
	s := newTestServerWithBlockMem(t)
	const n = 40
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(3)
		go func() {
			defer wg.Done()
			body := fmt.Sprintf(`{"facts":[{"content":"fact number %d says %x","tier":"short","metadata":{"n":"%d"},"expires_in":"1h","char_limit":500}]}`, i, i*7919, i)
			w := httptest.NewRecorder()
			s.handleUnifiedIngest(w, httptest.NewRequest("POST", "/api/memory/ingest", bytes.NewBufferString(body)))
			if w.Code != http.StatusOK {
				t.Errorf("ingest: %d %s", w.Code, w.Body.String())
			}
		}()
		go func() {
			defer wg.Done()
			s.handleListBlocks(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/blocks", nil))
		}()
		go func() {
			defer wg.Done()
			b, err := s.blockMem.AddNote(memory.TierShort, "tmp", fmt.Sprintf("temporary note %d %x", i, i*104729))
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = s.blockMem.Forget(b.ID)
		}()
	}
	wg.Wait()
	blocks, err := s.blockMem.Store().List(memory.TierShort)
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	for _, b := range blocks {
		if b.Label == "tmp" {
			continue
		}
		got++
		if b.Metadata["n"] == "" || b.CharLimit != 500 || b.ExpiresAt == nil {
			t.Errorf("block without its options: %+v", b)
		}
	}
	if got != n {
		t.Errorf("%d facts stored, want %d", got, n)
	}
}
