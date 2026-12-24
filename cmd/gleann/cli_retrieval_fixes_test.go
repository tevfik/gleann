package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
)

// twoManuals builds the indexes "engine" and "gearbox" from two folders whose
// files have the same relative names and headings but different text.
func twoManuals(t *testing.T, e *cliEnv) {
	t.Helper()
	for _, topic := range []string{"engine", "gearbox"} {
		dir := filepath.Join(e.Home, "manual-"+topic)
		for i := range 6 {
			text := fmt.Sprintf("# Manual\n\n## Widget\n\nThe %s widget number %d has a %s torque of %d newton metres.\n", topic, i, topic, 100+i)
			p := filepath.Join(dir, fmt.Sprintf("doc%02d.md", i))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		wantExit(t, e.run("index", "build", topic, "--docs", dir), 0)
	}
}

// ask over two indexes that hold the same relative paths must answer from the
// document that was found, not from its namesake in the other index.
func TestCLIAskSeveralIndexesKeepsTheRightDocument(t *testing.T) {
	e := newCLIEnv(t)
	twoManuals(t, e)
	r := e.run("ask", "engine,gearbox", "gearbox widget torque", "--top-k", "4", "--hybrid", "0", "--no-cache")
	wantExit(t, r, 0)
	body := e.Ollama.lastBody("/api/chat")
	mustContain(t, "chat request", body, "The gearbox widget number", "index: gearbox, source: doc")
	if n := strings.Count(body, "index: "); n != 4 {
		t.Errorf("--top-k 4 sent %d passages:\n%s", n, body)
	}
	for i := range 6 {
		label := fmt.Sprintf("index: gearbox, source: doc%02d.md", i)
		if at := strings.Index(body, label); at >= 0 {
			next := body[at+len(label):]
			if end := strings.Index(next, "index: "); end >= 0 {
				next = next[:end]
			}
			if !strings.Contains(next, fmt.Sprintf("The gearbox widget number %d", i)) {
				t.Errorf("%s carries another document's text: %s", label, next)
			}
		}
	}
}

// The embedding cache is keyed by model name. When that name starts to
// produce vectors of another size, a rebuild must not take the old ones.
func TestCLIRebuildAfterTheModelChangedItsVectorSize(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	e.Ollama.setDim(32)
	e.build("demo")
	e.Ollama.setDim(48)
	r := e.run("index", "rebuild", "demo", "--docs", e.Docs)
	wantExit(t, r, 0)
	r = e.run("search", "demo", "ValidateToken")
	wantExit(t, r, 0)
	mustNotContain(t, "search", r.combined(), "dimension")

	// Part old, part new texts: no mix of sizes either.
	e.Ollama.setDim(64)
	e.write("extra.md", "# Extra\n\nA text the cache has never seen.\n")
	wantExit(t, e.run("index", "rebuild", "demo", "--docs", e.Docs), 0)
}

func TestGetConfigTakesTheChatModelFlags(t *testing.T) {
	newCLIEnv(t)
	if err := tui.SaveConfig(tui.OnboardResult{Completed: true, LLMProvider: "openai", LLMModel: "saved"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--llm-model", "flag", "--llm-provider", "anthropic"},
		{"--llm-model=flag", "--llm-provider=anthropic"},
	} {
		cfg := getConfig(args)
		applySavedChatConfig(&cfg, args)
		if cfg.LLMModel != "flag" || cfg.LLMProvider != "anthropic" {
			t.Errorf("%v: model %q, provider %q", args, cfg.LLMModel, cfg.LLMProvider)
		}
	}
	cfg := getConfig(nil)
	applySavedChatConfig(&cfg, nil)
	if cfg.LLMModel != "saved" || cfg.LLMProvider != "openai" {
		t.Errorf("saved values: model %q, provider %q", cfg.LLMModel, cfg.LLMProvider)
	}
}

// openAIEmbedder answers /v1/embeddings and records the requests and keys.
func openAIEmbedder(t *testing.T) (url string, calls *atomic.Int64, key *atomic.Value) {
	t.Helper()
	calls, key = new(atomic.Int64), new(atomic.Value)
	key.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		key.Store(r.Header.Get("Authorization"))
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]map[string]any, len(req.Input))
		for i, text := range req.Input {
			data[i] = map[string]any{"index": i, "embedding": fakeEmbedding(text, 16)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, calls, key
}

func TestCLIOpenAIBaseURLFlagBeatsTheSavedEmbeddingServer(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	flagURL, flagCalls, flagKey := openAIEmbedder(t)
	savedURL, savedCalls, _ := openAIEmbedder(t)
	if err := tui.SaveConfig(tui.OnboardResult{Completed: true, IndexDir: e.IndexDir, EmbeddingProvider: "openai", EmbeddingModel: "m",
		EmbeddingBaseURL: savedURL, EmbeddingAPIKey: "saved-embedding-key"}); err != nil {
		t.Fatal(err)
	}
	r := e.run("index", "build", "p1", "--docs", e.Docs, "--openai-base-url", flagURL)
	wantExit(t, r, 0)
	if flagCalls.Load() == 0 || savedCalls.Load() != 0 {
		t.Fatalf("requests: flag server %d, saved server %d", flagCalls.Load(), savedCalls.Load())
	}
	if k := flagKey.Load().(string); strings.Contains(k, "saved-embedding-key") {
		t.Fatalf("the saved server's key was sent to the flag's server: %q", k)
	}
	// Where a chat model is involved the flag names the chat server.
	args := []string{"--openai-base-url", flagURL}
	cfg := getConfig(args)
	applySavedChatConfig(&cfg, args)
	if u, k := cfg.EmbeddingEndpoint(); u != savedURL || k != "saved-embedding-key" {
		t.Errorf("ask/chat/serve: embeddings go to %q with key %q", u, k)
	}
	if cfg.OpenAIBaseURL != flagURL {
		t.Errorf("chat endpoint = %q", cfg.OpenAIBaseURL)
	}
}

// A model server that dies halfway through the answer must not look like a
// complete answer to a script.
func TestCLIAskReportsACutAnswer(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	e.build("demo")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Tokens are\"}}]}\n\n")
	}))
	defer srv.Close()
	r := e.run("ask", "demo", "how are tokens validated?", "--no-cache", "--llm-provider", "openai", "--llm-model", "m", "--openai-base-url", srv.URL)
	if r.Code == 0 {
		t.Fatalf("exit 0 for a cut answer: %s", r.combined())
	}
	mustContain(t, "error", r.Err, "cut off")
}
