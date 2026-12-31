package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/tevfik/gleann/internal/openaichat"
)

// thinkingClaude is a server whose model thinks for `thinks` tokens before it
// answers "yes" in ten more. It records the max_tokens of every request.
func thinkingClaude(t *testing.T, thinks int) (*httptest.Server, *[]int) {
	t.Helper()
	var limits []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MaxTokens int  `json:"max_tokens"`
			Stream    bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		limits = append(limits, req.MaxTokens)
		fits, stop := req.MaxTokens >= thinks+10, "max_tokens"
		if fits {
			stop = "end_turn"
		}
		if !req.Stream {
			content := []map[string]string{}
			if thinks > 0 {
				content = append(content, map[string]string{"type": "thinking", "thinking": "", "signature": "s"})
			}
			if fits {
				content = append(content, map[string]string{"type": "text", "text": "yes"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"stop_reason": stop, "content": content})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if thinks > 0 {
			fmt.Fprint(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`+"\n\n")
		}
		if fits {
			fmt.Fprint(w, `data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"yes"}}`+"\n\n")
		}
		fmt.Fprintf(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":%q}}\n\ndata: {\"type\":\"message_stop\"}\n\n", stop)
	}))
	t.Cleanup(srv.Close)
	return srv, &limits
}

// Claude counts its thinking toward max_tokens. A model that thinks gets room
// for it, a model that does not gets the limit as set, and a reply that was
// nothing but thinking is asked for again, once.
func TestClaudeHasRoomToThink(t *testing.T) {
	for _, c := range []struct {
		name   string
		thinks int
		want   []int // max_tokens of two questions in a row
		err    error
	}{
		{"does not think", 0, []int{400, 400}, nil},
		{"thinks a little", 100, []int{400, 400 + anthropicThinkingRoom}, nil},
		{"thinks past the limit", 1000, []int{400, 400 + anthropicThinkingRoom, 400 + anthropicThinkingRoom}, nil},
		{"never stops thinking", 1_000_000, []int{400, 400 + anthropicThinkingRoom, 400 + anthropicThinkingRoom}, openaichat.ErrOnlyThought},
	} {
		for _, stream := range []bool{false, true} {
			srv, limits := thinkingClaude(t, c.thinks)
			for range 2 {
				chat := NewChat(nil, ChatConfig{Provider: LLMAnthropic, BaseURL: srv.URL, Model: "claude", APIKey: "k", MaxTokens: 400})
				var finish, answer string
				chat.SetFinishHandler(func(reason string) { finish += reason })
				var err error
				messages := []ChatMessage{{Role: "user", Content: "?"}}
				if stream {
					err = chat.chatAnthropicStream(context.Background(), messages, func(s string) { answer += s })
				} else {
					answer, err = chat.chatAnthropic(context.Background(), messages)
				}
				if !errors.Is(err, c.err) || (c.err == nil && (answer != "yes" || finish != "stop")) {
					t.Errorf("%s, stream %v: %q, finish %q, %v", c.name, stream, answer, finish, err)
				}
			}
			if !slices.Equal(*limits, c.want) {
				t.Errorf("%s, stream %v: max_tokens %v, want %v", c.name, stream, *limits, c.want)
			}
		}
	}
}
