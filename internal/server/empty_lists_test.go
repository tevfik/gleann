package server

import (
	"net/http"
	"strings"
	"testing"
)

// Empty lists are [] in the answers, not null.
func TestEmptyListsAreNotNull(t *testing.T) {
	_, h, _ := newBuildServer(t)
	if w := doJSON(h, http.MethodGet, "/api/indexes", "", nil); !strings.Contains(w.Body.String(), `"indexes":[]`) {
		t.Errorf("no indexes: %s", w.Body.String())
	}
	buildTagged(t, h, "x")
	if w := postJSON(h, "/api/indexes/x/update", `{"items":[{"text":"more"}]}`); !strings.Contains(w.Body.String(), `"updated_sources":[]`) {
		t.Errorf("update without sources: %s", w.Body.String())
	}
}
