package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A follow-up question finds the passages of what the conversation is about,
// in both proxy modes.
func TestProxyFollowUpQuestion(t *testing.T) {
	s, _, _ := newBuildServer(t)
	buildFormat2DocsIndex(t, s, "animals", map[string]string{
		"zebra.md":   "# Zebra\n\nThe zebra has black and white stripes.\n",
		"giraffe.md": "# Giraffe\n\nThe giraffe has a very long neck.\n",
	})
	opts := []gleann.SearchOption{gleann.WithHybridAlpha(0)}
	messages := []oaiMessage{{Role: "user", Content: "Describe the zebra"}, {Role: "assistant", Content: "An animal."}, {Role: "user", Content: "Which colours?"}}
	out, err := s.buildProxyMessages(context.Background(), messages, []string{"animals"}, opts)
	if err != nil || len(out) != 4 || !strings.Contains(out[0].Content, "stripes") || strings.Contains(out[0].Content, "neck") {
		t.Errorf("messages %+v, %v; want the zebra passage as context", out, err)
	}

	raw := []byte(`[{"role":"system","content":"x"},{"role":"user","content":[{"type":"text","text":"Describe"},{"type":"image_url"},{"type":"text","text":"the zebra"}]},
{"role":"assistant","content":"ok"},{"role":"user","content":"Which colours?"}]`)
	var generic []map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	if got := earlierQuestions(generic); len(got) != 1 || got[0] != "Describe the zebra" {
		t.Errorf("earlier questions %q", got)
	}
	if got := earlierQuestions(nil); len(got) != 0 {
		t.Errorf("earlier questions of nothing: %q", got)
	}
}
