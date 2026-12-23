package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/openaichat"
)

func TestOllamaStream_ThinkingTokensGoToHandlerOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"message":{"role":"assistant","thinking":"let me "},"done":false}`)
		fmt.Fprintln(w, `{"message":{"role":"assistant","thinking":"think"},"done":false}`)
		fmt.Fprintln(w, `{"message":{"role":"assistant","content":"42"},"done":false}`)
		fmt.Fprintln(w, `{"message":{"role":"assistant"},"done":true}`)
	}))
	defer srv.Close()

	c := NewChat(nil, ChatConfig{Provider: LLMOllama, Model: "m", BaseURL: srv.URL})
	var think, answer strings.Builder
	c.SetThinkingHandler(func(s string) { think.WriteString(s) })
	if err := c.chatOllamaStream(context.Background(), []ChatMessage{{Role: "user", Content: "q"}}, func(s string) { answer.WriteString(s) }); err != nil {
		t.Fatal(err)
	}
	if think.String() != "let me think" || answer.String() != "42" {
		t.Errorf("think=%q answer=%q", think.String(), answer.String())
	}

	// Without a handler the reasoning is dropped, as before.
	c.SetThinkingHandler(nil)
	answer.Reset()
	if err := c.chatOllamaStream(context.Background(), nil, func(s string) { answer.WriteString(s) }); err != nil || answer.String() != "42" {
		t.Errorf("answer=%q err=%v", answer.String(), err)
	}
}

func TestResultsHandler_FiresBeforeGeneration(t *testing.T) {
	want := []SearchResult{{Text: "x", Score: 1}}
	c := NewChat(stubSearcher{want}, ChatConfig{Provider: LLMMock, Model: "m"})
	var order []string
	c.SetResultsHandler(func(r []SearchResult) { order = append(order, fmt.Sprintf("results:%d", len(r))) })
	if _, err := c.AskStream(context.Background(), "q", func(string) {
		if len(order) == 0 || order[len(order)-1] != "token" {
			order = append(order, "token")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "results:1,token" {
		t.Errorf("order = %v", order)
	}
}

type stubSearcher struct{ r []SearchResult }

func (s stubSearcher) Search(ctx context.Context, q string, opts ...SearchOption) ([]SearchResult, error) {
	return s.r, nil
}
func (s stubSearcher) Close() error { return nil }

// replyWith serves the same body to every request and keeps the last request.
func replyWith(t *testing.T, contentType, body string) (*httptest.Server, *map[string]any) {
	t.Helper()
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = nil
		_ = json.NewDecoder(r.Body).Decode(&last)
		w.Header().Set("Content-Type", contentType)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &last
}

func TestOpenAI_ThinkSettingIsSent(t *testing.T) {
	off := false
	msgs := []ChatMessage{{Role: "user", Content: "q"}}
	srv, last := replyWith(t, "application/json", `{"choices":[{"message":{"content":"42"},"finish_reason":"stop"}]}`)
	c := NewChat(nil, ChatConfig{Provider: LLMOpenAI, Model: "m", BaseURL: srv.URL, Think: &off, MaxTokens: -1})
	check := func(call string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		kw, _ := (*last)["chat_template_kwargs"].(map[string]any)
		if kw["enable_thinking"] != false {
			t.Errorf("%s: thinking not switched off: %v", call, *last)
		}
		if _, sent := (*last)["max_tokens"]; sent {
			t.Errorf("%s: sent max_tokens for no limit: %v", call, *last)
		}
		if temp, sent := (*last)["temperature"]; !sent || temp != 0.0 {
			t.Errorf("%s: temperature 0 not sent: %v", call, *last)
		}
	}
	_, err := c.chatOpenAI(context.Background(), msgs)
	check("chat", err)
	check("stream", c.chatOpenAIStream(context.Background(), msgs, func(string) {}))
}

func TestOpenAIStream_ThinkingTokensGoToHandlerOnly(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		srv, _ := replyWith(t, "text/event-stream", `data: {"choices":[{"delta":{"`+field+`":"hmm"}}]}

data: {"choices":[{"delta":{"content":"42"}}]}

data: {"choices":[{"delta":{},"finish_reason":"stop"}]}

data: [DONE]
`)
		c := NewChat(nil, ChatConfig{Provider: LLMOpenAI, Model: "m", BaseURL: srv.URL})
		var think, answer strings.Builder
		c.SetThinkingHandler(func(s string) { think.WriteString(s) })
		if err := c.chatOpenAIStream(context.Background(), nil, func(s string) { answer.WriteString(s) }); err != nil {
			t.Fatal(err)
		}
		if think.String() != "hmm" || answer.String() != "42" {
			t.Errorf("%s: think=%q answer=%q", field, think.String(), answer.String())
		}
	}
}

func TestLimitUsedUpByThinkingIsAnError(t *testing.T) {
	cases := []struct {
		name, contentType, body string
		provider                LLMProvider
		stream                  bool
	}{
		{"openai", "application/json", `{"choices":[{"message":{"content":"","reasoning_content":"hmm"},"finish_reason":"length"}]}`, LLMOpenAI, false},
		{"openai stream", "text/event-stream", "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"hmm\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n", LLMOpenAI, true},
		{"openai stream answered as json", "application/json", `{"choices":[{"message":{"content":null,"reasoning":"hmm"},"finish_reason":"length"}]}`, LLMOpenAI, true},
		{"ollama", "application/json", `{"message":{"content":"","thinking":"hmm"},"done":true,"done_reason":"length"}`, LLMOllama, false},
		{"ollama stream", "application/x-ndjson", `{"message":{"thinking":"hmm"}}` + "\n" + `{"message":{},"done":true,"done_reason":"length"}` + "\n", LLMOllama, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := replyWith(t, tc.contentType, tc.body)
			c := NewChat(nil, ChatConfig{Provider: tc.provider, Model: "m", BaseURL: srv.URL})
			var err error
			if tc.stream {
				err = c.chatStream(context.Background(), nil, func(string) {})
			} else {
				_, err = c.chat(context.Background(), nil)
			}
			if !errors.Is(err, openaichat.ErrOnlyThought) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestStreamErrorAfterStartIsReported(t *testing.T) {
	for _, tc := range []struct {
		provider LLMProvider
		body     string
	}{
		{LLMOpenAI, "data: {\"choices\":[{\"delta\":{\"content\":\"par\"}}]}\n\ndata: {\"error\":{\"message\":\"out of memory\"}}\n\n"},
		{LLMOllama, `{"message":{"content":"par"}}` + "\n" + `{"error":"out of memory"}` + "\n"},
	} {
		srv, _ := replyWith(t, "text/event-stream", tc.body)
		c := NewChat(nil, ChatConfig{Provider: tc.provider, Model: "m", BaseURL: srv.URL})
		err := c.chatStream(context.Background(), nil, func(string) {})
		if err == nil || !strings.Contains(err.Error(), "out of memory") {
			t.Errorf("%s: err = %v", tc.provider, err)
		}
	}
}

// Some chat templates refuse a system message that is not the first message,
// so memories and summaries must not become messages of their own.
func TestSystemMessagesAreSentAsOne(t *testing.T) {
	msgs := []ChatMessage{
		{Role: "system", Content: "PROMPT"}, {Role: "system", Content: "MEMORY"},
		{Role: "user", Content: "q1"}, {Role: "assistant", Content: "a1"},
		{Role: "system", Content: "LATE"}, {Role: "user", Content: "q2"},
	}
	const all = "PROMPT\n\nMEMORY\n\nLATE"
	roles := func(body map[string]any) (roles []string, first string) {
		for i, m := range body["messages"].([]any) {
			mm := m.(map[string]any)
			roles = append(roles, mm["role"].(string))
			if i == 0 {
				first = mm["content"].(string)
			}
		}
		return roles, first
	}

	srv, last := replyWith(t, "application/json", `{"choices":[{"message":{"content":"ok"}}],"content":[{"type":"text","text":"ok"}]}`)
	c := NewChat(nil, ChatConfig{Provider: LLMOpenAI, Model: "m", BaseURL: srv.URL})
	send := map[string]func() error{
		"chat":   func() error { _, err := c.Complete(context.Background(), msgs); return err },
		"stream": func() error { return c.CompleteStream(context.Background(), msgs, func(string) {}) },
	}
	for name, f := range send {
		if err := f(); err != nil {
			t.Fatal(err)
		}
		if r, first := roles(*last); strings.Join(r, ",") != "system,user,assistant,user" || first != all {
			t.Errorf("openai %s: roles %v, system %q", name, r, first)
		}
	}
	if msgs[1].Content != "MEMORY" || len(msgs) != 6 {
		t.Error("the caller's messages were changed")
	}

	c.config.Provider = LLMAnthropic
	if err := send["stream"](); err != nil {
		t.Fatal(err)
	}
	if r, _ := roles(*last); strings.Join(r, ",") != "user,assistant,user" || (*last)["system"] != all {
		t.Errorf("anthropic stream: roles %v, system %q", r, (*last)["system"])
	}
}
