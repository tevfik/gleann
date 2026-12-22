package server

import (
	"net/http"
	"strings"
	"testing"
)

// A fact with an unknown tier or an expiry that cannot be parsed used to be
// stored as short-term or without expiry. The request is refused before any
// of its facts is stored.
func TestUnifiedIngestRefusesInvalidTierAndExpiry(t *testing.T) {
	s := unifiedServer(t)
	for name, tc := range map[string]struct{ fact, want string }{
		"tier":       {`{"content":"b","tier":"forever"}`, "facts[1].tier"},
		"expires_in": {`{"content":"b","expires_in":"soon"}`, "facts[1].expires_in"},
	} {
		w := unifiedPost(s, s.handleUnifiedIngest, "/api/memory/ingest", `{"facts":[{"content":"a"},`+tc.fact+`]}`, nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want 400 naming %s", name, w.Code, w.Body.String(), tc.want)
		}
	}
	mgr, err := s.blockManager()
	must(t, err)
	if blocks, err := mgr.List(""); err != nil || len(blocks) != 0 {
		t.Errorf("a refused request stored %v, %v", blocks, err)
	}
	w := unifiedPost(s, s.handleUnifiedIngest, "/api/memory/ingest", `{"facts":[{"content":"a","tier":"Medium","expires_in":"7d"},{"content":"b","tier":"long-term"}]}`, nil)
	if resp := decodeIngest(t, w); w.Code != http.StatusOK || resp.FactsStored != 2 {
		t.Errorf("valid facts: %d %s", w.Code, w.Body.String())
	}
}
