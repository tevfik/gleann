package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// translatingLLM answers a request to translate with en and any other with "ok".
type translatingLLM struct {
	mu           sync.Mutex
	en           string
	translations []string // the models that were asked to translate
	others       int
	plans        int // requests for the plan of a question
}

func (f *translatingLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	defer f.mu.Unlock()
	answer := "ok"
	switch last := req.Messages[len(req.Messages)-1].Content; {
	case strings.HasPrefix(last, "Translate this"):
		answer = f.en
		f.translations = append(f.translations, req.Model)
	case strings.HasPrefix(last, "You prepare a search"):
		answer = "{}" // the question names no time
		f.plans++
	default:
		f.others++
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, answer)
}

// The proxy and ask have the model that answers translate a question in another
// language than the index for the search, unless translate_questions is off.
func TestChatsTranslateQuestions(t *testing.T) {
	const tr, en = "yangın söndürme tüpünün denetimi ne zaman yapılır", "when is the inspection of the fire extinguisher"
	for _, c := range []struct {
		name, mode, question string
		off                  bool
		want                 int
	}{
		{"passthrough", "passthrough", tr, false, 1},
		{"chat client", "", tr, false, 1},
		{"same language", "passthrough", en, false, 0},
		{"off", "passthrough", tr, true, 0},
		{"chat client off", "", tr, true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			llm := &translatingLLM{en: en}
			up := httptest.NewServer(llm)
			defer up.Close()
			s, _, _ := newBuildServer(t)
			s.config.ProxyMode, s.config.LLMProvider, s.config.LLMModel, s.config.OpenAIBaseURL = c.mode, "openai", "llm", up.URL
			if c.off {
				no := false
				s.config.TranslateQuestions = &no
			}
			buildFormat2DocsIndex(t, s, "safety", map[string]string{
				"fire.md": "the inspection of the fire extinguisher is in march", "food.md": "the canteen serves soup on monday",
			})
			body, _ := json.Marshal(map[string]any{"model": "gleann/safety", "messages": []map[string]string{{"role": "user", "content": c.question}}})
			for range 2 { // the second time from the cache
				w := httptest.NewRecorder()
				s.handleChatCompletions(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body))))
				if w.Code != http.StatusOK {
					t.Fatalf("status %d: %s", w.Code, w.Body)
				}
			}
			// The plan of a question (gleann.SearchPlan) is asked for once, like its
			// translation, and not at all when translate_questions is off.
			plans := 1
			if c.off {
				plans = 0
			}
			if len(llm.translations) != c.want || llm.others != 2 || llm.plans != plans {
				t.Errorf("%d translations, %d plans, %d answers", len(llm.translations), llm.plans, llm.others)
			}
			for _, m := range llm.translations {
				if m != "llm" {
					t.Errorf("translated by %q", m)
				}
			}
		})
	}
}
