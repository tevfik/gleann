//go:build !windows

package server

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

// When the index directory cannot be read, a delete cannot tell whether the
// index exists: that is a server error with an id to look up in the log, not
// "not found".
func TestDeleteIndexStatErrorIsNotNotFound(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	_, h, cfg := newBuildServer(t)
	buildTagged(t, h, "locked")
	must(t, os.Chmod(cfg.IndexDir, 0))
	t.Cleanup(func() { _ = os.Chmod(cfg.IndexDir, 0o755) })
	w := doJSON(h, http.MethodDelete, "/api/indexes/locked", "", nil)
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "error id") || strings.Contains(w.Body.String(), cfg.IndexDir) {
		t.Errorf("status %d %s, want 500 with an error id and no path", w.Code, w.Body.String())
	}
	must(t, os.Chmod(cfg.IndexDir, 0o755))
	if w := doJSON(h, http.MethodDelete, "/api/indexes/ghost", "", nil); w.Code != http.StatusNotFound {
		t.Errorf("missing index: %d, want 404", w.Code)
	}
}
