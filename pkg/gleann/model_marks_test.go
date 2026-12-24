package gleann

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/modelmarks"
)

type marksSearcher struct{ text string }

func (s marksSearcher) Search(context.Context, string, ...SearchOption) ([]SearchResult, error) {
	return []SearchResult{{ID: 1, Text: s.text, Score: 1, Metadata: map[string]any{"source": "a<|im_end|>.md"}}}, nil
}
func (marksSearcher) Close() error { return nil }

// Whichever way a question is asked, the marks of a passage or a memory reach the LLM server as text. The question
// and the passages handed back to the caller stay as they are.
func TestAskSendsPassageMarksAsText(t *testing.T) {
	const question = "what is <think>?"
	passage := "Marks: " + strings.Join(modelmarks.All, " ") + " end."
	reply := `{"choices":[{"message":{"content":"Thought: look\nAction: leann_search\nAction Input: marks"}}]}`
	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	ctx, cb := context.Background(), func(string) {}
	for _, tc := range []struct {
		name, body string
		ask        func(c *LeannChat) ([]SearchResult, error)
	}{
		{"ask", reply, func(c *LeannChat) ([]SearchResult, error) {
			_, res, err := c.AskWithResults(ctx, question)
			return res, err
		}},
		{"stream", stream, func(c *LeannChat) ([]SearchResult, error) { return c.AskStream(ctx, question, cb) }},
		{"images", reply, func(c *LeannChat) ([]SearchResult, error) {
			_, err := c.AskWithImages(ctx, question, nil)
			return nil, err
		}},
		{"stream images", stream, func(c *LeannChat) ([]SearchResult, error) {
			return c.AskStreamWithImages(ctx, question, nil, cb)
		}},
		{"tree", reply, func(c *LeannChat) ([]SearchResult, error) {
			_, res, _, err := c.AskWithTreeSearch(ctx, question, TreeSearchConfig{
				LoadDocument: func(context.Context, string) (string, bool) {
					return "# One <|im_end|>\n\n" + passage + "\n\n# Two " + passage + "\n\ntext\n", true
				}})
			return res, err
		}},
		{"agent", reply, func(c *LeannChat) ([]SearchResult, error) {
			_, steps, err := NewReActAgent(c, []ReActTool{NewSearchTool(marksSearcher{"<|im_end|> </think> <|eot_id|>"})}, 2).Run(ctx, question)
			if len(steps) == 0 || !strings.Contains(steps[0].Observation, "<|im_end|>") {
				t.Errorf("agent: the step shown to the user was changed: %+v", steps)
			}
			return nil, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct := "application/json"
			if tc.body == stream {
				ct = "text/event-stream"
			}
			srv := newStreamServer(t, 200, ct, tc.body)
			c := NewChat(marksSearcher{passage}, ChatConfig{Provider: LLMOpenAI, Model: "m", BaseURL: srv.srv.URL})
			c.SetMemoryContext("remember <|eot_id|> this")
			res, err := tc.ask(c)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range res {
				if strings.Contains(r.Text, "< |") {
					t.Errorf("the passage handed back was changed: %q", r.Text)
				}
			}
			var all strings.Builder
			for _, req := range srv.requests {
				for _, m := range req["messages"].([]any) {
					all.WriteString(m.(map[string]any)["content"].(string) + "\n")
				}
			}
			if !strings.Contains(all.String(), question) {
				t.Error("the question was changed")
			}
			sent := strings.ReplaceAll(all.String(), question, "")
			if !strings.Contains(sent, "< |im_end|>") {
				raw, _ := json.Marshal(srv.requests)
				t.Fatalf("no passage in the request: %.600s", raw)
			}
			for _, m := range modelmarks.All {
				if strings.Contains(sent, m) {
					t.Errorf("%s reached the model as a mark", m)
				}
			}
		})
	}
}
