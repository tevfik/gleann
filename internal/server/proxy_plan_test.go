package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// planningLLM answers the request for the plan of a question with plan and keeps the
// system message of every other request, which holds the passages.
type planningLLM struct {
	mu      sync.Mutex
	plan    string
	context string
}

func (f *planningLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Messages []struct {
			Role, Content string
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	defer f.mu.Unlock()
	answer := "ok"
	if last := req.Messages[len(req.Messages)-1].Content; strings.HasPrefix(last, "You prepare a search") {
		answer = f.plan
	} else {
		f.context = ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				f.context += m.Content
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, answer)
}

// TestProxySearchesByItsPlan: the proxy searches a question about a time by the plan of
// its model; when that finds nothing, or the index has no dates, it searches the
// question as typed and tells the model so.
func TestProxySearchesByItsPlan(t *testing.T) {
	llm := &planningLLM{}
	up := httptest.NewServer(llm)
	defer up.Close()
	s, _, _ := newBuildServer(t)
	s.config.ProxyMode, s.config.LLMProvider, s.config.LLMModel, s.config.OpenAIBaseURL = "passthrough", "openai", "llm", up.URL
	buildFormat2DocsIndex(t, s, "bills", map[string]string{
		"2026-08 internet.md": "# Invoice\n\nThe internet invoice of august is 499.\n",
		"2026-10 internet.md": "# Invoice\n\nThe internet invoice of october is 529.\n",
	})
	buildFormat2DocsIndex(t, s, "old", map[string]string{"reminder.md": "# Reminder\n\nThe internet invoice is due.\n"})
	db, err := sql.Open("sqlite", filepath.Join(s.config.IndexDir, "old", "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE passages SET meta = json_remove(meta, '$.date', '$.date_source')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := gleann.UpdateIndexMeta(s.config.IndexDir, "old", func(m *gleann.IndexMeta) { m.Dated = false }); err != nil {
		t.Fatal(err)
	}
	s.invalidateSearcher("old")

	ask := func(indexes, question, plan string) (context, skipped string) {
		t.Helper()
		llm.mu.Lock()
		llm.plan, llm.context = plan, ""
		llm.mu.Unlock()
		body, _ := json.Marshal(map[string]any{"model": "gleann/" + indexes, "messages": []map[string]string{{"role": "user", "content": question}}})
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body))))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", question, w.Code, w.Body)
		}
		llm.mu.Lock()
		defer llm.mu.Unlock()
		skipped, _ = url.QueryUnescape(w.Header().Get("X-Gleann-Skipped-Indexes"))
		return llm.context, skipped
	}
	const newest = `{"query": "internet invoice", "from": "", "to": "", "order": "newest", "ext": []}`

	got, _ := ask("bills", "my latest internet invoice?", newest)
	october, august := strings.Index(got, "(source: 2026-10 internet.md, dated 2026-10-01)"), strings.Index(got, "(source: 2026-08 internet.md, dated 2026-08-01)")
	if october < 0 || august < october || !strings.Contains(got, "Note: They are in the order of the dates of their documents, the newest first") {
		t.Errorf("newest first, with dates, and the model is told:\n%s", got)
	}

	// A plan that limits the documents to a time from which there is none.
	got, _ = ask("bills", "what was the internet invoice in 1923?", `{"query": "internet invoice", "from": "1923", "to": "1923", "order": "", "ext": []}`)
	note := strings.Index(got, "Note: nothing was found with the limits that the question seems to set (dated from 1923 to 1923).")
	if first := strings.Index(got, "[1] (source:"); note < 0 || first < note {
		t.Errorf("the typed question after a note:\n%s", got)
	}

	// An index from before documents had dates is searched as typed, and the model is told.
	got, skipped := ask("old", "my latest internet invoice?", newest)
	if !strings.Contains(got, "Note: the search does not know the dates of these documents") || !strings.Contains(got, "(source: reminder.md)") || skipped != "" {
		t.Errorf("an index without dates: skipped %q\n%s", skipped, got)
	}

	// Among indexes with dates it is left out and named.
	got, skipped = ask("bills,old", "my latest internet invoice?", newest)
	if !strings.Contains(got, "2026-10 internet.md, dated 2026-10-01") || strings.Contains(got, "reminder.md") || strings.Contains(got, "does not know the dates") ||
		!strings.Contains(skipped, `"index":"old"`) || !strings.Contains(skipped, "gleann index rebuild") {
		t.Errorf("an index without dates among others: skipped %q\n%s", skipped, got)
	}
}
