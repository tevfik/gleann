package tui

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/pkg/gleann"
)

// keyServer is a fake provider server: it lists one model on every API and
// records which key each request carried.
func keyServer(t *testing.T) (url string, keys func() []string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Header.Get("Authorization")+r.Header.Get("x-api-key"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"models":[{"name":"m"}],"data":[{"id":"m"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := got
		got = nil
		return out
	}
}

// Every model list of setup and of the settings goes to the address of its
// provider with that provider's key; no other server is contacted.
func TestProviderKeysOnlyReachTheirProvider(t *testing.T) {
	settingsHome(t)
	for _, k := range []string{"OPENAI_BASE_URL", "OLLAMA_HOST", gleann.OllamaAPIKeyEnv, gleann.EmbeddingBaseURLEnv, gleann.EmbeddingAPIKeyEnv} {
		t.Setenv(k, "")
	}
	t.Setenv("OPENAI_API_KEY", "sk-env") // must not replace a missing key of another server
	ollama, ollamaKeys := keyServer(t)
	openai, openaiKeys := keyServer(t)
	embed, embedKeys := keyServer(t)
	servers := map[string]func() []string{"ollama": ollamaKeys, "openai": openaiKeys, "embed": embedKeys}

	check := func(t *testing.T, what, provider string, separate, embedding bool, embedKey string) {
		t.Helper()
		want := map[string][]string{}
		switch {
		case provider == "ollama":
			want["ollama"] = []string{"Bearer sk-ollama"}
		case provider == "openai" && embedding && separate:
			want["embed"] = []string{""}
			if embedKey != "" {
				want["embed"] = []string{"Bearer " + embedKey}
			}
		case provider == "openai":
			want["openai"] = []string{"Bearer sk-openai"}
		} // anthropic and the local providers send nothing
		for name, keys := range servers {
			if got := keys(); !slices.Equal(got, want[name]) {
				t.Errorf("%s (%s): the %s server got %q, want %q", what, provider, name, got, want[name])
			}
		}
	}

	embProviders := []string{"ollama", "openai", "llamacpp"}
	llmProviders := []string{"ollama", "openai", "anthropic", "llamacpp"}
	for _, emb := range embProviders {
		for _, llm := range llmProviders {
			for _, embedKey := range []string{"-", "", "sk-embed"} { // "-": no separate embedding server
				separate := embedKey != "-"
				cfg := OnboardResult{EmbeddingProvider: emb, LLMProvider: llm, OllamaHost: ollama, OllamaAPIKey: "sk-ollama",
					OpenAIBaseURL: openai + "/v1", OpenAIKey: "sk-openai", AnthropicKey: "sk-ant", Completed: true}
				if separate {
					cfg.EmbeddingBaseURL, cfg.EmbeddingAPIKey = embed, embedKey
				}
				t.Run(emb+"+"+llm+"/"+embedKey, func(t *testing.T) {
					// Providers saved, or chosen in the menu just before the list is
					// opened, also after their key step was confirmed.
					other := cfg
					other.EmbeddingProvider, other.LLMProvider = "openai", "openai"
					switched := testMenu(t, other)
					switched, _ = step(t, menuAt(t, switched, phaseEmbHost), "enter")
					switched.embProviderIdx = testIdx(t, switched.embProviders, emb)
					switched.llmProviderIdx = testIdx(t, switched.llmProviders, llm)
					for _, m := range []OnboardModel{testMenu(t, cfg), switched} {
						for _, list := range []struct {
							what     string
							cmd      tea.Cmd
							provider string
							emb      bool
						}{
							{"setup embedding", m.fetchEmbModels(), emb, true},
							{"setup LLM", m.fetchLLMModels(), llm, false},
							{"setup reranker", m.fetchRerankModels(), emb, true},
						} {
							testFetch(t, list.cmd)
							check(t, list.what, list.provider, separate, list.emb, embedKey)
						}
					}

					// The settings screen: the primary, code and docs models list with
					// their own provider, the LLM with its own.
					ResetModelOptionsCache()
					_, _ = modelOptions(&cfg, emb, modelcatalog.Embedding)
					check(t, "settings embedding", emb, separate, true, embedKey)
					_, _ = modelOptions(&cfg, llm, modelcatalog.LLM)
					check(t, "settings LLM", llm, separate, false, embedKey)
				})
			}
		}
	}

	t.Run("reranker of the settings", func(t *testing.T) {
		for _, engine := range []string{"ollama", "llamacpp", "jina", "cohere", "voyage"} {
			ResetModelOptionsCache()
			cfg := OnboardResult{EmbeddingProvider: "openai", LLMProvider: "openai", RerankProvider: engine,
				OllamaHost: ollama, OllamaAPIKey: "sk-ollama", OpenAIBaseURL: openai, OpenAIKey: "sk-openai"}
			_, _ = rerankModelOptions(&cfg)
			check(t, "reranker", engine, false, false, "")
		}
	})

	// Quick Setup probes and lists the Ollama server, whatever else was typed.
	t.Run("quick setup", func(t *testing.T) {
		m := NewOnboardModel()
		m.embHostInput.SetValue(ollama)
		m.ollamaKeyInput.SetValue("sk-ollama")
		m.embKeyInput.SetValue("sk-openai")
		m.llmKeyInput.SetValue("sk-ant")
		m, _ = step(t, m, "enter")
		if got := ollamaKeys(); !m.done || !slices.Equal(got, []string{"Bearer sk-ollama", "Bearer sk-ollama"}) {
			t.Errorf("done=%v, the Ollama server got %q", m.done, got)
		}
		if got := append(openaiKeys(), embedKeys()...); len(got) != 0 {
			t.Errorf("other servers got %q", got)
		}
	})

	t.Run("chat settings", func(t *testing.T) {
		t.Setenv("GLEANN_TEST_MODE", "")
		for _, llm := range llmProviders {
			settingsHome(t)
			if err := SaveConfig(OnboardResult{LLMProvider: llm, EmbeddingProvider: "openai", RerankProvider: "jina", OllamaHost: ollama,
				OllamaAPIKey: "sk-ollama", OpenAIBaseURL: openai, OpenAIKey: "sk-openai", AnthropicKey: "sk-ant"}); err != nil {
				t.Fatal(err)
			}
			m := NewChatModel(testMockChat(), "idx", "mock")
			if m.memoryMgr != nil {
				m.memoryMgr.Close()
			}
			check(t, "chat", llm, false, false, "")
		}
	})
}

// Without openai_base_url the wizard sends the key nowhere.
func TestOnboardOpenAIWithoutEndpointSendsNothing(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "")
	ollama, keys := keyServer(t)
	for _, emb := range []string{"ollama", "openai"} {
		m := testWizard(t, emb, "openai")
		m.embHostInput.SetValue(ollama)
		m.llmHostInput.SetValue(ollama)
		m.embKeyInput.SetValue("sk-openai")
		if msg := testFetch(t, m.fetchLLMModels()); msg.err == nil {
			t.Errorf("%s: a list without an endpoint must fail", emb)
		}
		if got := keys(); len(got) != 0 {
			t.Errorf("%s: the Ollama server got %q", emb, got)
		}
	}
}
