package tui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The quick setup saved models of an Ollama that is not there without a word.
func TestSetupResultNamesWhatIsMissing(t *testing.T) {
	t.Setenv("OLLAMA_HOST", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"models":[{"name":"bge-m3:latest"},{"name":"gemma3:4b"}]}`))
	}))
	r := OnboardResult{EmbeddingProvider: "ollama", EmbeddingModel: "bge-m3", LLMProvider: "ollama", LLMModel: "gemma3:4b", OllamaHost: srv.URL}
	if p := SetupProblem(r); p != "" {
		t.Errorf("both models are there: %q", p)
	}
	r.LLMModel = "other:1b"
	if p := SetupProblem(r); !strings.Contains(p, "ollama pull other:1b") || strings.Contains(p, "bge-m3") {
		t.Errorf("one model is missing: %q", p)
	}
	srv.Close()
	var out strings.Builder
	PrintSetupResult(&out, r)
	for _, want := range []string{"bge-m3 (ollama)", "other:1b (ollama)", "Ollama not detected at " + srv.URL, "gleann index build"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	r.EmbeddingProvider, r.LLMProvider = "eif", "openai"
	t.Setenv("OPENAI_BASE_URL", "")
	if p := SetupProblem(r); !strings.Contains(p, "openai_base_url") {
		t.Errorf("no address for the openai provider: %q", p)
	}
	r.OpenAIBaseURL = "http://127.0.0.1:1"
	if p := SetupProblem(r); p != "" {
		t.Errorf("Ollama is not used: %q", p)
	}
}
