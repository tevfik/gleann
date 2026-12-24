package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/conversations"
)

func tenantReq(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// saveConvs stores one conversation per ID, about the given indexes.
func saveConvs(t *testing.T, convs map[string][]string) *conversations.Store {
	t.Helper()
	t.Setenv("GLEANN_CONVERSATIONS_DIR", t.TempDir())
	st := conversations.DefaultStore()
	for id, idx := range convs {
		must(t, st.Save(&conversations.Conversation{ID: id, Title: "title " + id, Indexes: idx,
			Messages: []conversations.Message{{Role: "user", Content: "text of " + id}}}))
	}
	return st
}

func listedConvs(t *testing.T, w *httptest.ResponseRecorder) map[string]bool {
	t.Helper()
	var out struct {
		Conversations []struct {
			ID string `json:"id"`
		} `json:"conversations"`
	}
	must(t, json.Unmarshal(w.Body.Bytes(), &out))
	ids := map[string]bool{}
	for _, c := range out.Conversations {
		ids[c.ID] = true
	}
	return ids
}

func TestConversationsFollowIndexAccess(t *testing.T) {
	all := map[string][]string{"aa11": {"mine"}, "bb22": {"secret"}, "cc33": {"mine", "secret"}, "dd44": nil, "ee55": {"ghost"}}
	pin := map[string]string{"X-Gleann-Index": "mine"}
	for _, tc := range []struct {
		name    string
		tags    string
		headers map[string]string
	}{{"tags", "team", nil}, {"pin", "", pin}} {
		t.Run(tc.name, func(t *testing.T) {
			_, mux, _ := restrictedFixture(t)
			t.Setenv("GLEANN_TAGS", tc.tags)
			st := saveConvs(t, all)
			got := listedConvs(t, tenantReq(mux, "GET", "/api/conversations", "", tc.headers))
			if len(got) != 1 || !got["aa11"] {
				t.Errorf("list = %v, want only aa11", got)
			}
			if w := tenantReq(mux, "GET", "/api/conversations/aa11", "", tc.headers); w.Code != 200 {
				t.Errorf("own conversation: %d", w.Code)
			}
			for _, id := range []string{"bb22", "cc33", "dd44", "ee55"} {
				missing := tenantReq(mux, "GET", "/api/conversations/zz99", "", tc.headers)
				for _, c := range []struct{ method, ref, body string }{
					{"GET", id, ""}, {"GET", id[:2], ""}, {"GET", "title%20" + id, ""},
					{"DELETE", id, ""}, {"PUT", id, `{"title":"x"}`},
				} {
					w := tenantReq(mux, c.method, "/api/conversations/"+c.ref, c.body, tc.headers)
					if w.Code != missing.Code || strings.Contains(w.Body.String(), "text of") {
						t.Errorf("%s %s: %d %s", c.method, c.ref, w.Code, w.Body.String())
					}
				}
				for _, stream := range []string{"true", "false"} {
					w := tenantReq(mux, "POST", "/api/indexes/mine/ask", `{"question":"q","stream":`+stream+`,"conversation_id":"`+id+`"}`, tc.headers)
					if w.Code != http.StatusNotFound {
						t.Errorf("ask continuing %s: %d %s", id, w.Code, w.Body.String())
					}
				}
			}
			if w := tenantReq(mux, "DELETE", "/api/conversations", "", tc.headers); w.Code != 200 {
				t.Errorf("clear: %d", w.Code)
			}
			for id := range all {
				if _, err := st.Get(id); (err == nil) != (id != "aa11") {
					t.Errorf("after clear: %s: %v", id, err)
				}
			}
		})
	}
	t.Run("unrestricted", func(t *testing.T) {
		_, mux, _ := restrictedFixture(t)
		t.Setenv("GLEANN_TAGS", "")
		saveConvs(t, all)
		if got := listedConvs(t, tenantReq(mux, "GET", "/api/conversations", "", nil)); len(got) != len(all) {
			t.Errorf("list = %v, want all", got)
		}
		for id := range all {
			for _, ref := range []string{id, id[:3], "title%20" + id} {
				if w := tenantReq(mux, "GET", "/api/conversations/"+ref, "", nil); w.Code != 200 {
					t.Errorf("get %s: %d", ref, w.Code)
				}
			}
		}
	})
}

// Changing a conversation takes its full ID.
func TestConversationChangesNeedFullID(t *testing.T) {
	st := saveConvs(t, map[string][]string{"abc1": {"docs"}, "abc2": {"docs"}})
	h := (&Server{}).buildMux()
	for _, ref := range []string{"abc", "a", "title%20abc1"} {
		for method, body := range map[string]string{"DELETE": "", "PUT": `{"title":"renamed"}`} {
			if w := tenantReq(h, method, "/api/conversations/"+ref, body, nil); w.Code != http.StatusNotFound {
				t.Errorf("%s %s: %d", method, ref, w.Code)
			}
		}
	}
	convs, err := st.List()
	if err != nil || len(convs) != 2 || strings.Contains(convs[0].Title+convs[1].Title, "renamed") {
		t.Fatalf("conversations changed: %+v, %v", convs, err)
	}
	if w := tenantReq(h, "GET", "/api/conversations/abc", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("reading an ambiguous prefix: %d", w.Code)
	}
	if w := tenantReq(h, "DELETE", "/api/conversations/abc1", "", nil); w.Code != 200 {
		t.Errorf("delete by id: %d", w.Code)
	}
}

// gleann's own data stays out of reach although it lies below the default root.
func TestClientPathsStayOutOfGleannData(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	t.Setenv("GLEANN_ALLOWED_ROOTS", "")
	home, _ := os.UserHomeDir()
	data := filepath.Join(home, ".gleann")
	index := filepath.Join(home, "store", "indexes")
	s.config.IndexDir = index
	for _, d := range []string{filepath.Join(data, "notes"), filepath.Join(index, "secret"), filepath.Join(home, "docs")} {
		must(t, os.MkdirAll(d, 0o755))
		must(t, os.WriteFile(filepath.Join(d, "a.md"), []byte("# a\n"), 0o644))
	}
	must(t, os.WriteFile(filepath.Join(data, "config.json"), []byte("{}"), 0o600))
	link := filepath.Join(home, "docs", "link")
	symlinked := os.Symlink(data, link) == nil
	refused := []string{data, filepath.Join(data, "memory"), index, filepath.Join(index, "secret")}
	if symlinked {
		refused = append(refused, link)
	}
	for _, p := range refused {
		body, _ := json.Marshal(map[string]string{"path": p})
		if w := postJSON(h, "/api/indexes/x/index-path", string(body)); w.Code != http.StatusForbidden {
			t.Errorf("index-path %s: %d %s", p, w.Code, w.Body.String())
		}
	}
	body, _ := json.Marshal(map[string]any{"docs_root": home, "sources": []string{".gleann/config.json"}})
	if w := postJSON(h, "/api/indexes/x/update", string(body)); w.Code != http.StatusForbidden {
		t.Errorf("update: %d %s", w.Code, w.Body.String())
	}
	if _, err := s.recordedDir(data); err != nil {
		t.Errorf("a recorded absolute directory is the operator's: %v", err)
	}

	// What stays possible: other directories, and a directory below gleann's
	// that the operator allowed by name.
	docs, _ := json.Marshal(map[string]string{"path": filepath.Join(home, "docs")})
	if w := postJSON(h, "/api/indexes/ok/index-path", string(docs)); w.Code != http.StatusOK {
		t.Errorf("docs: %d %s", w.Code, w.Body.String())
	}
	if _, err := s.resolveClientPath(filepath.Join(home, "store"), false); err != nil {
		t.Errorf("a directory around the indexes on an unrestricted server: %v", err)
	}
	if _, err := s.resolveClientPath(filepath.Join(home, "store"), true); err == nil {
		t.Error("a restricted client may index a directory around the indexes")
	}
	t.Setenv("GLEANN_ALLOWED_ROOTS", filepath.Join(data, "notes"))
	if _, err := s.resolveClientPath(filepath.Join(data, "notes", "a.md"), true); err != nil {
		t.Errorf("a directory allowed by name: %v", err)
	}
	t.Setenv("GLEANN_ALLOWED_ROOTS", data)
	if _, err := s.resolveClientPath(filepath.Join(data, "config.json"), false); err == nil {
		t.Error("allowing the whole data directory opens config.json")
	}

	// A shared directory named by GLEANN_CONFIG_DIR: only gleann's entries.
	shared := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(shared, "docs"), 0o755))
	must(t, os.WriteFile(filepath.Join(shared, "config.json.bak"), []byte("{}"), 0o600))
	t.Setenv("GLEANN_CONFIG_DIR", shared)
	t.Setenv("GLEANN_ALLOWED_ROOTS", shared)
	if _, err := s.resolveClientPath(filepath.Join(shared, "docs"), true); err != nil {
		t.Errorf("documents beside the configuration: %v", err)
	}
	if _, err := s.resolveClientPath(filepath.Join(shared, "config.json.bak"), false); err == nil {
		t.Error("a copy of config.json is readable")
	}
	_ = cfg
}

// A symlink that changes after the check does not change what is read.
func TestUpdateReadsTheCheckedPath(t *testing.T) {
	_, h, _ := newBuildServer(t)
	root := t.TempDir()
	t.Setenv("GLEANN_ALLOWED_ROOTS", root)
	real := filepath.Join(root, "real.md")
	must(t, os.WriteFile(real, []byte("x"), 0o644))
	if err := os.Symlink(real, filepath.Join(root, "link.md")); err != nil {
		t.Skip(err)
	}
	var read string
	old := readSourceFile
	readSourceFile = func(p string) ([]byte, error) { read = p; return os.ReadFile(p) }
	defer func() { readSourceFile = old }()
	body, _ := json.Marshal(map[string]any{"docs_root": root, "sources": []string{"link.md"}})
	postJSON(h, "/api/indexes/u/update", string(body))
	if want, _ := filepath.EvalSymlinks(real); read != want {
		t.Errorf("read %q, want the resolved %q", read, want)
	}
}
