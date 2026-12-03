package gleann

import "testing"

func clearEmbeddingEnv(t *testing.T) {
	t.Helper()
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv(EmbeddingBaseURLEnv, "")
	t.Setenv(EmbeddingAPIKeyEnv, "")
}

func TestEmbeddingEndpointSeparateServer(t *testing.T) {
	clearEmbeddingEnv(t)
	cfg := Config{
		EmbeddingProvider: "openai",
		OpenAIBaseURL:     "http://chat.example:8000/v1",
		OpenAIAPIKey:      "chat-key",
		EmbeddingBaseURL:  "http://emb.example:9000/v1/",
		EmbeddingAPIKey:   "emb-key",
	}
	u, k := cfg.EmbeddingEndpoint()
	if u != "http://emb.example:9000" || k != "emb-key" {
		t.Fatalf("EmbeddingEndpoint = %q, %q; want the embedding server and its key", u, k)
	}
	cu, ck := cfg.ChatEndpoint(LLMOpenAI)
	if cu != "http://chat.example:8000" || ck != "chat-key" {
		t.Fatalf("ChatEndpoint = %q, %q; chat must keep the openai endpoint", cu, ck)
	}
}

func TestEmbeddingEndpointFallsBackToOpenAIKeys(t *testing.T) {
	clearEmbeddingEnv(t)
	cfg := Config{EmbeddingProvider: "openai", OpenAIBaseURL: "http://chat.example:8000/", OpenAIAPIKey: "chat-key"}
	u, k := cfg.EmbeddingEndpoint()
	if u != "http://chat.example:8000" || k != "chat-key" {
		t.Fatalf("EmbeddingEndpoint = %q, %q; unset embedding keys must behave as before", u, k)
	}
}

// The OpenAI key belongs to the chat server: it must not travel to a separate
// embedding server that has no key of its own.
func TestEmbeddingEndpointDoesNotLeakOpenAIKey(t *testing.T) {
	clearEmbeddingEnv(t)
	cfg := Config{EmbeddingProvider: "openai", OpenAIBaseURL: "http://chat.example", OpenAIAPIKey: "chat-key",
		EmbeddingBaseURL: "http://emb.example"}
	if _, k := cfg.EmbeddingEndpoint(); k != "" {
		t.Fatalf("api key = %q; want none for a separate embedding server without a key", k)
	}
	// A key alone (same server as chat) is used.
	cfg = Config{EmbeddingProvider: "openai", OpenAIBaseURL: "http://chat.example", OpenAIAPIKey: "chat-key", EmbeddingAPIKey: "emb-key"}
	if u, k := cfg.EmbeddingEndpoint(); u != "http://chat.example" || k != "emb-key" {
		t.Fatalf("EmbeddingEndpoint = %q, %q", u, k)
	}
}

func TestEmbeddingEndpointEnvOverridesConfig(t *testing.T) {
	clearEmbeddingEnv(t)
	t.Setenv("OPENAI_BASE_URL", "http://env-openai.example")
	t.Setenv(EmbeddingBaseURLEnv, "http://env-emb.example/v1/")
	t.Setenv(EmbeddingAPIKeyEnv, " env-key ")
	cfg := Config{EmbeddingProvider: "openai", OpenAIBaseURL: "http://chat.example", OpenAIAPIKey: "chat-key",
		EmbeddingBaseURL: "http://cfg-emb.example", EmbeddingAPIKey: "cfg-key"}
	u, k := cfg.EmbeddingEndpoint()
	if u != "http://env-emb.example" || k != "env-key" {
		t.Fatalf("EmbeddingEndpoint = %q, %q; the environment must win over the config keys", u, k)
	}
}

func TestEmbeddingEndpointOtherProvidersIgnoreEmbeddingKeys(t *testing.T) {
	clearEmbeddingEnv(t)
	t.Setenv(EmbeddingBaseURLEnv, "http://env-emb.example")
	for _, p := range []string{"eif", "gemini"} {
		cfg := Config{EmbeddingProvider: p, EmbeddingBaseURL: "http://emb.example", EmbeddingAPIKey: "k"}
		if u, k := cfg.EmbeddingEndpoint(); u != "" || k != "" {
			t.Fatalf("%s: EmbeddingEndpoint = %q, %q; want none", p, u, k)
		}
	}
	cfg := Config{EmbeddingProvider: "ollama", OllamaHost: "http://ollama.example:11434", EmbeddingBaseURL: "http://emb.example"}
	if u, _ := cfg.EmbeddingEndpoint(); u != "http://ollama.example:11434" {
		t.Fatalf("ollama: EmbeddingEndpoint = %q", u)
	}
}

// Choosing the embedded llama-server must not be redirected by a separate
// embedding server in the config or the environment.
func TestUseEmbeddedEmbeddingServerWinsOverEmbeddingURL(t *testing.T) {
	clearEmbeddingEnv(t)
	t.Setenv(EmbeddingBaseURLEnv, "http://env-emb.example")
	cfg := Config{EmbeddingProvider: "llamacpp", EmbeddingBaseURL: "http://emb.example", EmbeddingAPIKey: "k"}
	cfg.UseEmbeddedEmbeddingServer("http://127.0.0.1:5555")
	u, k := cfg.EmbeddingEndpoint()
	if u != "http://127.0.0.1:5555" || k != "gleann-embedded" {
		t.Fatalf("EmbeddingEndpoint = %q, %q; want the embedded server", u, k)
	}
	if cfg.EmbeddingBaseURL != "" || cfg.EmbeddingAPIKey != "" {
		t.Fatalf("separate embedding settings were kept: %q %q", cfg.EmbeddingBaseURL, cfg.EmbeddingAPIKey)
	}
}

func TestEmbeddingAPIKeyIsRedactedAndBoundToItsEndpoint(t *testing.T) {
	prev := Config{OpenAIBaseURL: "http://chat", EmbeddingBaseURL: "http://emb", EmbeddingAPIKey: "secret"}
	if got := prev.Redacted().EmbeddingAPIKey; got != RedactedSecret {
		t.Fatalf("Redacted embedding key = %q", got)
	}
	same := prev.Redacted()
	same.RestoreRedactedSecrets(prev)
	if same.EmbeddingAPIKey != "secret" {
		t.Fatalf("key not restored for an unchanged endpoint: %q", same.EmbeddingAPIKey)
	}
	moved := prev.Redacted()
	moved.EmbeddingBaseURL = "http://attacker"
	moved.RestoreRedactedSecrets(prev)
	if moved.EmbeddingAPIKey != "" {
		t.Fatalf("key kept for a changed embedding endpoint: %q", moved.EmbeddingAPIKey)
	}
	// The key follows openai_base_url while embedding_base_url is empty.
	prev2 := Config{OpenAIBaseURL: "http://chat", EmbeddingAPIKey: "secret"}
	moved2 := prev2.Redacted()
	moved2.OpenAIBaseURL = "http://attacker"
	moved2.RestoreRedactedSecrets(prev2)
	if moved2.EmbeddingAPIKey != "" {
		t.Fatalf("key kept after the shared endpoint changed: %q", moved2.EmbeddingAPIKey)
	}
}
