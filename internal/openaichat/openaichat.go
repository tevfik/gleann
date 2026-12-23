// Package openaichat sends chat requests to OpenAI-compatible servers and reads
// the parts of their replies that differ between servers: the reasoning of
// thinking models and why a reply ended.
package openaichat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// ErrOnlyThought is returned when a model used its whole token limit for
// reasoning, so that the reply holds no answer.
var ErrOnlyThought = errors.New("the model used its whole token limit for thinking and gave no answer: " +
	"raise max_tokens, or unset GLEANN_THINK if it is on")

// Message is the reply, or one streamed piece of it.
type Message struct {
	Content string `json:"content"`
	// Servers name the reasoning differently: llama.cpp, DeepSeek and older
	// vLLM send reasoning_content; newer vLLM and OpenRouter send reasoning.
	ReasoningContent string `json:"reasoning_content"`
	Reasoning        string `json:"reasoning"`
}

// Thinking returns the reasoning, whatever the server calls it.
func (m Message) Thinking() string {
	if m.ReasoningContent != "" {
		return m.ReasoningContent
	}
	return m.Reasoning
}

// CheckAnswer returns ErrOnlyThought when a finished reply without content was
// cut at the token limit while the model was still thinking.
func CheckAnswer(content, finishReason string, thought bool) error {
	if thought && finishReason == "length" && strings.TrimSpace(content) == "" {
		return ErrOnlyThought
	}
	return nil
}

// noSwitch remembers the servers and models that refuse the thinking switch.
var noSwitch sync.Map

// Post sends body to baseURL + "/v1/chat/completions" and returns the reply,
// whatever its status. think asks a thinking model to think or to answer at
// once (nil: the model's default). There is no standard field for that;
// llama.cpp, vLLM and SGLang read chat_template_kwargs. A server that refuses
// the field is asked again without it, and OpenAI's own API never gets it.
func Post(ctx context.Context, client *http.Client, baseURL, apiKey string, body map[string]any, think *bool) (*http.Response, error) {
	endpoint := baseURL + "/v1/chat/completions"
	key := fmt.Sprintf("%s\x00%v", baseURL, body["model"])
	_, refused := noSwitch.Load(key)
	if think == nil || refused || isOpenAI(baseURL) {
		return post(ctx, client, endpoint, apiKey, body)
	}

	withSwitch := maps.Clone(body)
	withSwitch["chat_template_kwargs"] = map[string]any{"enable_thinking": *think}
	resp, err := post(ctx, client, endpoint, apiKey, withSwitch)
	if err != nil || (resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity) {
		return resp, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	resp, err = post(ctx, client, endpoint, apiKey, body)
	if err == nil && resp.StatusCode == http.StatusOK {
		noSwitch.Store(key, true) // it was the field, not the request
	}
	return resp, err
}

func post(ctx context.Context, client *http.Client, endpoint, apiKey string, body map[string]any) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal openai request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", endpoint, err)
	}
	return resp, nil
}

func isOpenAI(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "openai.com" || strings.HasSuffix(host, ".openai.com")
}
