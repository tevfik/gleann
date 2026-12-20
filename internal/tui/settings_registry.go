package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/modules/settings"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Settings lists gleann's own settings once (~/.gleann/config.json). The web
// UI (GET/PUT /api/settings), the TUI settings screen and the setup wizard's
// summary all edit through it, so they offer the same fields, defaults,
// options and checks. A config value no field covers fails
// TestSettingsCoverEveryConfigKey.
func Settings() *settings.Registry[OnboardResult] {
	fields := settingsFields()
	for i := range fields {
		if fields[i].Key == "proxy_upstreams" && proxyUpstreamsEnvLocked() {
			// The environment replaces the list for this process: say so next to the value, which then shows
			// the list in effect (see loadSettings).
			fields[i].Label += " (set by GLEANN_PROXY_UPSTREAMS)"
			fields[i].Help = "LOCKED: GLEANN_PROXY_UPSTREAMS is set and replaces this list; the value shown is the one in " +
				"effect, and a list saved here takes effect only when the variable is unset. " + fields[i].Help
		}
		if fields[i].Type == settings.Secret {
			fields[i].Check = keepStoredSecret(fields[i].Key, fields[i].Check)
		}
	}
	return &settings.Registry[OnboardResult]{
		Title:      "gleann",
		ModelsPath: "/api/models/catalog",
		Note:       "Saved to ~/.gleann/config.json. Restart `gleann serve` (and the MCP server) to apply.",
		Apply:      settings.Live,
		Load:       loadSettings,
		Save: func(c *OnboardResult) error {
			if c.embMaxCharsLoaded {
				c.EmbeddingMaxChars = nil
				if c.embMaxChars >= 0 {
					v := c.embMaxChars
					c.EmbeddingMaxChars = &v
				}
			}
			if err := applyPromptTexts(c); err != nil {
				return err
			}
			c.CORSOrigins = splitOrigins(c.corsText)
			c.AllowedRoots = splitRoots(c.rootsText)
			c.ProxyResponseHeaders = gleann.SplitProxyResponseHeaders(c.proxyHeadersText)
			// An edited list is checked again and stored in canonical form; one left as it was loaded (a hand edit
			// that never passed the check) is kept, and dropped entry by entry when a request uses it.
			if c.proxyUpstreamsText != c.proxyUpstreamsShown {
				ups, err := gleann.NormalizeProxyUpstreams(gleann.SplitProxyUpstreams(c.proxyUpstreamsText))
				if err != nil {
					return err
				}
				c.ProxyUpstreams = ups
				if proxyUpstreamsEnvLocked() {
					c.notices = append(c.notices, Notice{Key: "proxy_upstreams", Message: proxyUpstreamsEnvNotice})
				}
			}
			if c.ragLoaded && !reflect.DeepEqual(c.rag, c.ragInitial) {
				v := c.rag.Validate()
				c.RAG = &v
			}
			return saveExactAdjusted(configPath(), *c, nil, false, func(cur map[string]json.RawMessage, set map[string]any, remove *[]string) {
				dropEmbeddingKeyOfMovedEndpoint(cur, c, set, remove)
			})
		},
		BeforeSave: func(c *OnboardResult) { c.Completed = true },
		Validate:   validateSettings,
		// Install state, lists edited elsewhere (roles, format text in
		// `gleann config`), the llama.cpp download defaults, and the
		// first-run no-Ollama guidance (written by auto-setup/bootstrap).
		Internal: []string{"completed", "llamacpp_config", "install_path", "install_completions", "roles", "format_text", "setup_notice", "rag"},
		Fields:   fields,
	}
}

// ParsePromptTemplate returns the prefix a prompt template setting stands for. The settings layer cuts surrounding
// whitespace, so a value in double quotes is read as a Go string literal: "query: " keeps its space and "Q:\n"
// its line break. Anything else is the text itself, kept as given (`gleann config set` passes its argument
// untrimmed; the settings layer has trimmed what it passes).
func ParsePromptTemplate(s string) (string, error) {
	if t := strings.TrimSpace(s); len(t) >= 2 && t[0] == '"' && t[len(t)-1] == '"' {
		u, err := strconv.Unquote(t)
		if err != nil {
			return "", fmt.Errorf("a quoted prefix must be a valid Go string literal: %w", err)
		}
		return u, nil
	}
	return s, nil
}

// promptTemplateText is the form a prefix takes in the settings screens: itself, or Go-quoted when trimming or
// showing it raw would change or break it (surrounding whitespace, control characters, or a pair of double quotes
// around it), so what is shown and confirmed reads back as the same prefix.
func promptTemplateText(p string) string {
	if p == "" {
		return ""
	}
	quoted := len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"'
	if quoted || p != strings.TrimSpace(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return strconv.Quote(p)
	}
	return p
}

// applyPromptTexts stores the prompt templates the screens edited into the saved fields; a text left as loaded
// keeps its saved field untouched.
func applyPromptTexts(c *OnboardResult) error {
	for i, t := range []struct {
		text string
		dst  *string
		key  string
	}{{c.buildPromptText, &c.BuildPromptTemplate, "build_prompt_template"}, {c.queryPromptText, &c.QueryPromptTemplate, "query_prompt_template"}} {
		if t.text == c.promptShown[i] {
			continue
		}
		p, err := ParsePromptTemplate(t.text)
		if err != nil {
			return fmt.Errorf("%s: %w", t.key, err)
		}
		*t.dst = p
		c.promptShown[i] = t.text
	}
	return nil
}

func promptPlaceholder(other func(*OnboardResult) string) func(*OnboardResult) string {
	return func(c *OnboardResult) string {
		if other(c) != "" {
			return "none (the other prefix is set, so the automatic ones are off)"
		}
		return "automatic for e5 and EmbeddingGemma, else none"
	}
}

func checkPromptTemplate(key string) func(*OnboardResult, any) (any, error) {
	return func(_ *OnboardResult, v any) (any, error) {
		if _, err := ParsePromptTemplate(fmt.Sprint(v)); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		return v, nil
	}
}

// SettingsHandler serves reg like reg.Handler(nil) and adds a "notices" list to a successful PUT answer when the
// save did something the request did not ask for (see Notice). Saves are serialised so a notice reaches the request
// that caused it.
func SettingsHandler(reg *settings.Registry[OnboardResult]) http.Handler {
	var mu sync.Mutex
	var notices []Notice
	save := reg.Save
	reg.Save = func(c *OnboardResult) error {
		err := save(c)
		notices = append(notices, c.notices...)
		return err
	}
	inner := reg.Handler(nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			inner.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		notices = nil
		rec := httptest.NewRecorder()
		inner.ServeHTTP(rec, r)
		body := rec.Body.Bytes()
		if rec.Code == http.StatusOK && len(notices) > 0 {
			var m map[string]any
			if json.Unmarshal(body, &m) == nil {
				m["notices"] = notices
				if b, err := json.Marshal(m); err == nil {
					body = append(b, '\n')
				}
			}
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(body)
	})
}

// keepStoredSecret makes a submitted secret that equals the redaction marker
// (a client that round-trips what a GET showed) mean "unchanged": the stored
// value stays instead of the marker being saved as the key. Any other
// submission is recorded as sent, which Save uses to tell a re-entered key
// from one that was left alone.
func keepStoredSecret(key string, next func(*OnboardResult, any) (any, error)) func(*OnboardResult, any) (any, error) {
	return func(c *OnboardResult, v any) (any, error) {
		if s, _ := v.(string); s == gleann.RedactedSecret {
			return storedSecret(c, key), nil
		}
		if c.secretsSent == nil {
			c.secretsSent = map[string]bool{}
		}
		c.secretsSent[key] = true
		if next != nil {
			return next(c, v)
		}
		return v, nil
	}
}

// storedSecret returns the current value of the secret setting key.
func storedSecret(c *OnboardResult, key string) string {
	switch key {
	case "openai_api_key":
		return c.OpenAIKey
	case "ollama_api_key":
		return c.OllamaAPIKey
	case "anthropic_api_key":
		return c.AnthropicKey
	case "embedding_api_key":
		return c.EmbeddingAPIKey
	}
	if f, ok := Settings().Field(key); ok {
		if p, ok := f.Bind(c).(*string); ok {
			return *p
		}
	}
	return ""
}

// proxyUpstreamsEnvNotice is shown when a save changes proxy_upstreams while the environment variable replaces it.
const proxyUpstreamsEnvNotice = "GLEANN_PROXY_UPSTREAMS is set in the server's environment and replaces this list, " +
	"so the saved list takes effect only when that variable is unset."

// proxyUpstreamsEnvLocked reports whether GLEANN_PROXY_UPSTREAMS names any server (it then replaces proxy_upstreams).
func proxyUpstreamsEnvLocked() bool {
	return len(gleann.SplitProxyUpstreams(os.Getenv("GLEANN_PROXY_UPSTREAMS"))) > 0
}

// Notice is a message a save wants its caller to show: the save succeeded but did something the user did not ask
// for. PUT /api/settings returns them as "notices", the TUI settings screen appends them to its status line.
type Notice struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

const embeddingKeyDroppedMessage = "The embedding server changed, so the stored embedding_api_key was removed " +
	"(it is never sent to a server it was not entered for). Enter the key again to keep using one."

// sameEndpoint reports whether two base URLs name the same server: spaces, trailing slashes and a trailing /v1 are
// ignored, and so is the case of the scheme and host.
func sameEndpoint(a, b string) bool {
	norm := func(u string) string {
		u = gleann.NormalizeOpenAIBaseURL(u)
		if p, err := url.Parse(u); err == nil && p.Host != "" {
			p.Scheme, p.Host = strings.ToLower(p.Scheme), strings.ToLower(p.Host)
			return p.String()
		}
		return u
	}
	return norm(a) == norm(b)
}

// dropEmbeddingKeyOfMovedEndpoint removes embedding_api_key from the write when the endpoint it belongs to
// (embedding_base_url, else openai_base_url) really changed against cur, the keys stored on disk (supplied by the
// writer inside its read-modify-write), and the request did not send a key: the stored key is never sent to a server
// it was not entered for. A cosmetic edit of the URL keeps the key. The drop is recorded in c.notices.
func dropEmbeddingKeyOfMovedEndpoint(cur map[string]json.RawMessage, c *OnboardResult, set map[string]any, remove *[]string) {
	if c.secretsSent["embedding_api_key"] {
		return
	}
	str := func(k string) string {
		var v string
		_ = json.Unmarshal(cur[k], &v)
		return v
	}
	if str("embedding_api_key") == "" {
		return
	}
	endpoint := func(embedding, openai string) string {
		if embedding != "" {
			return embedding
		}
		return openai
	}
	if sameEndpoint(endpoint(str("embedding_base_url"), str("openai_base_url")), endpoint(c.EmbeddingBaseURL, c.OpenAIBaseURL)) {
		return
	}
	c.EmbeddingAPIKey = ""
	delete(set, "embedding_api_key")
	*remove = append(*remove, "embedding_api_key")
	c.notices = append(c.notices, Notice{Key: "embedding_api_key", Message: embeddingKeyDroppedMessage})
}

// Upper bounds of the embedding tuning settings, shared by the registry and
// `gleann config set`.
const (
	EmbeddingBatchSizeMax   = 4096
	EmbeddingConcurrencyMax = 256
	EmbeddingMaxCharsMax    = 1000000
	RerankMaxCharsMax       = 1000000
)

const (
	groupEmbedding    = "Embedding"
	groupLLM          = "Language model"
	groupReranker     = "Reranker"
	groupRetrieval    = "Retrieval & Graph"
	groupProviders    = "Provider endpoints & keys"
	groupIndex        = "Indexes"
	groupChat         = "Chat"
	groupServices     = "Services"
	groupCLI          = "Command line"
	groupExperimental = "Experimental"
)

func settingsFields() []settings.Field[OnboardResult] {
	type F = settings.Field[OnboardResult]
	modelField := func(key, label, help string, kind string, bind func(c *OnboardResult) any, provider func(c *OnboardResult) string) F {
		return F{Key: key, Label: label, Type: settings.Select, Group: groupEmbedding, Help: help, AllowCustom: true,
			Bind:        bind,
			OptionsFrom: func(c *OnboardResult) ([]settings.Option, error) { return modelOptions(c, provider(c), kind) }}
	}
	embProvider := func(c *OnboardResult) string { return c.EmbeddingProvider }
	codeEmbProvider := func(c *OnboardResult) string {
		if c.CodeEmbeddingProvider != "" {
			return c.CodeEmbeddingProvider
		}
		return c.EmbeddingProvider
	}
	docEmbProvider := func(c *OnboardResult) string {
		if c.DocEmbeddingProvider != "" {
			return c.DocEmbeddingProvider
		}
		return c.EmbeddingProvider
	}
	llmProvider := func(c *OnboardResult) string { return c.LLMProvider }

	emb := modelField("embedding_model", "Embedding model", "Model that turns passages and queries into vectors. "+
		"Changing it requires rebuilding existing indexes. Multilingual / Turkish: multilingual-e5-small (fast) or bge-m3 (best, 5x slower).",
		modelcatalog.Embedding, func(c *OnboardResult) any { return &c.EmbeddingModel }, embProvider)
	code := modelField("code_embedding_model", "Code embedding model", "Used for source code in mixed indexes. Empty = the embedding model.",
		modelcatalog.Embedding, func(c *OnboardResult) any { return &c.CodeEmbeddingModel }, codeEmbProvider)
	docs := modelField("doc_embedding_model", "Docs embedding model", "Used for documents in mixed indexes. Empty = the embedding model.",
		modelcatalog.Embedding, func(c *OnboardResult) any { return &c.DocEmbeddingModel }, docEmbProvider)
	llm := modelField("llm_model", "LLM model", "Model that writes answers in ask and chat.",
		modelcatalog.LLM, func(c *OnboardResult) any { return &c.LLMModel }, llmProvider)
	llm.Group = groupLLM
	mm := modelField("multimodal_model", "Multimodal model", "Vision model for images (e.g. minicpm-v, llava). Empty = off.",
		modelcatalog.LLM, func(c *OnboardResult) any { return &c.MultimodalModel }, llmProvider)
	mm.Group = groupLLM

	return []F{
		// ── Embedding ──
		{Key: "embedding_provider", Label: "Embedding provider", Type: settings.Select, Group: groupEmbedding,
			Help: "Where embeddings are computed. Built-in (bitllm.c) runs GGUF models inside gleann and is the fastest " +
				"choice on a CPU; Ollama and OpenAI-compatible servers are reached over HTTP.",
			Options: embeddingProviderOptions(),
			Bind:    func(c *OnboardResult) any { return &c.EmbeddingProvider },
			Apply:   settings.Restart, // the server starts the embedded llama-server only at start-up
			Check:   checkProvider("embedding")},
		emb,
		{Key: "code_embedding_provider", Label: "Code embedding provider", Type: settings.Select, Group: groupEmbedding,
			Help: "Optional provider override for source code indexing (e.g. built-in bitllm.c for code while docs use OpenAI or Ollama). " +
				"Empty = use the default embedding provider.",
			Options: roleEmbeddingProviderOptions(),
			Bind:    func(c *OnboardResult) any { return &c.CodeEmbeddingProvider },
			Apply:   settings.Restart,
			Check:   checkProvider("embedding")},
		code,
		{Key: "doc_embedding_provider", Label: "Docs embedding provider", Type: settings.Select, Group: groupEmbedding,
			Help: "Optional provider override for document indexing (e.g. OpenAI-compatible server for docs while code uses built-in bitllm.c). " +
				"Empty = use the default embedding provider.",
			Options: roleEmbeddingProviderOptions(),
			Bind:    func(c *OnboardResult) any { return &c.DocEmbeddingProvider },
			Apply:   settings.Restart,
			Check:   checkProvider("embedding")},
		docs,
		{Key: "embedding_base_url", Label: "Embedding server URL", Type: settings.Text, Group: groupEmbedding,
			Help: "A separate OpenAI-compatible server for embeddings (used when any embedding provider is openai). Empty = the OpenAI-compatible URL " +
				"below, which then serves chat and embeddings. GLEANN_EMBEDDING_BASE_URL overrides it.",
			Bind:  func(c *OnboardResult) any { return &c.EmbeddingBaseURL },
			Check: checkHTTPURL},
		{Key: "embedding_api_key", Label: "Embedding server API key", Type: settings.Secret, Group: groupEmbedding,
			Help: "Bearer key for the embedding server URL. It is the only key sent there: the OpenAI API key is not used for a " +
				"separate embedding server. GLEANN_EMBEDDING_API_KEY overrides it.",
			Bind: func(c *OnboardResult) any { return &c.EmbeddingAPIKey }},
		{Key: "embedding_batch_size", Label: "Embedding batch size", Type: settings.Number, Group: groupEmbedding,
			Help: "Texts per embedding request. 0 = the provider default (Ollama 256, llama.cpp 32, built-in 64, others 100).",
			Min:  settings.F(0), Max: settings.F(EmbeddingBatchSizeMax), Step: settings.F(1),
			Bind: func(c *OnboardResult) any { return &c.EmbeddingBatchSize }},
		{Key: "embedding_concurrency", Label: "Embedding concurrency", Type: settings.Number, Group: groupEmbedding,
			Help: "Embedding requests in flight at once. 0 = the provider default (Ollama and llama.cpp 2, built-in 1, others 20).",
			Min:  settings.F(0), Max: settings.F(EmbeddingConcurrencyMax), Step: settings.F(1),
			Bind: func(c *OnboardResult) any { return &c.EmbeddingConcurrency }},
		{Key: "embedding_max_chars", Label: "Embedding character cut", Type: settings.Number, Group: groupEmbedding,
			Help: "Longest text, in characters, sent to the embedder. -1 = the default: a token-limit estimate per model " +
				"(none for the built-in engine, which tokenizes itself). 0 = never cut: the whole text goes to a server that " +
				"truncates by tokens itself. A positive value is a hard cap. Changing it changes the vectors of long passages: " +
				"rebuild existing indexes.",
			Min: settings.F(-1), Max: settings.F(EmbeddingMaxCharsMax), Step: settings.F(100),
			Bind: func(c *OnboardResult) any { return &c.embMaxChars }},

		// ── Language model ──
		{Key: "llm_provider", Label: "LLM provider", Type: settings.Select, Group: groupLLM,
			Help:    "Where answers are generated.",
			Options: llmProviderOptions(),
			Bind:    func(c *OnboardResult) any { return &c.LLMProvider },
			Apply:   settings.Restart, // the server starts the embedded llama-server only at start-up
			Check:   checkProvider("llm")},
		llm, mm,

		// ── Reranker ──
		{Key: "rerank_enabled", Label: "Rerank results", Type: settings.Bool, Group: groupReranker,
			Help: "Re-score the best candidates with a cross-encoder before answering. Clearly better on hard and " +
				"multilingual questions (+6 to +9 nDCG@10 on Turkish), costs about 0.4 s per query with the recommended model.",
			Bind: func(c *OnboardResult) any { return &c.RerankEnabled }},
		{Key: "rerank_provider", Label: "Reranker engine", Type: settings.Select, Group: groupReranker, Default: string(gleann.RerankerAuto),
			Help: "auto: the built-in bitllm.c reranker when this build has it and the model is a local GGUF, " +
				"otherwise the embedding provider. Ollama has no cross-encoder API: pick eif, or llamacpp with a llama-server --reranking.",
			VisibleIf: &settings.Cond{Key: "rerank_enabled", Equals: true},
			Options:   rerankProviderOptions(),
			Bind:      func(c *OnboardResult) any { return &c.RerankProvider },
			Check: func(c *OnboardResult, v any) (any, error) {
				if v == string(gleann.RerankerEIF) && !gleann.EIFRerankAvailable() {
					return nil, errors.New("this gleann build has no built-in reranker (needs the eif build, e.g. gleann-full)")
				}
				return v, nil
			}},
		{Key: "rerank_model", Label: "Reranker model", Type: settings.Select, Group: groupReranker, AllowCustom: true,
			Help: "Leave empty for the built-in default: MS MARCO MiniLM-L6 for code results (when downloaded) and mMiniLMv2 mMARCO " +
				"(multilingual, ~0.4 s per query on a CPU) for documents. BGE Reranker v2 M3 is the most " +
				"accurate but ~3 s per query on a CPU (up to 13 s on long passages): pick it with a GPU server or for batch work. " +
				"Built-in models are Q8_0 GGUF files in ~/.gleann/models; download them under Models.",
			VisibleIf:   &settings.Cond{Key: "rerank_enabled", Equals: true},
			Bind:        func(c *OnboardResult) any { return &c.RerankModel },
			OptionsFrom: rerankModelOptions,
			Placeholder: func(c *OnboardResult) string { return resolvedReranker(c).Model }},
		{Key: "rerank_url", Label: "Reranker server URL", Type: settings.Text, Group: groupReranker,
			Help: "A llama-server started with --reranking, e.g. http://127.0.0.1:8791. Setting it selects the llamacpp engine " +
				"when the engine is auto. Empty = http://localhost:8787 for the llamacpp engine.",
			VisibleIf: &settings.Cond{Key: "rerank_enabled", Equals: true},
			Bind:      func(c *OnboardResult) any { return &c.RerankURL },
			Check:     checkHTTPURL},
		{Key: "rerank_max_chars", Label: "Reranker character cut", Type: settings.Number, Group: groupReranker,
			Help: "Each candidate is cut to this many characters before the reranker reads it. 0 = the default for the engine " +
				"(the built-in engine: see docs/configuration.md; a server: no cut, but never more than the server's context). " +
				"-1 = never cut. Longer is more accurate and slower.",
			VisibleIf: &settings.Cond{Key: "rerank_enabled", Equals: true},
			Min:       settings.F(-1), Max: settings.F(RerankMaxCharsMax), Step: settings.F(100),
			Bind: func(c *OnboardResult) any { return &c.RerankMaxChars }},
		{Key: "expand", Label: "Expand questions (HyDE)", Type: settings.Bool, Group: groupReranker,
			Help: "Before searching, the language model sketches the code that would answer a natural-language question, " +
				"and the search uses it too. On gleann's code benchmark question MRR rose by 0.14 with a 9B model; costs one LLM call " +
				"(1-3 s on a GPU) per new question. Identifier queries are never expanded. Best together with reranking.",
			Bind: func(c *OnboardResult) any { return &c.QueryExpand }},
		{Key: "expand_model", Label: "Expansion model", Type: settings.Text, Group: groupReranker,
			Help:      "LLM that writes the hypothetical code (empty = the chat model). Use a capable model (about 9B, e.g. qwen3.5:9b): a 3B model gained little on the benchmark.",
			VisibleIf: &settings.Cond{Key: "expand", Equals: true},
			Bind:      func(c *OnboardResult) any { return &c.ExpandModel }},

		// ── Retrieval & Graph ──
		{Key: "rag.retrieval.hybrid_alpha", Label: "Hybrid vector weight", Type: settings.Number, Group: groupRetrieval,
			Help: "0 = pure lexical BM25, 1 = pure vector similarity, default 0.7.",
			Min:  settings.F(0), Max: settings.F(1), Step: settings.F(0.05),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Retrieval.HybridAlpha }},
		{Key: "rag.retrieval.fusion", Label: "Hybrid fusion", Type: settings.Select, Group: groupRetrieval,
			Help: "How vector and lexical scores are fused during hybrid search. Default is RRF; convex combination can improve ranking on some corpora but may increase retrieved context token usage.",
			Options: settings.Opts(
				gleann.FusionRRF, "RRF — Reciprocal Rank Fusion (default)",
				gleann.FusionConvex, "Convex combination (normalized score blend)"),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Retrieval.Fusion }},
		{Key: "rag.retrieval.adaptive_alpha", Label: "Adaptive hybrid alpha", Type: settings.Bool, Group: groupRetrieval,
			Help: "Opt-in (default off): automatically lower vector weight for identifier, code-symbol, and structured numeric queries. Pairs well with convex fusion.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Retrieval.AdaptiveAlpha }},
		{Key: "rag.retrieval.doc_prior", Label: "Document prior & title boost", Type: settings.Bool, Group: groupRetrieval,
			Help: "Opt-in (default off): blend passage scores with top-document prior and title/source/year matching. No reindex or LLM cost; has no effect on single-document indexes.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Retrieval.DocPrior }},
		{Key: "rag.retrieval.doc_prior_weight", Label: "Document prior weight", Type: settings.Number, Group: groupRetrieval,
			Help:      "Blend weight for document-level prior (default 0.15).",
			VisibleIf: &settings.Cond{Key: "rag.retrieval.doc_prior", Equals: true},
			Min:       settings.F(0), Max: settings.F(0.5), Step: settings.F(0.05),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Retrieval.DocPriorWeight }},
		{Key: "rag.graph.context", Label: "Code graph context", Type: settings.Bool, Group: groupRetrieval,
			Help: "Enrich search results with callers/callees and symbol context from the code graph.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Graph.Context }},
		{Key: "rag.graph.parent_merge", Label: "Parent-section merge", Type: settings.Bool, Group: groupRetrieval,
			Help: "Auto-merge retrieved sibling chunks into their enclosing document section during ask.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Graph.ParentMerge }},
		{Key: "rag.graph.crossref", Label: "Cross-reference expansion", Type: settings.Bool, Group: groupRetrieval,
			Help: "Deterministically follow section and note cross-references during ask.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Graph.CrossRef }},
		{Key: "rag.context.mode", Label: "Context stage mode", Type: settings.Select, Group: groupRetrieval,
			Help: "Controls how retrieved passages are expanded or budgeted before prompting the LLM.",
			Options: settings.Opts(
				"auto", "auto (default)",
				"expand", "expand — section & crossref expansion",
				"budget", "budget — CELF token-budgeted selection",
				"none", "none — raw search passages"),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Context.Mode }},
		{Key: "rag.context.token_budget", Label: "Context token budget", Type: settings.Number, Group: groupRetrieval,
			Help: "Token budget for CELF context selection (0 = automatic / no hard budget cap).",
			Min:  settings.F(0), Max: settings.F(131072), Step: settings.F(500),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Context.TokenBudget }},
		{Key: "rag.context.tree_search.enabled", Label: "Tree search navigation", Type: settings.Bool, Group: groupRetrieval,
			Help: "Two-stage TOC navigation for long structured documents during ask.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Context.TreeSearch.Enabled }},
		{Key: "rag.context.tree_search.mode", Label: "Tree search mode", Type: settings.Select, Group: groupRetrieval,
			VisibleIf: &settings.Cond{Key: "rag.context.tree_search.enabled", Equals: true},
			Options: settings.Opts(
				gleann.TreeSearchModeLLM, "llm — LLM TOC selection (default)",
				gleann.TreeSearchModeDeterministic, "deterministic (experimental) — lexical/BM25F TOC scoring (0 LLM calls)"),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Context.TreeSearch.Mode }},
		{Key: "rag.context.tree_search.max_sections", Label: "Tree search max sections", Type: settings.Number, Group: groupRetrieval,
			Help:      "Maximum document sections selected by tree search (default 5).",
			VisibleIf: &settings.Cond{Key: "rag.context.tree_search.enabled", Equals: true},
			Min:       settings.F(1), Max: settings.F(20), Step: settings.F(1),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Context.TreeSearch.MaxSections }},
		{Key: "rag.context.tree_search.hybrid_anchors", Label: "Tree search hybrid anchors", Type: settings.Number, Group: groupRetrieval,
			Help:      "Number of top hybrid hits retained alongside tree-selected sections (default 3; 0 = legacy pure tree).",
			VisibleIf: &settings.Cond{Key: "rag.context.tree_search.enabled", Equals: true},
			Min:       settings.F(0), Max: settings.F(20), Step: settings.F(1),
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Context.TreeSearch.HybridAnchors }},

		// ── Provider endpoints & keys ──
		{Key: "ollama_host", Label: "Ollama URL", Type: settings.Text, Group: groupProviders, Default: gleann.DefaultOllamaHost,
			Help: "Used when a provider is ollama.",
			Bind: func(c *OnboardResult) any { return &c.OllamaHost }},
		{Key: "ollama_api_key", Label: "Ollama API key", Type: settings.Secret, Group: groupProviders,
			Help: "Optional bearer key for Ollama behind an auth proxy or a hosted Ollama.",
			Bind: func(c *OnboardResult) any { return &c.OllamaAPIKey }},
		{Key: "openai_base_url", Label: "OpenAI-compatible URL", Type: settings.Text, Group: groupProviders,
			Help: "Base URL of an OpenAI-compatible API (vLLM, LM Studio, llama-server, Ollama's /v1, ...). " +
				"Required for the openai provider: empty is an error, never OpenAI's cloud. " +
				"Enter https://api.openai.com/v1 to send your documents and questions to OpenAI.",
			Placeholder: func(*OnboardResult) string { return "https://api.openai.com/v1" },
			Bind:        func(c *OnboardResult) any { return &c.OpenAIBaseURL }},
		{Key: "openai_api_key", Label: "OpenAI API key", Type: settings.Secret, Group: groupProviders,
			Bind: func(c *OnboardResult) any { return &c.OpenAIKey }},
		{Key: "anthropic_api_key", Label: "Anthropic API key", Type: settings.Secret, Group: groupProviders,
			Bind: func(c *OnboardResult) any { return &c.AnthropicKey }},

		// ── Indexes ──
		{Key: "index_dir", Label: "Index directory", Type: settings.Path, Group: groupIndex, Default: DefaultIndexDir(),
			Apply: settings.Restart,
			Bind:  func(c *OnboardResult) any { return &c.IndexDir }},
		{Key: "backend", Label: "Vector backend", Type: settings.Select, Group: groupIndex, Default: gleann.DefaultConfig().Backend,
			Help:    "Engine for new indexes. HNSW is in memory (fast); DiskANN keeps RAM low; FAISS needs the full build.",
			Options: backendOptions(),
			Bind:    func(c *OnboardResult) any { return &c.Backend }},
		{Key: "storage_mode", Label: "Vector storage", Type: settings.Select, Group: groupIndex, Default: string(gleann.StorageStore),
			Help: "For new indexes. store keeps the vectors: a search embeds only the query (fast). recompute prunes them " +
				"to save disk and re-embeds candidates on every search (much slower). Convert an existing index in " +
				"Indexes → Index Manager (s) or with `gleann index storage <name> --set store|recompute`.",
			Options: settings.Opts(
				string(gleann.StorageStore), "store — keep vectors, fast search (recommended)",
				string(gleann.StorageRecompute), "recompute — prune vectors, smaller, slow search"),
			Bind: func(c *OnboardResult) any { return &c.StorageMode }},
		{Key: "rag.ingestion.enrich_doc_context", Label: "Enrich document context", Type: settings.Bool, Group: groupIndex,
			Help: "Opt-in (default off): prepend compact [Doc: ...] title/source and [Table: ...] caption/unit prefixes to document chunks during build/rebuild to disambiguate colliding headings and tables. Slightly increases chunk size and requires reindexing existing indexes.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Ingestion.EnrichDocContext }},

		// ── Chat ──
		{Key: "temperature", Label: "Temperature", Type: settings.Number, Group: groupChat, Default: 0.7,
			Help: "0 = focused and repeatable, higher = more creative.",
			Min:  settings.F(0.05), Max: settings.F(2), Step: settings.F(0.05),
			Bind: func(c *OnboardResult) any { return &c.Temperature }},
		{Key: "repeat_penalty", Label: "Repeat penalty", Type: settings.Number, Group: groupChat, Default: 1.1,
			Help: "1.0 = off, higher discourages the model from repeating itself.",
			Min:  settings.F(1), Max: settings.F(2), Step: settings.F(0.05),
			Bind: func(c *OnboardResult) any { return &c.RepeatPenalty }},
		{Key: "max_tokens", Label: "Max tokens", Type: settings.Number, Group: groupChat, Default: 2048,
			Help: "Upper limit on the length of one answer.",
			Min:  settings.F(64), Max: settings.F(131072),
			Options: settings.Opts("512", "512", "1024", "1024", "2048", "2048", "4096", "4096", "8192", "8192"),
			Bind:    func(c *OnboardResult) any { return &c.MaxTokens }},
		{Key: "top_k", Label: "Passages per question", Type: settings.Number, Group: groupChat, Default: 10,
			Help: "How many passages are retrieved for each question (top-k).",
			Min:  settings.F(1), Max: settings.F(100),
			Options: settings.Opts("3", "3", "5", "5", "10", "10", "15", "15", "20", "20", "30", "30"),
			Bind:    func(c *OnboardResult) any { return &c.TopK }},
		{Key: "system_prompt", Label: "System prompt", Type: settings.Text, Group: groupChat,
			Help:        "Instructions given to the model before every conversation. Empty = gleann's default.",
			Placeholder: func(*OnboardResult) string { return "gleann default" },
			Bind:        func(c *OnboardResult) any { return &c.SystemPrompt }},

		// ── Services ──
		{Key: "server_enabled", Label: "REST API server", Type: settings.Bool, Group: groupServices, Apply: settings.Restart,
			Help: "Run `gleann serve` (web UI and REST API) as part of the installation.",
			Bind: func(c *OnboardResult) any { return &c.ServerEnabled }},
		{Key: "server_addr", Label: "Server address", Type: settings.Text, Group: groupServices, Default: gleann.DefaultServerAddr,
			Apply: settings.Restart,
			Help:  "host:port of `gleann serve`. 0.0.0.0 exposes it to the network (a token is required).",
			Bind:  func(c *OnboardResult) any { return &c.ServerAddr }},
		{Key: "auth", Label: "API authentication", Type: settings.Select, Group: groupServices, Default: "on",
			Apply: settings.Restart,
			Help: "on: every API call needs a token (gleann token show). off is accepted only while the server " +
				"listens on a loopback address. GLEANN_AUTH overrides it.",
			Options: settings.Opts("on", "on — token required (recommended)", "off", "off — no token (loopback only)"),
			Bind:    func(c *OnboardResult) any { return &c.Auth }},
		{Key: "allowed_roots", Label: "Directories the server may index", Type: settings.Text, Group: groupServices,
			Apply: settings.Restart,
			Help: "Comma-separated directories. Over the REST API (index-path, update docs_root, watch) only paths " +
				"inside them can be indexed. Empty: your home directory. GLEANN_ALLOWED_ROOTS overrides it. " +
				"The command line is not restricted.",
			Bind: func(c *OnboardResult) any { return &c.rootsText }},
		{Key: "cors_origins", Label: "Allowed browser origins", Type: settings.Text, Group: groupServices,
			Apply: settings.Restart,
			Help: "Comma-separated origins (https://app.example.com) whose web pages may call the API. " +
				"Empty: none besides the built-in web UI. GLEANN_CORS_ORIGINS adds more.",
			Bind: func(c *OnboardResult) any { return &c.corsText },
			Check: func(_ *OnboardResult, v any) (any, error) {
				origins := splitOrigins(fmt.Sprint(v))
				for _, o := range origins {
					if o == "*" || !(strings.HasPrefix(o, "http://") || strings.HasPrefix(o, "https://")) {
						return nil, fmt.Errorf("%q is not an origin like https://app.example.com (wildcards are not allowed)", o)
					}
				}
				return strings.Join(origins, ", "), nil
			}},
		{Key: "rate_limit", Label: "Rate limit (req/s)", Type: settings.Number, Group: groupServices, Default: 60,
			Apply: settings.Restart,
			Help:  "Sustained requests per second per client address. Local clients (127.0.0.1) are not limited. GLEANN_RATE_LIMIT overrides it.",
			Min:   settings.F(1), Max: settings.F(100000), Step: settings.F(10),
			Bind: func(c *OnboardResult) any { return &c.RateLimit }},
		{Key: "rate_burst", Label: "Rate limit burst", Type: settings.Number, Group: groupServices, Default: 120,
			Apply: settings.Restart,
			Help:  "Requests a client may send at once before the limit applies. GLEANN_RATE_BURST overrides it.",
			Min:   settings.F(1), Max: settings.F(100000), Step: settings.F(10),
			Bind: func(c *OnboardResult) any { return &c.RateBurst }},
		{Key: "proxy_mode", Label: "Chat proxy mode", Type: settings.Select, Group: groupServices, Default: "",
			Apply: settings.Restart,
			Help: "How POST /v1/chat/completions reaches the LLM. Default: gleann's chat client rebuilds the request. " +
				"Pass-through: the client's request goes to the LLM server unchanged except for the retrieved context, and " +
				"the reply streams back byte for byte (reasoning, metrics, extra fields). GLEANN_PROXY_MODE overrides it.",
			Options: settings.Opts("", "Default (gleann chat client)", "passthrough", "Pass-through"),
			Bind:    func(c *OnboardResult) any { return &c.ProxyMode }},
		{Key: "proxy_context_intro", Label: "Pass-through context intro", Type: settings.Text, Group: groupServices,
			Help: "The sentence that opens the retrieved context in pass-through mode. Empty = gleann's default, which " +
				"follows the language of the question (Turkish, English, else a generic English sentence). " +
				"gleann always adds an instruction to answer in the language of the question. GLEANN_PROXY_CONTEXT_INTRO overrides it.",
			Placeholder: func(*OnboardResult) string { return "gleann default" },
			Bind:        func(c *OnboardResult) any { return &c.ProxyContextIntro }},
		{Key: "proxy_response_headers", Label: "Pass-through response headers", Type: settings.Text, Group: groupServices,
			Help: "Comma-separated upstream response headers that pass-through mode copies to the client, besides " +
				"Content-Type, Cache-Control and X-Request-Id (names are case-insensitive). Connection and other hop-by-hop " +
				"headers, Set-Cookie, Content-Length, Access-Control-* and WWW-Authenticate are refused. " +
				"GLEANN_PROXY_RESPONSE_HEADERS overrides it.",
			Placeholder: func(*OnboardResult) string { return "none" },
			Bind:        func(c *OnboardResult) any { return &c.proxyHeadersText },
			Check: func(_ *OnboardResult, v any) (any, error) {
				names := gleann.SplitProxyResponseHeaders(fmt.Sprint(v))
				for _, n := range names {
					if err := gleann.CheckProxyResponseHeader(n); err != nil {
						return nil, err
					}
				}
				return strings.Join(names, ", "), nil
			}},
		{Key: "proxy_upstreams", Label: "Allowed LLM servers for pass-through requests", Type: settings.Text, Group: groupServices,
			Help: "Other LLM servers (base URLs such as http://10.0.0.20:8080) that a pass-through request may choose with the " +
				"X-Gleann-Upstream header, for example when several machines each serve a model. The configured LLM server is " +
				"always allowed. Requests to these servers carry no API key. Prefer IP addresses: a host name is trusted as " +
				"your DNS resolves it. Empty: requests may use only the configured server. GLEANN_PROXY_UPSTREAMS replaces this list.",
			Placeholder: func(*OnboardResult) string {
				if proxyUpstreamsEnvLocked() {
					return "locked: GLEANN_PROXY_UPSTREAMS is set and replaces this list"
				}
				return "none"
			},
			Bind: func(c *OnboardResult) any { return &c.proxyUpstreamsText },
			Check: func(_ *OnboardResult, v any) (any, error) {
				names, err := gleann.NormalizeProxyUpstreams(gleann.SplitProxyUpstreams(fmt.Sprint(v)))
				if err != nil {
					return nil, err
				}
				return strings.Join(names, ", "), nil
			}},
		{Key: "plugin_start_timeout", Label: "Plugin start timeout", Type: settings.Text, Group: groupIndex, Default: gleann.DefaultPluginStartTimeout.String(),
			Help: "How long gleann waits for a document reader plugin it starts (for example the one that reads PDFs) to " +
				"become healthy, as a Go duration such as 30s or 4m. Raise it on a slow device whose reader needs minutes to " +
				"start. Applies to the next build or upload, no restart needed. GLEANN_PLUGIN_START_TIMEOUT overrides it.",
			Placeholder: func(*OnboardResult) string {
				if _, err := gleann.ParsePluginStartTimeout(os.Getenv(gleann.PluginStartTimeoutEnv)); err == nil {
					return "overridden by " + gleann.PluginStartTimeoutEnv
				}
				return gleann.DefaultPluginStartTimeout.String()
			},
			Bind: func(c *OnboardResult) any { return &c.PluginStartTimeout },
			Check: func(_ *OnboardResult, v any) (any, error) {
				s := strings.TrimSpace(fmt.Sprint(v))
				if s == "" {
					return "", nil
				}
				if _, err := gleann.ParsePluginStartTimeout(s); err != nil {
					return nil, err
				}
				return s, nil
			}},
		{Key: "audio_language", Label: "Audio language", Type: settings.Text, Group: groupIndex,
			Help: "Language of the speech in audio files, as a two or three letter code such as tr or en, or a list such as tr,en (the plugin picks the most probable one), sent to the transcription plugin with every " +
				"file. Leave it empty to let the plugin detect the language, which can go wrong for short clips (Turkish heard as " +
				"Hungarian). Applies to the next build, sync or upload, no restart needed. GLEANN_AUDIO_LANGUAGE overrides it. " +
				"Needs a gleann-plugin-sound that accepts the field (gleann-plugin-sound 1.3.5 or newer); an older one ignores it.",
			Placeholder: func(*OnboardResult) string {
				if gleann.AudioLanguageEnvActive() {
					return "overridden by " + gleann.AudioLanguageEnv
				}
				return "auto"
			},
			Bind: func(c *OnboardResult) any { return &c.AudioLanguage },
			Check: func(_ *OnboardResult, v any) (any, error) {
				return gleann.ParseAudioLanguage(fmt.Sprint(v))
			}},
		{Key: "embedding_query_timeout", Label: "Query embedding timeout", Type: settings.Text, Group: groupEmbedding, Default: gleann.DefaultEmbeddingQueryTimeout.String(),
			Help: "How long a search waits for the embedding of its query, as a Go duration such as 10s or 1m. When it " +
				"passes, the search answers from BM25 and the embedder is skipped for a short cool-down. Raise it for a big " +
				"model or a slow server; the first query of a process only falls back, it does not start the cool-down. " +
				"The in-process providers (eif, native) have no deadline. GLEANN_EMBEDDING_QUERY_TIMEOUT overrides it.",
			Placeholder: func(*OnboardResult) string {
				if _, err := gleann.ParseEmbeddingQueryTimeout(os.Getenv(gleann.EmbeddingQueryTimeoutEnv)); err == nil {
					return "overridden by " + gleann.EmbeddingQueryTimeoutEnv
				}
				return gleann.DefaultEmbeddingQueryTimeout.String()
			},
			Bind: func(c *OnboardResult) any { return &c.EmbeddingQueryTimeout },
			Check: func(_ *OnboardResult, v any) (any, error) {
				s := strings.TrimSpace(fmt.Sprint(v))
				if s == "" {
					return "", nil
				}
				if _, err := gleann.ParseEmbeddingQueryTimeout(s); err != nil {
					return nil, err
				}
				return s, nil
			}},
		{Key: "build_prompt_template", Label: "Passage prefix", Type: settings.Text, Group: groupEmbedding,
			Help: "Text put before every passage when an index is built, for an embedding model trained with an instruction " +
				"or a prefix (e5: \"passage: \"). A plain prefix, not a template: there is no placeholder. Setting either this or " +
				"the query prefix replaces the automatic prefixes of the E5 and EmbeddingGemma families; leave the other empty " +
				"to send plain text on that side. A value with surrounding spaces or line breaks is shown " +
				"and edited in double quotes, as a Go string (\"passage: \", \"Instruct: ...\\nQuery: \"); type it that way to keep them. The prefix is recorded in each index when it is built " +
				"and searches use the recorded one, so an existing index needs a rebuild to change it.",
			Placeholder: promptPlaceholder(func(c *OnboardResult) string { return c.queryPromptText }),
			Bind:        func(c *OnboardResult) any { return &c.buildPromptText },
			Check:       checkPromptTemplate("build_prompt_template")},
		{Key: "query_prompt_template", Label: "Query prefix", Type: settings.Text, Group: groupEmbedding,
			Help: "Text put before every search query, as recorded by the index build (see the passage prefix). Instruction " +
				"models such as harrier or Qwen3-Embedding want an instruction here and plain passages: set only this one.",
			Placeholder: promptPlaceholder(func(c *OnboardResult) string { return c.buildPromptText }),
			Bind:        func(c *OnboardResult) any { return &c.queryPromptText },
			Check:       checkPromptTemplate("query_prompt_template")},
		{Key: "proxy_cover", Label: "Cover every close index", Type: settings.Bool, Group: groupServices,
			Help: "Pass-through answers over several indexes: an index whose best passage is close to the overall best keeps that " +
				"passage in the context. X-Gleann-Cover overrides it per request.",
			Bind: func(c *OnboardResult) any { return &c.ProxyCover }},
		{Key: "proxy_cover_margin", Label: "Cover: vector distance margin", Type: settings.Number, Group: groupServices, Default: 0.1,
			Help: "How far (in vector distance) an index's best passage may be from the overall best and still count as close. " +
				"0 = default 0.1. A starting point: tune it for your embedding model. X-Gleann-Cover-Margin overrides it.",
			Min: settings.F(0), Max: settings.F(2), Step: settings.F(0.01),
			Bind: func(c *OnboardResult) any { return &c.ProxyCoverMargin }},
		{Key: "proxy_cover_share", Label: "Cover: BM25 share", Type: settings.Number, Group: groupServices, Default: 0.6,
			Help: "The smallest fraction of the overall best BM25 score an index's best passage needs to count as close (0-1). " +
				"0 = default 0.6. X-Gleann-Cover-Share overrides it.",
			Min: settings.F(0), Max: settings.F(1), Step: settings.F(0.05),
			Bind: func(c *OnboardResult) any { return &c.ProxyCoverShare }},
		{Key: "proxy_cover_floor", Label: "Cover: BM25 floor", Type: settings.Number, Group: groupServices, Default: 1.0,
			Help: "The smallest BM25 score that counts as close at all. 0 = default 1.0. X-Gleann-Cover-Floor overrides it.",
			Min:  settings.F(0), Max: settings.F(100), Step: settings.F(0.5),
			Bind: func(c *OnboardResult) any { return &c.ProxyCoverFloor }},
		{Key: "mcp_enabled", Label: "MCP server", Type: settings.Bool, Group: groupServices, Apply: settings.Restart,
			Help: "Offer gleann's tools to AI agents (Claude Code, Cursor, ...) over MCP.",
			Bind: func(c *OnboardResult) any { return &c.MCPEnabled }},
		{Key: "a2a_enabled", Label: "Agent-to-Agent (A2A)", Type: settings.Bool, Group: groupServices, Apply: settings.Restart,
			Help: "Publish the A2A agent card and endpoints on the REST server.",
			Bind: func(c *OnboardResult) any {
				if c.A2AEnabled == nil { // unset means on
					on := true
					c.A2AEnabled = &on
				}
				return c.A2AEnabled
			}},
		{Key: "a2a_base_url", Label: "A2A agent card base URL", Type: settings.Text, Group: groupServices, Apply: settings.Restart,
			Help: "Base URL the A2A agent card advertises (e.g. https://my-gleann.example.com); gleann appends /a2a/v1. " +
				"Empty: derived from the server address. GLEANN_A2A_BASE_URL overrides it.",
			Bind: func(c *OnboardResult) any { return &c.A2ABaseURL },
			Check: func(_ *OnboardResult, v any) (any, error) {
				s, _ := v.(string)
				return gleann.NormalizeA2ABaseURL(s)
			}},

		// ── Command line ──
		{Key: "quiet", Label: "Quiet output", Type: settings.Bool, Group: groupCLI,
			Help: "Suppress status messages in the command line.",
			Bind: func(c *OnboardResult) any { return &c.Quiet }},
		{Key: "word_wrap", Label: "Word wrap", Type: settings.Number, Group: groupCLI,
			Help: "Wrap answers at this many columns. 0 = terminal width.",
			Min:  settings.F(0), Max: settings.F(400), Step: settings.F(10),
			Bind: func(c *OnboardResult) any { return &c.WordWrap }},

		// ── Experimental ──
		{Key: "rag.retrieval.bm25f", Label: "Field-weighted BM25F (experimental)", Type: settings.Bool, Group: groupExperimental,
			Help: "Experimental (default off): use multi-column FTS5 BM25F scoring (title, section, body) when populated via rebuild/reindex; results vary by corpus and may increase context size. Falls back to standard BM25 on legacy indexes.",
			Bind: func(c *OnboardResult) any { return &ensureRAG(c).Retrieval.BM25F }},
		{Key: "rag.rerank.query_biased_window", Label: "Query-biased rerank window (experimental)", Type: settings.Bool, Group: groupExperimental,
			Help:      "Experimental (default off): center reranker truncation around highest-density query matches instead of cutting from the start.",
			VisibleIf: &settings.Cond{Key: "rerank_enabled", Equals: true},
			Bind:      func(c *OnboardResult) any { return &ensureRAG(c).Rerank.QueryBiasedWindow }},
	}
}

// ensureRAG lazily initializes the unvalidated working copy of c.RAG so
// unrelated saves never normalize or persist a "rag" block.
func ensureRAG(c *OnboardResult) *gleann.RAGConfig {
	if !c.ragLoaded {
		if c.RAG != nil {
			c.rag = *c.RAG
		} else {
			c.rag = gleann.DefaultRAGConfig()
		}
		c.ragInitial = c.rag
		c.ragLoaded = true
	}
	return &c.rag
}

// loadSettings reads config.json; a missing file is an empty config, an
// invalid one an error (so a save never overwrites a file it could not read).
func loadSettings() (*OnboardResult, error) {
	var r OnboardResult
	r.embMaxCharsLoaded, r.embMaxChars = true, -1
	data, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return &r, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("%s is not valid JSON: %w", configPath(), err)
		}
	}
	if r.EmbeddingMaxChars != nil {
		r.embMaxChars = *r.EmbeddingMaxChars
	}
	r.buildPromptText, r.queryPromptText = promptTemplateText(r.BuildPromptTemplate), promptTemplateText(r.QueryPromptTemplate)
	r.promptShown = [2]string{r.buildPromptText, r.queryPromptText}
	r.corsText = strings.Join(r.CORSOrigins, ", ")
	r.rootsText = strings.Join(r.AllowedRoots, ", ")
	r.proxyHeadersText = strings.Join(r.ProxyResponseHeaders, ", ")
	r.proxyUpstreamsText = strings.Join(r.ProxyUpstreams, ", ")
	if proxyUpstreamsEnvLocked() {
		// Show what is in effect; r.ProxyUpstreams keeps the saved list, which Save leaves alone unless edited.
		env, _ := gleann.ProxyUpstreams(os.Getenv("GLEANN_PROXY_UPSTREAMS"), nil)
		r.proxyUpstreamsText = strings.Join(env, ", ")
	}
	r.proxyUpstreamsShown = r.proxyUpstreamsText
	ensureRAG(&r)
	return &r, nil
}

// splitRoots turns "a, b" into [a b], dropping empty entries.
func splitRoots(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// splitOrigins turns "a, b" into [a b], dropping empty entries and a trailing slash.
func splitOrigins(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimRight(strings.TrimSpace(p), "/"); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// validateSettings checks rules that span fields.
func validateSettings(c *OnboardResult) error {
	if strings.EqualFold(c.Auth, "off") {
		addr := c.ServerAddr
		if addr == "" {
			addr = gleann.DefaultServerAddr
		}
		host, _, err := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); err != nil || !(host == "localhost" || (ip != nil && ip.IsLoopback())) {
			return fmt.Errorf("authentication can be off only while the server address is a loopback address (now %s)", addr)
		}
	}
	if c.RerankEnabled {
		rc := resolvedReranker(c)
		if rc.Provider == gleann.RerankerEIF && !gleann.EIFRerankAvailable() {
			return errors.New("the reranker engine is built-in (bitllm.c), which this gleann build does not have")
		}
	}
	return nil
}

// resolvedReranker is the reranker the saved settings select, as every
// command will resolve it (gleann.ResolveRerankerConfig).
func resolvedReranker(c *OnboardResult) gleann.RerankerConfig {
	cfg := gleann.DefaultConfig()
	cfg.EmbeddingProvider = c.EmbeddingProvider
	cfg.OllamaHost = c.OllamaHost
	cfg.OllamaAPIKey = c.OllamaAPIKey
	cfg.SearchConfig.RerankerConfig.Provider = gleann.RerankerProvider(c.RerankProvider)
	cfg.SearchConfig.RerankerConfig.BaseURL = strings.TrimRight(c.RerankURL, "/")
	cfg.SearchConfig.RerankerConfig.MaxDocChars = c.RerankMaxChars
	return gleann.ResolveRerankerConfig(cfg, c.RerankModel)
}

// checkProvider refuses a provider this build cannot run.
func checkProvider(what string) func(*OnboardResult, any) (any, error) {
	return func(_ *OnboardResult, v any) (any, error) {
		switch v {
		case "eif", "bitllm":
			if !gleann.IsEIFSupported() {
				return nil, fmt.Errorf("this gleann build has no built-in %s engine (needs the eif build, e.g. gleann-full)", what)
			}
		case "native":
			if !gleann.IsNativeSupported() {
				return nil, errors.New("this gleann build has no native embedder")
			}
		}
		return v, nil
	}
}

func embeddingProviderOptions() []settings.Option {
	opts := settings.Opts(
		"ollama", "Ollama server",
		"openai", "OpenAI-compatible API",
		"llamacpp", "llama.cpp (embedded llama-server, local GGUF)")
	if gleann.IsEIFSupported() {
		opts = append([]settings.Option{{Value: "eif", Label: "Built-in bitllm.c (in process, local GGUF — CPU or BITLLM_GPU=1 Vulkan)"}}, opts...)
	}
	if gleann.IsNativeSupported() {
		opts = append(opts, settings.Option{Value: "native", Label: "Native Go"})
	}
	return opts
}

func roleEmbeddingProviderOptions() []settings.Option {
	return append([]settings.Option{{Value: "", Label: "Same as default embedding provider"}}, embeddingProviderOptions()...)
}

func llmProviderOptions() []settings.Option {
	opts := settings.Opts(
		"ollama", "Ollama server",
		"openai", "OpenAI-compatible API",
		"anthropic", "Anthropic",
		"llamacpp", "llama.cpp (embedded llama-server, local GGUF)")
	if gleann.IsEIFSupported() {
		opts = append(opts, settings.Option{Value: "eif", Label: "Built-in bitllm.c (in process, local GGUF)"})
	}
	return opts
}

func rerankProviderOptions() []settings.Option {
	opts := []settings.Option{{Value: string(gleann.RerankerAuto), Label: "auto (recommended)"}}
	if gleann.EIFRerankAvailable() {
		opts = append(opts, settings.Option{Value: string(gleann.RerankerEIF), Label: "Built-in bitllm.c cross-encoder (in process, local GGUF)"})
	}
	return append(opts, settings.Opts(
		string(gleann.RerankerOllama), "Ollama (has no rerank API: returns an error)",
		string(gleann.RerankerLlamacpp), "llama.cpp server",
		string(gleann.RerankerJina), "Jina AI API (JINA_API_KEY)",
		string(gleann.RerankerCohere), "Cohere API (COHERE_API_KEY)",
		string(gleann.RerankerVoyage), "Voyage AI API (VOYAGE_API_KEY)")...)
}

func backendOptions() []settings.Option {
	opts := settings.Opts(
		"hnsw", "HNSW — in memory, fast",
		"diskann", "DiskANN — disk-efficient, low RAM")
	if gleann.IsFaissSupported() {
		opts = append(opts, settings.Opts(
			"faiss", "FAISS — SIMD-accelerated",
			"faiss-hybrid", "FAISS hybrid — FAISS build + Go search")...)
	}
	return opts
}

// ── Model lists ────────────────────────────────────────────────

// optionsCache keeps run-time model lists for a short while: a TUI row asks
// for its options on every redraw, and the web form on every GET.
var optionsCache = struct {
	sync.Mutex
	m map[string]cachedOptions
}{m: map[string]cachedOptions{}}

type cachedOptions struct {
	opts []settings.Option
	err  error
	at   time.Time
}

const optionsTTL = 30 * time.Second

func cached(key string, fetch func() ([]settings.Option, error)) ([]settings.Option, error) {
	optionsCache.Lock()
	if e, ok := optionsCache.m[key]; ok && time.Since(e.at) < optionsTTL {
		optionsCache.Unlock()
		return e.opts, e.err
	}
	optionsCache.Unlock()
	opts, err := fetch()
	optionsCache.Lock()
	optionsCache.m[key] = cachedOptions{opts, err, time.Now()}
	optionsCache.Unlock()
	return opts, err
}

// modelOptions lists the models provider offers for kind: local GGUF files
// and catalog downloads for the in-process providers, the server's list for
// Ollama and OpenAI-compatible APIs.
func modelOptions(c *OnboardResult, provider, kind string) ([]settings.Option, error) {
	switch provider {
	case "eif", "bitllm", "llamacpp":
		// A download renames a file into the models directory, which changes
		// its mtime: the list is fresh right after a download.
		stamp := ""
		if fi, err := os.Stat(DefaultModelsDir()); err == nil {
			stamp = fi.ModTime().String()
		}
		return cached("local|"+kind+"|"+stamp, func() ([]settings.Option, error) { return localModelOptions(kind), nil })
	case "ollama", "openai":
		host, key := c.OllamaHost, c.OllamaAPIKey
		if host == "" {
			host = gleann.DefaultOllamaHost
		}
		if provider == "openai" {
			host, key = c.OpenAIBaseURL, c.OpenAIKey
			if kind == modelcatalog.Embedding && strings.TrimSpace(c.EmbeddingBaseURL) != "" {
				// The embedding models live on the separate embedding server.
				host, key = c.EmbeddingBaseURL, c.EmbeddingAPIKey
			}
		}
		return cached(provider+"|"+host+"|"+kind, func() ([]settings.Option, error) {
			models, err := fetchModels(provider, host, key)
			if err != nil {
				return nil, fmt.Errorf("could not list %s models: %w", provider, err)
			}
			switch kind {
			case modelcatalog.Embedding:
				models = filterEmbeddingModels(models)
			case modelcatalog.LLM:
				models = filterLLMModels(models)
			case modelcatalog.Reranker:
				models = filterRerankerModels(models)
			}
			return infoOptions(models), nil
		})
	}
	return nil, nil
}

// rerankModelOptions lists reranker models for the engine the settings
// resolve to; the recommended catalog models come first, with a hint.
func rerankModelOptions(c *OnboardResult) ([]settings.Option, error) {
	switch resolvedReranker(c).Provider {
	case gleann.RerankerEIF, gleann.RerankerLlamacpp:
		return modelOptions(c, "eif", modelcatalog.Reranker)
	case gleann.RerankerOllama:
		return modelOptions(c, "ollama", modelcatalog.Reranker)
	case gleann.RerankerJina:
		return settings.Opts("jina-reranker-v2-base-multilingual", "jina-reranker-v2-base-multilingual"), nil
	case gleann.RerankerCohere:
		return settings.Opts("rerank-v3.5", "rerank-v3.5", "rerank-multilingual-v3.0", "rerank-multilingual-v3.0"), nil
	case gleann.RerankerVoyage:
		return settings.Opts("rerank-2", "rerank-2", "rerank-2-lite", "rerank-2-lite"), nil
	}
	return nil, nil
}

// localModelOptions lists the catalog models of kind (downloaded or not)
// and the other GGUF files on disk that look like kind. A file in
// ~/.gleann/models is stored by name, anything else by path.
func localModelOptions(kind string) []settings.Option {
	var opts []settings.Option
	seen := map[string]bool{}
	for _, e := range modelcatalog.OfKind(kind) {
		label := e.Name
		if !e.Installed() {
			label += " — download under Models (" + settings.HumanSize(e.Bytes) + ")"
		}
		opts = append(opts, settings.Option{Value: e.File, Label: label})
		seen[strings.ToLower(e.File)] = true
	}
	files, _ := fetchEIFModels("")
	switch kind {
	case modelcatalog.Embedding:
		files = filterEmbeddingModels(files)
	case modelcatalog.LLM:
		files = filterLLMModels(files)
	case modelcatalog.Reranker:
		files = filterRerankerModels(files)
	}
	modelsDir := DefaultModelsDir()
	for _, f := range files {
		if seen[strings.ToLower(f.Name)] {
			continue
		}
		seen[strings.ToLower(f.Name)] = true
		v := f.Tag
		if filepath.Dir(f.Tag) == modelsDir {
			v = f.Name
		}
		opts = append(opts, settings.Option{Value: v, Label: f.Name + " (" + f.Size + ")"})
	}
	return opts
}

func infoOptions(models []ModelInfo) []settings.Option {
	opts := make([]settings.Option, 0, len(models))
	for _, m := range models {
		label := m.Name
		if m.Size != "" {
			label += " (" + m.Size + ")"
		}
		opts = append(opts, settings.Option{Value: m.Name, Label: label})
	}
	return opts
}

// ResetModelOptionsCache drops the cached model lists, e.g. after a download.
func ResetModelOptionsCache() {
	optionsCache.Lock()
	optionsCache.m = map[string]cachedOptions{}
	optionsCache.Unlock()
}

// checkHTTPURL accepts an empty value or an http(s) URL with a host.
func checkHTTPURL(_ *OnboardResult, v any) (any, error) {
	s, _ := v.(string)
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q is not a URL: use http://host:port or https://host:port", s)
	}
	return s, nil
}
