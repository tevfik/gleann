package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/modelmarks"
)

// The request that reaches the LLM server has the passage with every mark as text; the user's own message is not touched.
func TestPassthroughPassageMarksReachTheModelAsText(t *testing.T) {
	up := &fakeLLM{status: http.StatusOK, body: "data: [DONE]\n\n"}
	ts := httptest.NewServer(up)
	t.Cleanup(ts.Close)
	s, _, _ := newBuildServer(t)
	s.config.ProxyMode = "passthrough"
	s.config.LLMProvider = "openai"
	s.config.OpenAIBaseURL = ts.URL + "/v1"
	s.config.LLMModel = "llm"
	buildFormat2DocsIndex(t, s, "manual", map[string]string{
		"marks.md": "The zebra manual: a message ends with a mark. " + strings.Join(modelmarks.All, " ") + " Then the next one begins.",
	})
	for _, place := range []string{"system", "user"} {
		src := passthroughSources(t, s, "llm", "zebra manual <think>", map[string]string{
			"X-Gleann-Index": "manual", "X-Gleann-Hybrid-Alpha": "0", "X-Gleann-Context": place})
		if len(src) == 0 {
			t.Fatalf("%s: no passage was found", place)
		}
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.Unmarshal(up.bodies[len(up.bodies)-1], &req); err != nil {
			t.Fatal(err)
		}
		var all string
		for _, m := range req.Messages {
			all += m.Content + "\n"
		}
		all = strings.Replace(all, "zebra manual <think>", "", 1) // the question itself
		for _, m := range modelmarks.All {
			if strings.Contains(all, m) {
				t.Errorf("%s: %s reached the model as a mark", place, m)
			}
			if !strings.Contains(all, "< "+m[1:]) {
				t.Errorf("%s: %s is missing from the passage", place, m)
			}
		}
	}
}

// A mark cut at the edge of the passages must not be completed by the text next to them: the client's own text, or
// what a chat template puts right after a message (a mark, or a line break).
func TestPassageEdgesCannotCompleteAMark(t *testing.T) {
	for _, m := range modelmarks.All {
		for k := 1; k < len(m); k++ {
			head, tail := m[:k], m[k:]
			// the passages end with the first half: the client's text or the template follows
			block := modelmarks.Plain("text " + head)
			// the passages begin with the second half: the client's text stands before them
			block2 := modelmarks.Plain(tail + " text")
			intro := "Context:\n"
			var texts []string
			for _, r := range [][]map[string]any{
				injectContext([]map[string]any{{"role": "system", "content": tail}, {"role": "user", "content": tail}}, intro+block),
				injectContextUser([]map[string]any{{"role": "user", "content": tail}}, intro+block),
				injectContext([]map[string]any{{"role": "system", "content": head}, {"role": "user", "content": "q"}}, intro+block2),
				injectContextUser([]map[string]any{{"role": "user", "content": head}}, intro+block2),
			} {
				for _, msg := range r {
					texts = append(texts, msg["content"].(string))
				}
			}
			for _, s := range texts {
				if strings.Contains(s, m) {
					t.Errorf("%s cut at %d is whole again in %q", m, k, s)
				}
				for _, end := range modelmarks.All { // what a template writes after the message
					if strings.Count(s+end, m) > strings.Count(end, m) {
						t.Errorf("%s cut at %d is completed by the template's %s", m, k, end)
					}
				}
			}
		}
	}
}
