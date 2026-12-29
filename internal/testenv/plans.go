package testenv

import (
	"bytes"
	"io"
	"net/http"
	"strings"
)

// planPromptStart is how the request starts in which a chat has its model read what
// a question says about dates (gleann.PlanPrompt), one request before every answer.
const planPromptStart = "You prepare a search over"

// AnswerPlan answers such a request to a fake LLM with an empty plan, in the form of
// Ollama or of an OpenAI-compatible server by the path, and reports whether body was
// one. A fake that scripts or counts the answers of a model leaves these out with it.
func AnswerPlan(w http.ResponseWriter, path string, body []byte) bool {
	if !bytes.Contains(body, []byte(planPromptStart)) {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(path, "/api/chat") {
		_, _ = io.WriteString(w, `{"message":{"role":"assistant","content":"{}"},"done":true}`)
	} else {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}]}`)
	}
	return true
}

// NoPlans is h behind AnswerPlan.
func NoPlans(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if AnswerPlan(w, r.URL.Path, body) {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.ServeHTTP(w, r)
	})
}
