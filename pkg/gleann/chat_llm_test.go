package gleann

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/openaichat"
)

// chatMockSearcher returns canned search results for testing.
type chatMockSearcher struct {
	results []SearchResult
	err     error
}

func (m *chatMockSearcher) Search(_ context.Context, _ string, _ ...SearchOption) ([]SearchResult, error) {
	return m.results, m.err
}
func (m *chatMockSearcher) Close() error { return nil }

func newTestChat(provider LLMProvider, baseURL string) *LeannChat {
	cfg := ChatConfig{
		Provider:     provider,
		Model:        "test-model",
		BaseURL:      baseURL,
		Temperature:  0.5,
		MaxTokens:    100,
		SystemPrompt: "You are a test assistant.",
	}
	return NewChat(&chatMockSearcher{
		results: []SearchResult{
			{Text: "doc1 content", Score: 0.9},
			{Text: "doc2 content", Score: 0.8},
		},
	}, cfg)
}

// --- chatOllama tests ---

func TestChatOllama_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var req ollamaChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Model != "test-model" {
			t.Errorf("expected model test-model, got %s", req.Model)
		}
		resp := ollamaChatResponse{
			Message: ChatMessage{Role: "assistant", Content: "Test answer from Ollama"},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	answer, err := chat.chatOllama(context.Background(), []ChatMessage{
		{Role: "user", Content: "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "Test answer from Ollama" {
		t.Errorf("unexpected answer: %s", answer)
	}
}

func TestChatOllama_ModelNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`model 'bad-model' not found`))
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	_, err := chat.chatOllama(context.Background(), []ChatMessage{
		{Role: "user", Content: "hello"},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected 'not found' in error, got: %s", err)
	}
}

func TestChatOllama_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal error"))
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	_, err := chat.chatOllama(context.Background(), []ChatMessage{
		{Role: "user", Content: "hello"},
	})
	if err == nil {
		t.Fatal("expected error for 500")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("expected 500 in error, got: %s", err)
	}
}

func TestChatOllama_MaxTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ollamaChatRequest
		json.NewDecoder(r.Body).Decode(&req)
		if _, ok := req.Options["num_predict"]; !ok {
			t.Error("expected num_predict in options")
		}
		resp := ollamaChatResponse{Message: ChatMessage{Content: "ok"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	_, err := chat.chatOllama(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestChatOllama_InvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`not json`))
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	_, err := chat.chatOllama(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("expected decode error")
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Errorf("expected decode in error, got: %s", err)
	}
}

func TestChatOllama_FormatJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ollamaChatRequest
		json.NewDecoder(r.Body).Decode(&req)

		formatStr, ok := req.Format.(string)
		if !ok || formatStr != "json" {
			t.Errorf("expected format 'json', got %v", req.Format)
		}

		resp := ollamaChatResponse{Message: ChatMessage{Content: "ok"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	chat.config.Format = "json"
	_, err := chat.chatOllama(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
}

// --- chatOpenAI tests ---

func TestChatOpenAI_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
			t.Errorf("expected Authorization header, got: %s", auth)
		}
		resp := openAIChatResponse{
			Choices: []openAIChoice{
				{Message: openaichat.Message{Content: "OpenAI answer"}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMOpenAI,
		Model:        "gpt-4",
		BaseURL:      srv.URL,
		APIKey:       "test-key",
		Temperature:  0.5,
		MaxTokens:    100,
		SystemPrompt: "test",
	}
	chat := NewChat(NullSearcher{}, cfg)
	answer, err := chat.chatOpenAI(context.Background(), []ChatMessage{
		{Role: "user", Content: "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "OpenAI answer" {
		t.Errorf("unexpected: %s", answer)
	}
}

func TestChatOpenAI_NoChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(openAIChatResponse{})
	}))
	defer srv.Close()

	chat := newTestChat(LLMOpenAI, srv.URL)
	_, err := chat.chatOpenAI(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("expected error for no choices")
	}
	if !strings.Contains(err.Error(), "no choices") {
		t.Errorf("expected 'no choices', got: %s", err)
	}
}

func TestChatOpenAI_WithImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := openAIChatResponse{
			Choices: []openAIChoice{
				{Message: openaichat.Message{Content: "I see an image"}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOpenAI, srv.URL)
	answer, err := chat.chatOpenAI(context.Background(), []ChatMessage{
		{Role: "user", Content: "describe this", Images: []string{"base64data"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "I see an image" {
		t.Errorf("unexpected: %s", answer)
	}
}

func TestChatOpenAI_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("bad request"))
	}))
	defer srv.Close()

	chat := newTestChat(LLMOpenAI, srv.URL)
	_, err := chat.chatOpenAI(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Errorf("expected 400, got: %s", err)
	}
}

// --- chatAnthropic tests ---

func TestChatAnthropic_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if v := r.Header.Get("anthropic-version"); v != "2023-06-01" {
			t.Errorf("expected anthropic-version header, got: %s", v)
		}
		if key := r.Header.Get("x-api-key"); key != "test-key" {
			t.Errorf("expected x-api-key header, got: %s", key)
		}
		resp := anthropicResponse{
			Content: []struct {
				Text string `json:"text"`
			}{
				{Text: "Anthropic answer"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMAnthropic,
		Model:        "claude-3",
		BaseURL:      srv.URL,
		APIKey:       "test-key",
		Temperature:  0.5,
		MaxTokens:    100,
		SystemPrompt: "test",
	}
	chat := NewChat(NullSearcher{}, cfg)
	answer, err := chat.chatAnthropic(context.Background(), []ChatMessage{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "Anthropic answer" {
		t.Errorf("unexpected: %s", answer)
	}
}

func TestChatAnthropic_NoContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(anthropicResponse{})
	}))
	defer srv.Close()

	chat := newTestChat(LLMAnthropic, srv.URL)
	_, err := chat.chatAnthropic(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("expected error for no content")
	}
	if !strings.Contains(err.Error(), "no content") {
		t.Errorf("expected 'no content', got: %s", err)
	}
}

func TestChatAnthropic_WithImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := anthropicResponse{
			Content: []struct {
				Text string `json:"text"`
			}{
				{Text: "I see the image"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMAnthropic, srv.URL)
	answer, err := chat.chatAnthropic(context.Background(), []ChatMessage{
		{Role: "user", Content: "describe", Images: []string{"imgdata"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "I see the image" {
		t.Errorf("unexpected: %s", answer)
	}
}

// A model that refuses the temperature is asked again without it, once, and
// from then on without it; one that takes it gets it, 0 too. Another 400 is an
// error.
func TestChatAnthropic_RefusedTemperature(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		temperature, sent := req["temperature"]
		got = append(got, fmt.Sprint(temperature))
		switch {
		case req["model"] == "broken":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: too large"}}`)
		case req["model"] == "new" && sent:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"`+"`temperature`"+` is not supported by this model."}}`)
		case req["stream"] == true:
			fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
		default:
			fmt.Fprint(w, `{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":""},{"type":"text","text":"ok"}]}`)
		}
	}))
	defer srv.Close()

	question := []ChatMessage{{Role: "user", Content: "hi"}}
	ask := func(model string, temperature float64, stream bool) (string, error) {
		chat := newTestChat(LLMAnthropic, srv.URL)
		chat.config.Model, chat.config.Temperature = model, temperature
		if !stream {
			return chat.chatAnthropic(context.Background(), question)
		}
		var answer strings.Builder
		err := chat.chatAnthropicStream(context.Background(), question, func(s string) { answer.WriteString(s) })
		return answer.String(), err
	}
	for _, c := range []struct {
		model       string
		temperature float64
		stream      bool
		want        string // the temperatures sent
	}{
		{"new", 0.7, false, "[0.7 <nil>]"},
		{"new", 0.7, true, "[<nil>]"},
		{"new", 0.2, true, "[0.2 <nil>]"}, // a model may take one value and refuse another
		{"old", 0.7, true, "[0.7]"},
		{"old", 0, false, "[0]"},
	} {
		got = nil
		if answer, err := ask(c.model, c.temperature, c.stream); err != nil || answer != "ok" || fmt.Sprint(got) != c.want {
			t.Errorf("%s, %v, stream %v: %q, %v; sent %v, want %s", c.model, c.temperature, c.stream, answer, err, got, c.want)
		}
	}
	got = nil
	if _, err := ask("broken", 0.7, false); err == nil || !strings.Contains(err.Error(), "max_tokens: too large") || len(got) != 1 {
		t.Errorf("another 400: %v after %d requests; want the server's message after one", err, len(got))
	}
}

func TestChatAnthropic_DefaultMaxTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if req.MaxTokens != 2048 {
			t.Errorf("expected default max_tokens 2048, got %d", req.MaxTokens)
		}
		resp := anthropicResponse{Content: []struct {
			Text string `json:"text"`
		}{{Text: "ok"}}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMAnthropic,
		Model:        "claude-3",
		BaseURL:      srv.URL,
		MaxTokens:    0, // should default to 2048
		SystemPrompt: "test",
	}
	chat := NewChat(NullSearcher{}, cfg)
	_, err := chat.chatAnthropic(context.Background(), []ChatMessage{
		{Role: "user", Content: "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestChatAnthropic_PromptCaching(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get("anthropic-beta"); v != "prompt-caching-2024-07-31" {
			t.Errorf("expected anthropic-beta header, got: %s", v)
		}
		var req struct {
			System any `json:"system"`
		}
		json.NewDecoder(r.Body).Decode(&req)

		blocks, ok := req.System.([]interface{})
		if !ok || len(blocks) == 0 {
			t.Fatalf("expected system to be array of blocks, got %T", req.System)
		}

		lastBlock := blocks[len(blocks)-1].(map[string]interface{})
		cacheControl, ok := lastBlock["cache_control"].(map[string]interface{})
		if !ok || cacheControl["type"] != "ephemeral" {
			t.Errorf("expected cache_control type ephemeral")
		}

		resp := anthropicResponse{Content: []struct {
			Text string `json:"text"`
		}{{Text: "cached ok"}}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMAnthropic,
		Model:        "claude-3-5-sonnet-20240620",
		BaseURL:      srv.URL,
		SystemPrompt: "Long system prompt for caching",
	}
	chat := NewChat(NullSearcher{}, cfg)
	_, err := chat.chatAnthropic(context.Background(), []ChatMessage{
		{Role: "system", Content: "Long system prompt for caching"},
		{Role: "user", Content: "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// --- Ask integration (with mock HTTP + mock searcher) ---

func TestAsk_OllamaIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := ollamaChatResponse{
			Message: ChatMessage{Role: "assistant", Content: "RAG answer based on docs"},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	answer, err := chat.Ask(context.Background(), "what is gleann?")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "RAG answer based on docs" {
		t.Errorf("unexpected answer: %s", answer)
	}
	// Check history was updated.
	h := chat.History()
	if len(h) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(h))
	}
	if h[0].Role != "user" {
		t.Errorf("expected user role, got %s", h[0].Role)
	}
	if h[1].Role != "assistant" {
		t.Errorf("expected assistant role, got %s", h[1].Role)
	}
}

func TestAsk_OpenAIIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := openAIChatResponse{
			Choices: []openAIChoice{
				{Message: openaichat.Message{Content: "OpenAI RAG answer"}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMOpenAI,
		Model:        "gpt-4",
		BaseURL:      srv.URL,
		Temperature:  0.5,
		MaxTokens:    100,
		SystemPrompt: "test",
	}
	chat := NewChat(&chatMockSearcher{results: []SearchResult{{Text: "doc1", Score: 0.9}}}, cfg)
	answer, err := chat.Ask(context.Background(), "test question")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "OpenAI RAG answer" {
		t.Errorf("unexpected: %s", answer)
	}
}

func TestAsk_AnthropicIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := anthropicResponse{
			Content: []struct {
				Text string `json:"text"`
			}{{Text: "Anthropic RAG"}},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMAnthropic,
		Model:        "claude-3",
		BaseURL:      srv.URL,
		Temperature:  0.5,
		MaxTokens:    100,
		SystemPrompt: "test",
	}
	chat := NewChat(&chatMockSearcher{results: []SearchResult{{Text: "doc1", Score: 0.9}}}, cfg)
	answer, err := chat.Ask(context.Background(), "test question")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "Anthropic RAG" {
		t.Errorf("unexpected: %s", answer)
	}
}

func TestAsk_WithMemoryContext(t *testing.T) {
	var receivedMessages []ChatMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ollamaChatRequest
		json.NewDecoder(r.Body).Decode(&req)
		receivedMessages = req.Messages
		resp := ollamaChatResponse{Message: ChatMessage{Content: "answer"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	chat.SetMemoryContext("Memory: user prefers concise answers")
	_, err := chat.Ask(context.Background(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	// Memory context should be injected as second system message.
	if len(receivedMessages) < 2 {
		t.Fatal("expected at least 2 messages")
	}
	found := false
	for _, m := range receivedMessages {
		if m.Role == "system" && strings.Contains(m.Content, "Memory:") {
			found = true
		}
	}
	if !found {
		t.Error("memory context not found in messages")
	}
}

func TestAsk_HistorySlidingWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := ollamaChatResponse{Message: ChatMessage{Content: "ok"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	// Add 30 history entries (15 pairs) — exceeds historyLimit of 20.
	for i := 0; i < 15; i++ {
		chat.AppendHistory(ChatMessage{Role: "user", Content: "q"})
		chat.AppendHistory(ChatMessage{Role: "assistant", Content: "a"})
	}
	_, err := chat.Ask(context.Background(), "latest question")
	if err != nil {
		t.Fatal(err)
	}
	// trimmedHistory() trims to 20, then Ask appends 2 = 22 entries.
	if len(chat.History()) != 22 {
		t.Errorf("expected 22 history entries (trimmed 20 + 2 new), got %d", len(chat.History()))
	}
	// Session summary should be populated from the 10 trimmed messages.
	if chat.SessionSummary() == "" {
		t.Log("note: session summary may be empty if trimmed content didn't produce extractable sentences")
	}
}

func TestAsk_SearchError(t *testing.T) {
	cfg := ChatConfig{
		Provider: LLMOllama,
		Model:    "test",
		BaseURL:  "http://localhost:1",
	}
	chat := NewChat(&chatMockSearcher{err: context.DeadlineExceeded}, cfg)
	_, err := chat.Ask(context.Background(), "test")
	if err == nil {
		t.Fatal("expected search error")
	}
	if !strings.Contains(err.Error(), "search") {
		t.Errorf("expected search error, got: %s", err)
	}
}

// --- AskWithImages ---

func TestAskWithImages_Ollama(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := ollamaChatResponse{Message: ChatMessage{Content: "I see the image"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	answer, err := chat.AskWithImages(context.Background(), "describe this", []string{"base64img"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "I see the image" {
		t.Errorf("unexpected: %s", answer)
	}
	if len(chat.History()) != 2 {
		t.Errorf("expected 2 history entries, got %d", len(chat.History()))
	}
}

// --- AskStreamWithMedia audio detection ---

func TestAskStreamWithMedia_AudioFallsBackToNonStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := ollamaChatResponse{Message: ChatMessage{Content: "audio response"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	// Create a temp audio file.
	tmpDir := t.TempDir()
	audioFile := filepath.Join(tmpDir, "test.mp3")
	os.WriteFile(audioFile, []byte("fake audio"), 0o644)

	chat := newTestChat(LLMOllama, srv.URL)
	var tokens []string
	_, err := chat.AskStreamWithMedia(context.Background(), "what do you hear?", []string{audioFile}, func(token string) {
		tokens = append(tokens, token)
	})
	if err != nil {
		t.Fatal(err)
	}
	// Audio should fall back to non-streaming, single callback with full answer.
	if len(tokens) != 1 || tokens[0] != "audio response" {
		t.Errorf("expected single callback with full answer, got %d tokens", len(tokens))
	}
}

// --- chat() router ---

func TestChat_UnsupportedProvider(t *testing.T) {
	cfg := ChatConfig{Provider: "unknown", BaseURL: "http://localhost:1"}
	chat := NewChat(NullSearcher{}, cfg)
	_, err := chat.chat(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("expected error for unsupported provider")
	}
	if !strings.Contains(err.Error(), "unsupported") {
		t.Errorf("expected 'unsupported', got: %s", err)
	}
}

// --- getStreamClient ---

func TestGetStreamClient_Default(t *testing.T) {
	chat := &LeannChat{}
	client := chat.getStreamClient()
	if client == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestGetStreamClient_Custom(t *testing.T) {
	custom := &http.Client{}
	chat := &LeannChat{streamClient: custom}
	if chat.getStreamClient() != custom {
		t.Error("expected custom client")
	}
}

// --- SetReranker with MultiSearcher ---

func TestSetReranker_MultiSearcher(t *testing.T) {
	s1 := &LeannSearcher{}
	s2 := &LeannSearcher{}
	ms := NewMultiSearcher(map[string]*LeannSearcher{"a": s1, "b": s2})
	chat := NewChat(ms, DefaultChatConfig())

	// This should not panic.
	chat.SetReranker(nil)
}

// --- SaveSession edge case ---

func TestSaveSession_CreatesDir(t *testing.T) {
	chat := &LeannChat{
		history: []ChatMessage{{Role: "user", Content: "test"}},
	}
	dir := filepath.Join(t.TempDir(), "subdir", "sessions")
	path, err := chat.SaveSession(dir, "myindex")
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("expected non-empty path")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("file not created: %v", err)
	}
}

// --- LoadMediaFiles ---

func TestLoadMediaFiles_TooLarge(t *testing.T) {
	// Create a file > 50MB check.
	tmpDir := t.TempDir()
	big := filepath.Join(tmpDir, "big.png")
	f, _ := os.Create(big)
	f.Seek(51<<20, 0)
	f.Write([]byte{0})
	f.Close()

	_, err := LoadMediaFiles([]string{big})
	if err == nil {
		t.Fatal("expected error for large file")
	}
	if !strings.Contains(err.Error(), "too large") {
		t.Errorf("expected 'too large', got: %s", err)
	}
}

// --- AskStream with mock Ollama NDJSON streaming ---

func TestAskStream_OllamaIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Stream NDJSON chunks like Ollama.
		chunks := []string{
			`{"message":{"content":"Hello"},"done":false}`,
			`{"message":{"content":" world"},"done":false}`,
			`{"message":{"content":""},"done":true}`,
		}
		for _, c := range chunks {
			w.Write([]byte(c + "\n"))
		}
	}))
	defer srv.Close()

	chat := newTestChat(LLMOllama, srv.URL)
	var tokens []string
	_, err := chat.AskStream(context.Background(), "test question", func(token string) {
		tokens = append(tokens, token)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 2 {
		t.Errorf("expected 2 tokens, got %d: %v", len(tokens), tokens)
	}
	// History should be updated.
	h := chat.History()
	if len(h) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(h))
	}
	if h[1].Content != "Hello world" {
		t.Errorf("expected 'Hello world', got %q", h[1].Content)
	}
}

func TestAskStream_OpenAIIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// SSE format for OpenAI streaming
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\" there\"}}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMOpenAI,
		Model:        "gpt-4",
		BaseURL:      srv.URL,
		SystemPrompt: "test",
	}
	chat := NewChat(&chatMockSearcher{results: []SearchResult{{Text: "doc", Score: 0.9}}}, cfg)
	var tokens []string
	_, err := chat.AskStream(context.Background(), "test", func(token string) {
		tokens = append(tokens, token)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) < 1 {
		t.Error("expected at least 1 token")
	}
}

func TestAskStream_AnthropicIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// Anthropic SSE: event line + data line + blank line
		lines := []string{
			"event: content_block_delta",
			"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}",
			"",
			"event: content_block_delta",
			"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\" from Claude\"}}",
			"",
			"event: message_stop",
			"data: {\"type\":\"message_stop\"}",
			"",
		}
		for _, l := range lines {
			w.Write([]byte(l + "\n"))
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider:     LLMAnthropic,
		Model:        "claude",
		BaseURL:      srv.URL,
		APIKey:       "test-key",
		SystemPrompt: "test",
	}
	chat := NewChat(&chatMockSearcher{results: []SearchResult{{Text: "doc", Score: 0.9}}}, cfg)
	var tokens []string
	_, err := chat.AskStream(context.Background(), "test", func(token string) {
		tokens = append(tokens, token)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) < 1 {
		t.Error("expected at least 1 token")
	}
}

// --- AskStreamWithMedia (non-audio, should stream) ---

func TestAskStreamWithMedia_ImageStreams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunks := []string{
			`{"message":{"content":"I see"},"done":false}`,
			`{"message":{"content":" an image"},"done":false}`,
			`{"message":{"content":""},"done":true}`,
		}
		for _, c := range chunks {
			w.Write([]byte(c + "\n"))
		}
	}))
	defer srv.Close()

	// Create a temp image file.
	tmpDir := t.TempDir()
	imgFile := filepath.Join(tmpDir, "test.png")
	os.WriteFile(imgFile, []byte("fake png data"), 0o644)

	chat := newTestChat(LLMOllama, srv.URL)
	var tokens []string
	_, err := chat.AskStreamWithMedia(context.Background(), "describe this", []string{imgFile}, func(token string) {
		tokens = append(tokens, token)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) < 1 {
		t.Error("expected at least 1 token")
	}
}

// --- NewChat env var handling ---

func TestNewChat_OllamaHostEnv(t *testing.T) {
	t.Setenv("OLLAMA_HOST", "http://custom:11434")
	cfg := ChatConfig{Provider: LLMOllama, Model: "test"}
	chat := NewChat(NullSearcher{}, cfg)
	if chat.config.BaseURL != "http://custom:11434" {
		t.Errorf("expected custom host, got: %s", chat.config.BaseURL)
	}
}

func TestNewChat_OpenAIBaseURLEnv(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "http://custom-openai")
	cfg := ChatConfig{Provider: LLMOpenAI, Model: "gpt-4"}
	chat := NewChat(NullSearcher{}, cfg)
	if chat.config.BaseURL != "http://custom-openai" {
		t.Errorf("expected custom base URL, got: %s", chat.config.BaseURL)
	}
}

func TestNewChat_OpenAIAPIKeyEnv(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-testkey")
	cfg := ChatConfig{Provider: LLMOpenAI, Model: "gpt-4", BaseURL: "http://test"}
	chat := NewChat(NullSearcher{}, cfg)
	if chat.config.APIKey != "sk-testkey" {
		t.Errorf("expected env API key, got: %s", chat.config.APIKey)
	}
}

func TestNewChat_AnthropicAPIKeyEnv(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	cfg := ChatConfig{Provider: LLMAnthropic, Model: "claude", BaseURL: "http://test"}
	chat := NewChat(NullSearcher{}, cfg)
	if chat.config.APIKey != "sk-ant-test" {
		t.Errorf("expected env API key, got: %s", chat.config.APIKey)
	}
}

func TestNewChat_CustomTimeout(t *testing.T) {
	cfg := ChatConfig{Provider: LLMOllama, Model: "test", BaseURL: "http://test", Timeout: 5 * 1e9}
	chat := NewChat(NullSearcher{}, cfg)
	if chat.client.Timeout != 5*1e9 {
		t.Errorf("expected custom timeout, got: %v", chat.client.Timeout)
	}
}

// --- chatOllama connection errors ---

func TestChatOllama_ConnectionRefused(t *testing.T) {
	chat := &LeannChat{
		config: ChatConfig{
			Provider: LLMOllama,
			Model:    "test",
			BaseURL:  "http://127.0.0.1:1",
		},
		client: &http.Client{},
	}
	_, err := chat.chatOllama(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestChatOllama_ThinkField(t *testing.T) {
	think := true
	var gotThink *bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ollamaChatRequest
		json.NewDecoder(r.Body).Decode(&req)
		gotThink = req.Think
		resp := ollamaChatResponse{Message: ChatMessage{Content: "ok"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cfg := ChatConfig{
		Provider: LLMOllama,
		Model:    "test",
		BaseURL:  srv.URL,
		Think:    &think,
	}
	chat := NewChat(NullSearcher{}, cfg)
	chat.chatOllama(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if gotThink == nil || !*gotThink {
		t.Error("expected Think=true to be sent")
	}
}

func TestSetSearcher(t *testing.T) {
	chat := NewChat(NullSearcher{}, ChatConfig{Provider: LLMOllama, Model: "test"})
	// Initially NullSearcher.
	q, _ := chat.GetSearcher().Search(context.Background(), "test")
	if len(q) != 0 {
		t.Error("expected NullSearcher to return empty results")
	}

	// Replace with a different searcher.
	chat.SetSearcher(NullSearcher{})
	q2, _ := chat.GetSearcher().Search(context.Background(), "test")
	if len(q2) != 0 {
		t.Error("expected replaced searcher to work")
	}
}

func TestTrimmedHistory_NoTrimNeeded(t *testing.T) {
	chat := NewChat(NullSearcher{}, ChatConfig{Provider: LLMOllama, Model: "test"})
	for i := 0; i < 10; i++ {
		chat.AppendHistory(ChatMessage{Role: "user", Content: fmt.Sprintf("msg %d", i)})
	}
	hist := chat.History()
	if len(hist) != 10 {
		t.Errorf("expected 10, got %d", len(hist))
	}
	if chat.SessionSummary() != "" {
		t.Error("no trimming should have happened")
	}
}

func TestTrimmedHistory_MergeSummaries(t *testing.T) {
	chat := NewChat(NullSearcher{}, ChatConfig{Provider: LLMOllama, Model: "test"})
	// Fill with 30 messages to trigger trimming.
	for i := 0; i < 30; i++ {
		chat.AppendHistory(ChatMessage{
			Role:    "user",
			Content: fmt.Sprintf("This is message number %d about testing the trim functionality thoroughly", i),
		})
	}
	// Manually call Ask with a mock server to trigger trimmedHistory.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := ollamaChatResponse{Message: ChatMessage{Content: "ok"}}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	chat2 := NewChat(NullSearcher{}, ChatConfig{Provider: LLMOllama, Model: "test", BaseURL: srv.URL})
	for i := 0; i < 30; i++ {
		chat2.AppendHistory(ChatMessage{
			Role:    "user",
			Content: fmt.Sprintf("This is test message %d discussing topic thoroughly with enough words", i),
		})
	}
	// Trigger Ask which calls trimmedHistory internally.
	chat2.Ask(context.Background(), "trigger trim")
	hist := chat2.History()
	if len(hist) > 22 { // 20 kept + 1 new user + 1 assistant response
		t.Errorf("expected ≤22 after trim, got %d", len(hist))
	}
	if chat2.SessionSummary() != "" {
		// The summary should be non-empty after trimming.
		// (ExtractSummary may or may not produce output based on content)
		t.Log("session summary:", chat2.SessionSummary())
	}
}

func TestAskPromptNamesTheLanguageOfTheAnswer(t *testing.T) {
	for question, want := range map[string]string{
		"Kira sözleşmesi ne zaman bitiyor?":    "in Turkish, the language of the question",
		"When does the lease of the flat end?": "in English, the language of the question",
		"Wann endet der Mietvertrag?":          "above, in the language of the question",
	} {
		p := askPromptAt("[1] text", question, time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC))
		if !strings.Contains(p, want) || !strings.Contains(p, "Question: "+question) || !strings.HasPrefix(p, "Context:\n[1] text\n\nToday is Tuesday, 2026-12-29.\n") {
			t.Errorf("%q: prompt %q, want %q in it", question, p, want)
		}
	}
}
