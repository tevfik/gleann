package gleann

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// ErrOpenAIEndpointUnset is returned when the openai provider is used without
// an endpoint. gleann never picks OpenAI's cloud on its own: indexed text and
// questions only leave the machine for api.openai.com when that URL was set
// explicitly (openai_base_url, --openai-base-url or OPENAI_BASE_URL).
var ErrOpenAIEndpointUnset = errors.New("openai endpoint not set: set openai_base_url " +
	"(gleann config set openai_base_url <url>) or OPENAI_BASE_URL to your OpenAI-compatible server; " +
	"use https://api.openai.com/v1 to send data to OpenAI's cloud")

// OpenAICloudURL is OpenAI's own API endpoint. It is only used when a user
// sets it; it is never a default.
const OpenAICloudURL = "https://api.openai.com"

// NormalizeOpenAIBaseURL trims whitespace, trailing slashes and a trailing
// "/v1" from an OpenAI-compatible base URL. Callers append "/v1/...", so both
// "http://host:8000" and "http://host:8000/v1" (the form most servers
// document) reach the same paths.
func NormalizeOpenAIBaseURL(u string) string {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	u = strings.TrimSuffix(u, "/v1")
	return strings.TrimRight(u, "/")
}

// ResolveOpenAIBaseURL returns the normalised OpenAI-compatible endpoint:
// configured when non-empty, otherwise OPENAI_BASE_URL. It returns "" when
// neither is set, never OpenAI's cloud; callers must then fail with
// ErrOpenAIEndpointUnset.
func ResolveOpenAIBaseURL(configured string) string {
	if u := NormalizeOpenAIBaseURL(configured); u != "" {
		return u
	}
	return NormalizeOpenAIBaseURL(os.Getenv("OPENAI_BASE_URL"))
}

// IsOpenAICloud reports whether u points at OpenAI's own API.
func IsOpenAICloud(u string) bool {
	u = strings.ToLower(NormalizeOpenAIBaseURL(u))
	return u == OpenAICloudURL || u == "http://api.openai.com"
}

// cleanOllamaHost drops the onboarding placeholder "(auto-scan ...)" that a
// model-directory provider may leave in ollama_host.
func cleanOllamaHost(h string) string {
	if strings.Contains(h, "(auto-scan") {
		return ""
	}
	return strings.TrimSpace(h)
}

// ChatEndpoint returns the base URL and API key the chat client must use for
// provider p. Each provider only ever gets its own endpoint and its own key:
//
//   - ollama: ollama_host (else OLLAMA_HOST, else the local default) and the
//     Ollama key (or OLLAMA_API_KEY);
//   - openai: openai_base_url and the OpenAI key. An empty base URL stays
//     empty (NewChat then tries OPENAI_BASE_URL and otherwise fails); the
//     Ollama host is never used as an OpenAI endpoint;
//   - anthropic: empty, so NewChat applies api.anthropic.com and
//     ANTHROPIC_API_KEY (Config holds no Anthropic key);
//   - other providers (eif, mock, ...): empty.
func (c Config) ChatEndpoint(p LLMProvider) (baseURL, apiKey string) {
	switch p {
	case "", LLMOllama:
		host := cleanOllamaHost(c.OllamaHost)
		if host == "" {
			host = os.Getenv("OLLAMA_HOST")
		}
		if host == "" {
			host = DefaultOllamaHost
		}
		return host, ResolveOllamaAPIKey(c.OllamaAPIKey)
	case LLMOpenAI:
		return NormalizeOpenAIBaseURL(c.OpenAIBaseURL), c.OpenAIAPIKey
	case LLMAnthropic:
		return "", c.AnthropicAPIKey
	default:
		return "", ""
	}
}

// ApplyChatEndpoint sets cc.BaseURL and cc.APIKey from c for cc.Provider, and
// whether the chat translates questions for the search.
// Call it after the provider is final (saved config, flags, request fields),
// so a provider switch never keeps the previous provider's endpoint or key.
func (c Config) ApplyChatEndpoint(cc *ChatConfig) {
	cc.BaseURL, cc.APIKey = c.ChatEndpoint(cc.Provider)
	cc.NoTranslate = !c.TranslatesQuestions()
}

// TranslatesQuestions reports whether chats and the OpenAI proxy translate a
// question in another language than the index for the search: yes unless
// translate_questions is false.
func (c Config) TranslatesQuestions() bool {
	return c.TranslateQuestions == nil || *c.TranslateQuestions
}

// Environment variables that point the openai embedding provider at its own
// server. They beat the config keys (unlike OPENAI_BASE_URL, which only fills
// an unset openai_base_url): a deployment sets them per process.
const (
	EmbeddingBaseURLEnv = "GLEANN_EMBEDDING_BASE_URL"
	EmbeddingAPIKeyEnv  = "GLEANN_EMBEDDING_API_KEY"
)

// openAIEmbeddingEndpoint resolves the server the openai embedding provider
// talks to. The embedding endpoint (GLEANN_EMBEDDING_BASE_URL, else
// embedding_base_url) wins; otherwise openai_base_url, as before.
//
// The API key is paired with the endpoint: embedding key
// (GLEANN_EMBEDDING_API_KEY, else embedding_api_key) first; when the separate
// embedding URL is in use and no embedding key is set the key stays empty, so
// openai_api_key (meant for the chat server) is never sent to another server;
// otherwise openai_api_key.
func (c Config) openAIEmbeddingEndpoint() (baseURL, apiKey string) {
	baseURL, apiKey, _ = c.openAIEmbeddingTarget()
	return baseURL, apiKey
}

// EmbeddingKeyIsOwn reports whether the openai embedding provider talks to a
// separate embedding server: then the key from EmbeddingEndpoint is the only
// one that may be sent there, with no fallback to any environment variable.
func (c Config) EmbeddingKeyIsOwn() bool {
	if c.EmbeddingProvider != "openai" {
		return false
	}
	_, _, separate := c.openAIEmbeddingTarget()
	return separate
}

func (c Config) openAIEmbeddingTarget() (baseURL, apiKey string, separate bool) {
	if c.EmbeddedEmbedding {
		return NormalizeOpenAIBaseURL(c.OpenAIBaseURL), c.OpenAIAPIKey, false
	}
	baseURL = NormalizeOpenAIBaseURL(os.Getenv(EmbeddingBaseURLEnv))
	if baseURL == "" {
		baseURL = NormalizeOpenAIBaseURL(c.EmbeddingBaseURL)
	}
	separate = baseURL != ""
	if !separate {
		baseURL = NormalizeOpenAIBaseURL(c.OpenAIBaseURL)
	}
	switch {
	case strings.TrimSpace(os.Getenv(EmbeddingAPIKeyEnv)) != "":
		apiKey = strings.TrimSpace(os.Getenv(EmbeddingAPIKeyEnv))
	case c.EmbeddingAPIKey != "":
		apiKey = c.EmbeddingAPIKey
	case !separate:
		apiKey = c.OpenAIAPIKey
	}
	return baseURL, apiKey, separate
}

// UseEmbeddedEmbeddingServer points c at the llama-server gleann started for
// its embeddings: provider openai, the server's URL and a placeholder key.
// A separate embedding server (embedding_base_url or its environment
// variable) is ignored from here on: choosing the embedded server explicitly
// must not send the corpus elsewhere.
func (c *Config) UseEmbeddedEmbeddingServer(baseURL string) {
	c.EmbeddingProvider = "openai"
	c.OpenAIBaseURL = baseURL
	c.OpenAIAPIKey = "gleann-embedded"
	c.EmbeddingBaseURL = ""
	c.EmbeddingAPIKey = ""
	c.EmbeddedEmbedding = true
}

// EmbeddingEndpoint returns the base URL and API key for the configured
// embedding provider, under the same rule as ChatEndpoint: the openai
// provider gets the embedding endpoint (embedding_base_url, else
// openai_base_url; never the Ollama host); gemini, eif and local providers
// never get the OpenAI key.
func (c Config) EmbeddingEndpoint() (baseURL, apiKey string) {
	switch c.EmbeddingProvider {
	case "", "ollama":
		return cleanOllamaHost(c.OllamaHost), ResolveOllamaAPIKey(c.OllamaAPIKey)
	case "openai":
		return c.openAIEmbeddingEndpoint()
	case "llamacpp":
		// A started embedded server rewrites the provider to openai; a
		// configured llama-server is reached through openai_base_url, else
		// the embedding package's local default.
		u := NormalizeOpenAIBaseURL(c.OpenAIBaseURL)
		if u == "" {
			return "", ""
		}
		return u, c.OpenAIAPIKey
	case "eif", "bitllm", "gemini":
		// eif/bitllm run in process; gemini reads GEMINI_API_KEY / GOOGLE_API_KEY.
		return "", ""
	default:
		return cleanOllamaHost(c.OllamaHost), ""
	}
}

// NormalizeOllamaHost turns an Ollama host as users write it into a base URL,
// the way Ollama's own client reads OLLAMA_HOST:
//
//   - no scheme means http; a bare number is a port on localhost;
//   - no port means 11434 only when no scheme was given; an explicit
//     http:// or https:// URL without a port keeps the scheme default (80,
//     443), as Ollama's client and earlier gleann did (a reverse proxy);
//   - an empty host (":11434") and the bind-all addresses 0.0.0.0 and ::,
//     which Ollama documents for the server's bind, connect to 127.0.0.1 and
//     [::1];
//   - a trailing slash is dropped.
//
// An empty input stays empty; an input that cannot be parsed is returned
// trimmed, unchanged.
func NormalizeOllamaHost(h string) string {
	h = strings.TrimSpace(h)
	if h == "" {
		return ""
	}
	if _, err := strconv.Atoi(h); err == nil {
		h = "localhost:" + h
	}
	schemeGiven := strings.Contains(h, "://")
	if !schemeGiven {
		// A bare IPv6 address ("::1") needs brackets before a port is added.
		if strings.Count(h, ":") > 1 && !strings.HasPrefix(h, "[") {
			h = "[" + h + "]"
		}
		h = "http://" + h
	}
	u, err := url.Parse(h)
	if err != nil {
		return strings.TrimRight(h, "/")
	}
	host := u.Hostname()
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	port := u.Port()
	if port == "" && !schemeGiven {
		port = "11434"
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	out := u.Scheme + "://" + host + strings.TrimRight(u.Path, "/")
	return out
}

// ResolveOllamaHost is the single place that decides which Ollama server a
// command talks to. Precedence: explicit flag > OLLAMA_HOST > saved config >
// DefaultOllamaHost. Every setup, bootstrap, doctor and serve path uses it, so
// none of them can probe localhost:11434 while OLLAMA_HOST says otherwise.
func ResolveOllamaHost(flagHost, cfgHost string) string {
	for _, h := range []string{flagHost, os.Getenv("OLLAMA_HOST"), cleanOllamaHost(cfgHost)} {
		if h = NormalizeOllamaHost(h); h != "" {
			return h
		}
	}
	return DefaultOllamaHost
}
