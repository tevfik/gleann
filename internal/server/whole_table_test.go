package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A table that was cut into parts is given to the model whole when parts of it were found and it has room beside the
// other passages: a question about its rows needs all of them, and the best parts left some out.
func TestAFoundTableIsGivenWhole(t *testing.T) {
	t.Setenv("GLEANN_PROXY_CONTEXT_INTRO", "")
	s, _, _ := newBuildServer(t)
	up := &fakeLLM{status: http.StatusOK, body: "data: {}\n\n"}
	llm := httptest.NewServer(up)
	t.Cleanup(llm.Close)
	s.config.ProxyMode, s.config.LLMProvider, s.config.OpenAIBaseURL, s.config.LLMModel = "passthrough", "openai", llm.URL+"/v1", "llm"
	s.config.SearchConfig.HybridAlpha = 0
	s.config.ChunkConfig.ChunkSize, s.config.ChunkConfig.MaxTokens = 60, 0

	var table strings.Builder
	table.WriteString("Boat;Length;Harbour;Paid until\n")
	for i := range 40 {
		fmt.Fprintf(&table, "boat-%02d;%d m;harbour;2027-%02d-15\n", i, 6+i%9, 1+i%12)
	}
	buildFormat2DocsIndex(t, s, "boats", map[string]string{"boats.csv": table.String(), "note.md": "# Note\n\nEvery boat in the harbour has a number.\n"})

	ask := func(maxChars string) (context string, sources int) {
		t.Helper()
		up.mu.Lock()
		up.bodies = nil
		up.mu.Unlock()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"gleann/boats","messages":[{"role":"user","content":"which boat in the harbour is paid until June"}]}`))
		req.Header.Set("X-Gleann-Top-K", "4")
		req.Header.Set("X-Gleann-Max-Context-Chars", maxChars)
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, req)
		up.mu.Lock()
		defer up.mu.Unlock()
		if w.Code != http.StatusOK || len(up.bodies) != 1 {
			t.Fatalf("proxy: %d %s, %d requests", w.Code, w.Body, len(up.bodies))
		}
		var sent struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		if err := json.Unmarshal(up.bodies[0], &sent); err != nil {
			t.Fatal(err)
		}
		return sent.Messages[0].Content, strings.Count(sent.Messages[0].Content, "(source: ")
	}
	rows := func(context string) (n int) {
		last := -1
		for i := range 40 {
			at := strings.Index(context, fmt.Sprintf("| boat-%02d |", i))
			if at < 0 {
				continue
			}
			if n++; at < last {
				t.Errorf("boat-%02d stands before the row above it", i)
			}
			last = at
		}
		return n
	}

	whole, _ := ask("4000")
	if n := rows(whole); n != 40 {
		t.Errorf("%d of 40 rows with room for all:\n%s", n, whole)
	}
	if n := strings.Count(whole, "| Boat | Length |"); n != 1 {
		t.Errorf("the names of the columns stand there %d times", n)
	}
	parts, sources := ask("1500")
	if n := strings.Count(parts, "| boat-"); n == 0 || n >= 40 || sources < 2 {
		t.Errorf("%d rows in %d passages without room for all, want some parts:\n%s", n, sources, parts)
	}
}
