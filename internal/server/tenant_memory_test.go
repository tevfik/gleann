package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/pkg/memory"
)

// memoryFixture is restrictedFixture with one block in every scope that
// matters. The content of a block is "fact <scope>".
func memoryFixture(t *testing.T, tags string) (*Server, http.Handler) {
	t.Helper()
	s, mux, _ := restrictedFixture(t)
	t.Setenv("GLEANN_TAGS", tags)
	st, err := memory.OpenStore(t.TempDir() + "/memory.db")
	must(t, err)
	s.blockMem = memory.NewManager(st)
	t.Cleanup(func() { s.closeBlockMem() })
	for _, scope := range []string{"", "mine", "project:mine", "secret", "project:secret", "secret/feature", "SECRET",
		"corrupt", "project:ghost", "github.com/org/repo"} {
		_, err := s.blockMem.RememberBlock(&memory.Block{Tier: memory.TierLong, Scope: scope, Content: "fact " + scope})
		must(t, err)
	}
	must(t, st.SaveSummary(&memory.Summary{ConversationID: "c", Content: "summary of a conversation"}))
	return s, mux
}

func scopesOf(t *testing.T, w *httptest.ResponseRecorder, key string) []string {
	t.Helper()
	var out map[string]json.RawMessage
	must(t, json.Unmarshal(w.Body.Bytes(), &out))
	var blocks []memory.Block
	must(t, json.Unmarshal(out[key], &blocks))
	var scopes []string
	for _, b := range blocks {
		scopes = append(scopes, b.Scope)
	}
	slices.Sort(scopes)
	return scopes
}

func TestMemoryBlocksFollowTags(t *testing.T) {
	visible := []string{"", "github.com/org/repo", "mine", "project:mine"}
	s, mux := memoryFixture(t, "team")
	for _, path := range []string{"/api/blocks", "/api/blocks?scope=all", "/api/blocks/search?q=fact"} {
		if got := scopesOf(t, tenantReq(mux, "GET", path, "", nil), "blocks"); !slices.Equal(got, visible) {
			t.Errorf("%s: scopes %q, want %q", path, got, visible)
		}
	}
	if got := scopesOf(t, tenantReq(mux, "GET", "/api/blocks?scope=secret", "", nil), "blocks"); !slices.Equal(got, []string{""}) {
		t.Errorf("a forbidden scope lists %q", got)
	}
	w := tenantReq(mux, "GET", "/api/blocks/context", "", nil)
	if b := w.Body.String(); strings.Contains(b, "fact secret") || strings.Contains(b, "summary of") || !strings.Contains(b, "fact mine") {
		t.Errorf("context: %s", b)
	}
	if w := tenantReq(mux, "GET", "/api/blocks/stats", "", nil); !strings.Contains(w.Body.String(), `"total_count":4`) {
		t.Errorf("stats: %s", w.Body.String())
	}
	if w := tenantReq(mux, "POST", "/api/memory/recall", `{"query":"fact","layers":["blocks"],"top_k":50}`, nil); strings.Contains(w.Body.String(), "secret") {
		t.Errorf("recall: %s", w.Body.String())
	}
	out, err := s.a2aMemoryHandler(a2a.SkillContext{Query: "recall fact"})
	if err != nil || strings.Contains(strings.ToLower(out), "secret") || !strings.Contains(out, "fact mine") {
		t.Errorf("A2A: %q, %v", out, err)
	}

	for _, c := range []struct{ path, body string }{
		{"/api/blocks", `{"content":"x","scope":"secret"}`}, {"/api/blocks", `{"content":"x","scope":"project:nope"}`},
		{"/api/blocks/failures", `{"command":"x","error":"y","scope":"secret"}`},
		{"/api/memory/ingest", `{"facts":[{"content":"x"}],"project":"secret"}`},
		{"/api/memory/ingest", `{"facts":[{"content":"x"}],"scope":"project:secret"}`},
		{"/api/memory/recall", `{"query":"fact","project":"secret"}`}, {"/api/memory/recall", `{"query":"fact","project":"nope"}`},
	} {
		if w := tenantReq(mux, "POST", c.path, c.body, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", c.path, c.body, w.Code, w.Body.String())
		}
	}
	if w := tenantReq(mux, "POST", "/api/blocks", `{"content":"new","scope":"mine"}`, nil); w.Code != http.StatusCreated {
		t.Errorf("own scope: %d %s", w.Code, w.Body.String())
	}

	// Deleting leaves the memory of others alone.
	all, err := s.blockMem.List("")
	must(t, err)
	for _, b := range all {
		if strings.Contains(strings.ToLower(b.Scope), "secret") {
			for _, ref := range []string{b.ID, b.ID[:8]} {
				if w := tenantReq(mux, "DELETE", "/api/blocks/"+ref, "", nil); w.Code != http.StatusNotFound {
					t.Errorf("delete %s: %d", b.Scope, w.Code)
				}
			}
		}
	}
	if w := tenantReq(mux, "DELETE", "/api/blocks/fact%20secret?all=true", "", nil); w.Code != http.StatusNotFound {
		t.Errorf("delete by content: %d %s", w.Code, w.Body.String())
	}
	tenantReq(mux, "POST", "/api/blocks/compact?min_validity=5", "", nil)
	tenantReq(mux, "DELETE", "/api/blocks", "", nil)
	left, err := s.blockMem.List("")
	must(t, err)
	if len(left) != 6 {
		t.Errorf("%d blocks left, want the 6 of others: %+v", len(left), left)
	}
}

func TestPinnedDeletesStayInTheTarget(t *testing.T) {
	pin := map[string]string{"X-Gleann-Target": "mine"}
	left := func(s *Server) []string {
		blocks, err := s.blockMem.List("")
		must(t, err)
		var scopes []string
		for _, b := range blocks {
			scopes = append(scopes, b.Scope)
		}
		return scopes
	}
	for _, tc := range []struct {
		method, path string
		headers      map[string]string
	}{
		{"DELETE", "/api/blocks", pin}, {"DELETE", "/api/blocks?tier=long", pin}, {"DELETE", "/api/blocks", map[string]string{"X-Gleann-Index": "mine"}},
		{"DELETE", "/api/blocks?target=mine", nil}, {"DELETE", "/api/blocks?scope=mine", nil},
		{"POST", "/api/blocks/compact?min_validity=5", pin}, {"DELETE", "/api/blocks/fact?all=true", pin},
	} {
		s, mux := memoryFixture(t, "")
		w := tenantReq(mux, tc.method, tc.path, "", tc.headers)
		got := left(s)
		if w.Code != 200 || len(got) != 8 || slices.Contains(got, "mine") || slices.Contains(got, "project:mine") {
			t.Errorf("%s %s %v: %d, left %q", tc.method, tc.path, tc.headers, w.Code, got)
		}
	}
	s, mux := memoryFixture(t, "")
	blocks, err := s.blockMem.List("")
	must(t, err)
	for _, b := range blocks {
		want := http.StatusNotFound
		if b.Scope == "mine" || b.Scope == "project:mine" {
			want = 200
		}
		if w := tenantReq(mux, "DELETE", "/api/blocks/"+b.ID, "", pin); w.Code != want {
			t.Errorf("delete a block of %q: %d, want %d", b.Scope, w.Code, want)
		}
	}
	for _, path := range []string{"/api/blocks?scope=secret", "/api/blocks?scope=all", "/api/blocks?target=secret"} {
		if w := tenantReq(mux, "DELETE", path, "", pin); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	if w := tenantReq(mux, "GET", "/api/blocks/stats", "", pin); !strings.Contains(w.Body.String(), `"total_count":0`) {
		t.Errorf("stats of an empty target: %s", w.Body.String())
	}
}

// Without tags or a target, everything is one user's.
func TestUnrestrictedMemoryIsWhole(t *testing.T) {
	s, mux := memoryFixture(t, "")
	if got := scopesOf(t, tenantReq(mux, "GET", "/api/blocks", "", nil), "blocks"); len(got) != 10 {
		t.Errorf("list: %q", got)
	}
	if b := tenantReq(mux, "GET", "/api/blocks/context", "", nil).Body.String(); !strings.Contains(b, "fact secret") || !strings.Contains(b, "summary of") {
		t.Errorf("context: %s", b)
	}
	if b := tenantReq(mux, "GET", "/api/blocks/stats", "", nil).Body.String(); !strings.Contains(b, `"total_count":10`) || strings.Contains(b, `"disk_size_bytes":0`) {
		t.Errorf("stats: %s", b)
	}
	if w := tenantReq(mux, "DELETE", "/api/blocks", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"cleared":10`) {
		t.Errorf("clear: %s", w.Body.String())
	}
	if left, _ := s.blockMem.List(""); len(left) != 0 {
		t.Errorf("%d blocks left", len(left))
	}
}
