package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The LLM gets the conversation as the client sent it: a long one keeps its
// system prompt, and a question without an index is not wrapped in a request to
// answer from a context.
func TestChatCompletionsKeepsTheConversation(t *testing.T) {
	var got struct {
		Messages []oaiMessage `json:"messages"`
	}
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Messages = nil
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"fine"},"finish_reason":"stop"}]}`)
	}))
	defer llm.Close()

	s := newProxyTestServer(t)
	s.config.LLMProvider, s.config.LLMModel, s.config.OpenAIBaseURL = "openai", "m", llm.URL

	msgs := []oaiMessage{{Role: "system", Content: "CLIENT PROMPT"}}
	for i := range 15 {
		msgs = append(msgs, oaiMessage{Role: "user", Content: fmt.Sprintf("q%d", i)}, oaiMessage{Role: "assistant", Content: "a"})
	}
	msgs = append(msgs, oaiMessage{Role: "user", Content: "last question"})

	for _, tc := range []struct {
		stream         bool
		operatorPrompt string
		wantSystem     string
	}{
		{false, "", "CLIENT PROMPT"},
		{true, "", "CLIENT PROMPT"},
		{false, "OPERATOR PROMPT", "OPERATOR PROMPT\n\nCLIENT PROMPT"},
	} {
		s.config.SystemPrompt = tc.operatorPrompt
		body, _ := json.Marshal(map[string]any{"model": "gleann/", "messages": msgs, "stream": tc.stream})
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body))))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "fine") {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body)
		}
		if len(got.Messages) != len(msgs) || got.Messages[0].Content != tc.wantSystem {
			t.Fatalf("%+v: sent %d messages, first %+v", tc, len(got.Messages), got.Messages[0])
		}
		if last := got.Messages[len(got.Messages)-1]; last.Content != "last question" {
			t.Errorf("%+v: last message %q", tc, last.Content)
		}
	}
}
