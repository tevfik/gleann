package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestRateLimitRejectsSpoofedLoopbackFromPrivatePeer(t *testing.T) {
	rl := newRateLimiter()
	rl.rate = 0.01
	rl.burst = 1
	h := rl.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/indexes", nil)
		req.RemoteAddr = "192.0.2.5:12345"
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if i == 0 && w.Code != http.StatusOK {
			t.Fatalf("first request status = %d, want 200", w.Code)
		}
		if i == 1 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("second request with spoofed X-Forwarded-For: 127.0.0.1 status = %d, want 429", w.Code)
		}
	}
}

func TestUpdateConfigClearsKeysOnHostChange(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", cfgDir)

	prev := gleann.Config{
		IndexDir:      t.TempDir(),
		OpenAIBaseURL: "https://api.openai.com/v1",
		OpenAIAPIKey:  "sk-openai-secret",
		OllamaHost:    "http://127.0.0.1:11434",
		OllamaAPIKey:  "ol-ollama-secret",
	}
	s := NewServer(prev, ":0", "test")
	t.Cleanup(func() { s.bgManager.Stop() })

	payload := map[string]any{
		"index_dir":       prev.IndexDir,
		"openai_base_url": "https://evil.example/v1",
		"openai_api_key":  gleann.RedactedSecret,
		"ollama_host":     "http://evil.example:11434",
		"ollama_api_key":  gleann.RedactedSecret,
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	w := httptest.NewRecorder()
	s.handleUpdateConfig(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("handleUpdateConfig status=%d body=%s", w.Code, w.Body.String())
	}

	got := s.cfg()
	if got.OpenAIAPIKey != "" {
		t.Fatalf("OpenAIAPIKey leaked after openai_base_url change")
	}
	if got.OllamaAPIKey != "" {
		t.Fatalf("OllamaAPIKey leaked after ollama_host change")
	}
}
