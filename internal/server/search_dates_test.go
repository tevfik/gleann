package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// TestSearchByDate: date_from, date_to and order of a search, over one index and
// over several.
func TestSearchByDate(t *testing.T) {
	s, _, _ := newBuildServer(t)
	buildFormat2DocsIndex(t, s, "bills", map[string]string{
		"2026-08 internet.md": "# Invoice\n\nThe internet invoice of august is 499.\n",
		"2026-10 internet.md": "# Invoice\n\nThe internet invoice of october is 529.\n",
		"2026-12 gas.md":      "# Invoice\n\nThe gas invoice of december is 900.\n",
	})
	buildFormat2DocsIndex(t, s, "notes", map[string]string{
		"2026-11-05 reminder.md": "# Reminder\n\nThe internet invoice is due.\n",
	})
	sources := func(t *testing.T, handler http.HandlerFunc, name, body string, status int) []string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(body))
		req.SetPathValue("name", name)
		w := httptest.NewRecorder()
		handler(w, req)
		if w.Code != status {
			t.Fatalf("%s: status %d, want %d: %s", body, w.Code, status, w.Body)
		}
		var got struct {
			Results []struct {
				Metadata map[string]any `json:"metadata"`
			} `json:"results"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		var out []string
		for _, r := range got.Results {
			out = append(out, r.Metadata["source"].(string)+" "+r.Metadata["date"].(string)+" "+r.Metadata["date_source"].(string))
		}
		return out
	}
	one := func(body string, status int) []string {
		t.Helper()
		return sources(t, s.handleSearch, "bills", body, status)
	}
	if got := one(`{"query":"internet invoice","order":"newest","top_k":2}`, 200); len(got) != 2 || got[0] != "2026-10 internet.md 2026-10-01 name" || got[1] != "2026-08 internet.md 2026-08-01 name" {
		t.Errorf("newest: %v", got)
	}
	if got := one(`{"query":"","order":"oldest","top_k":1}`, 200); len(got) != 1 || got[0] != "2026-08 internet.md 2026-08-01 name" {
		t.Errorf("no query, oldest: %v", got)
	}
	if got := one(`{"query":"invoice","date_from":"2026-09","date_to":"2026-11"}`, 200); len(got) != 1 || !strings.HasPrefix(got[0], "2026-10 internet.md") {
		t.Errorf("from September to November: %v", got)
	}
	for _, bad := range []string{
		`{"query":"invoice","date_from":"last month"}`, `{"query":"invoice","date_to":"15.10.2026"}`, `{"query":"invoice","order":"latest"}`,
		`{"query":"invoice","date_from":"2026-12","date_to":"2026-01"}`, `{"query":""}`,
	} {
		one(bad, 400)
	}
	got := sources(t, s.handleMultiSearch, "", `{"indexes":["bills","notes"],"query":"internet invoice","order":"newest","top_k":2}`, 200)
	if len(got) != 2 || !strings.HasPrefix(got[0], "2026-11-05 reminder.md 2026-11-05") || !strings.HasPrefix(got[1], "2026-10 internet.md") {
		t.Errorf("newest of two indexes: %v", got)
	}
	sources(t, s.handleMultiSearch, "", `{"indexes":["bills","notes"],"query":"invoice","date_from":"soon"}`, 400)

	// An index built before documents had dates: a search by date names the fix, and
	// a search over several indexes leaves that index out and says so.
	db, err := sql.Open("sqlite", filepath.Join(s.config.IndexDir, "notes", "notes.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE passages SET meta = json_remove(meta, '$.date', '$.date_source')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := gleann.UpdateIndexMeta(s.config.IndexDir, "notes", func(m *gleann.IndexMeta) { m.Dated = false }); err != nil {
		t.Fatal(err)
	}
	s.invalidateSearcher("notes")
	post := func(handler http.HandlerFunc, name, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader(body))
		req.SetPathValue("name", name)
		w := httptest.NewRecorder()
		handler(w, req)
		return w.Code, w.Body.String()
	}
	const fix = "gleann index rebuild notes"
	if code, body := post(s.handleSearch, "notes", `{"query":"invoice","order":"newest"}`); code != http.StatusConflict || !strings.Contains(body, fix) {
		t.Errorf("by date without dates: %d %s", code, body)
	}
	if code, body := post(s.handleSearch, "notes", `{"query":"invoice"}`); code != http.StatusOK {
		t.Errorf("without dates, not by date: %d %s", code, body)
	}
	if code, body := post(s.handleMultiSearch, "", `{"indexes":["notes"],"query":"invoice","order":"newest"}`); code != http.StatusConflict || !strings.Contains(body, fix) {
		t.Errorf("several indexes, none with dates: %d %s", code, body)
	}
	code, body := post(s.handleMultiSearch, "", `{"indexes":["bills","notes"],"query":"internet invoice","order":"newest","top_k":2}`)
	if code != http.StatusOK || !strings.Contains(body, fix) || !strings.Contains(body, "2026-10 internet.md") || strings.Contains(body, "reminder.md") {
		t.Errorf("several indexes, one without dates: %d %s", code, body)
	}
}
