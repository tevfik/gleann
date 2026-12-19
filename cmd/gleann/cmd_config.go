package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/cfgfile"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

func cmdConfig(args []string) {
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
	}

	if fs, ok := configSubFlagSets[sub]; ok {
		rest := []string{}
		if len(args) > 1 {
			rest = args[1:]
		}
		rejectUnknownFlags("config "+sub, rest, fs)
	}

	switch sub {
	case "show":
		requireValidConfig()
		cmdConfigShow()
	case "path":
		cmdConfigPath()
	case "edit":
		cmdConfigEdit()
	case "validate":
		cmdConfigValidate()
	case "set":
		requireValidConfig()
		cmdConfigSet(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown config subcommand: %s\n", sub)
		fmt.Fprintln(os.Stderr, "usage: gleann config <show|path|edit|validate|set>")
		exitFunc(1)
	}
}

func cmdConfigShow() {
	cfg := tui.LoadSavedConfig()
	if cfg == nil {
		fmt.Println("No configuration found. Run 'gleann setup' to configure.")
		return
	}

	data, err := json.MarshalIndent(maskConfigSecrets(*cfg), "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error serializing config: %v\n", err)
		exitFunc(1)
	}
	fmt.Println(string(data))
}

// maskConfigSecrets returns a copy of cfg with API keys masked for display
// (e.g. "sk-…"), so `gleann config show` never prints secrets in full.
func maskConfigSecrets(cfg tui.OnboardResult) tui.OnboardResult {
	cfg.OllamaAPIKey = gleann.MaskSecret(cfg.OllamaAPIKey)
	cfg.OpenAIKey = gleann.MaskSecret(cfg.OpenAIKey)
	cfg.AnthropicKey = gleann.MaskSecret(cfg.AnthropicKey)
	cfg.EmbeddingAPIKey = gleann.MaskSecret(cfg.EmbeddingAPIKey)
	return cfg
}

func cmdConfigPath() {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".gleann", "config.json")
	fmt.Println(p)
}

func cmdConfigEdit() {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".gleann", "config.json")

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		// Try common editors.
		for _, e := range []string{"nano", "vim", "vi"} {
			if _, err := exec.LookPath(e); err == nil {
				editor = e
				break
			}
		}
	}
	if editor == "" {
		fmt.Fprintln(os.Stderr, "error: no editor found. Set $EDITOR environment variable.")
		exitFunc(1)
	}

	// Ensure config file exists.
	if _, err := os.Stat(p); os.IsNotExist(err) {
		fmt.Printf("Config file does not exist. Creating default at %s\n", p)
		if err := cfgfile.Edit(p, nil, nil); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
	}

	cmd := exec.Command(editor, p)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "error running editor: %v\n", err)
		exitFunc(1)
	}
}

func cmdConfigValidate() {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".gleann", "config.json")

	_, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Println("⚠️  No config file found at", p)
			fmt.Println("   Run 'gleann setup' to create one.")
			return
		}
		fmt.Fprintf(os.Stderr, "error reading config: %v\n", err)
		exitFunc(1)
		return
	}

	// Parse as OnboardResult; a syntax or type error names line and column.
	cfg, err := tui.LoadSavedConfigChecked()
	if err != nil {
		fmt.Fprintf(os.Stderr, "❌ Invalid config: %v\n", err)
		exitFunc(1)
		return
	}
	if cfg == nil {
		fmt.Fprintf(os.Stderr, "❌ Config file %s is empty.\n", p)
		exitFunc(1)
		return
	}

	fmt.Println("✅ Config is valid.")
	fmt.Printf("   Path:      %s\n", p)
	fmt.Printf("   Provider:  %s\n", valueOrDefault(cfg.EmbeddingProvider, "(default)"))
	fmt.Printf("   Model:     %s\n", valueOrDefault(cfg.EmbeddingModel, "(default)"))
	if cfg.CodeEmbeddingModel != "" || cfg.CodeEmbeddingProvider != "" {
		fmt.Printf("   Code Emb:  %s (%s)\n", valueOrDefault(cfg.CodeEmbeddingModel, "(default)"), valueOrDefault(cfg.CodeEmbeddingProvider, "inherit"))
	}
	if cfg.DocEmbeddingModel != "" || cfg.DocEmbeddingProvider != "" {
		fmt.Printf("   Docs Emb:  %s (%s)\n", valueOrDefault(cfg.DocEmbeddingModel, "(default)"), valueOrDefault(cfg.DocEmbeddingProvider, "inherit"))
	}
	fmt.Printf("   LLM Model: %s\n", valueOrDefault(cfg.LLMModel, "(default)"))
	fmt.Printf("   Host:      %s\n", valueOrDefault(cfg.OllamaHost, "(default)"))
	if cfg.OllamaAPIKey != "" {
		fmt.Printf("   Ollama Key: %s\n", gleann.MaskSecret(cfg.OllamaAPIKey))
	}
	fmt.Printf("   Index Dir: %s\n", valueOrDefault(cfg.IndexDir, "(default)"))

	if len(cfg.Roles) > 0 {
		fmt.Printf("   Roles:     %d custom\n", len(cfg.Roles))
	}

	// Verify Index Directory accessibility.
	idxDir := cfg.IndexDir
	if idxDir != "" {
		idxDir = filepath.Clean(idxDir)
		info, err := os.Stat(idxDir)
		if err != nil {
			if os.IsNotExist(err) {
				fmt.Printf("\n⚠️  Index Directory does not exist: %s\n   Hint: Run 'gleann setup' or create the directory.\n", idxDir)
			} else {
				fmt.Printf("\n⚠️  Index Directory error: %v\n", err)
			}
		} else if !info.IsDir() {
			fmt.Printf("\n⚠️  Index Directory path is a file, not a directory: %s\n", idxDir)
		} else {
			// Check writeability
			tempFile := filepath.Join(idxDir, ".gleann_write_test")
			if err := os.WriteFile(tempFile, []byte("test"), 0o644); err != nil {
				fmt.Printf("\n⚠️  Index Directory is not writeable: %v\n", err)
			} else {
				os.Remove(tempFile)
			}
		}
	}

	// Verify Ollama connectivity.
	if cfg.EmbeddingProvider == "ollama" || cfg.LLMProvider == "ollama" || cfg.CodeEmbeddingProvider == "ollama" || cfg.DocEmbeddingProvider == "ollama" {
		host := gleann.ResolveOllamaHost("", cfg.OllamaHost)
		client := http.Client{
			Timeout: 2 * time.Second,
		}
		resp, err := gleann.OllamaGet(&client, host+"/api/tags", gleann.ResolveOllamaAPIKey(cfg.OllamaAPIKey))
		if err != nil {
			fmt.Printf("\n⚠️  Ollama service at %s is unreachable.\n   Hint: Make sure Ollama is running ('ollama serve') or check your network/host configuration.\n", host)
		} else {
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				fmt.Printf("\n⚠️  Ollama service at %s rejected the request (HTTP %d).\n   Hint: Set an API key with 'gleann config set ollama_api_key <key>' or OLLAMA_API_KEY.\n", host, resp.StatusCode)
			}
		}
	}

	// Verify EIF model file if configured
	if (cfg.EmbeddingProvider == "eif" || cfg.EmbeddingProvider == "bitllm") && cfg.EmbeddingModel != "" {
		if _, err := os.Stat(cfg.EmbeddingModel); err != nil {
			fmt.Printf("\n⚠️  EIF model file not found at: %s\n   Hint: Place a valid BERT model (.gguf or .eifm) in ~/.gleann/models/\n", cfg.EmbeddingModel)
		}
	}
}

func valueOrDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func cmdConfigSet(args []string) {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: gleann config set <key> <value>")
		fmt.Fprintln(os.Stderr, "examples:")
		fmt.Fprintln(os.Stderr, "  gleann config set ollama_host http://localhost:11435")
		fmt.Fprintln(os.Stderr, "  gleann config set ollama_api_key <key>   # optional; Ollama behind an auth proxy")
		fmt.Fprintln(os.Stderr, "  gleann config set embedding_provider eif")
		fmt.Fprintln(os.Stderr, "  gleann config set embedding_model bge-m3-q8_0.gguf")
		fmt.Fprintln(os.Stderr, "  gleann config set code_model jina-code-q8_0.gguf")
		fmt.Fprintln(os.Stderr, "  gleann config set doc_model bge-small-en-q8_0.gguf")
		fmt.Fprintln(os.Stderr, "  gleann config set llm_model qwen2.5:7b")
		exitFunc(1)
	}
	args = stripDoubleDash(args)
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: gleann config set <key> <value>")
		exitFunc(1)
	}
	key := strings.ToLower(args[0])
	val := args[1]

	cfg := tui.LoadSavedConfig()
	if cfg == nil {
		cfg = &tui.OnboardResult{}
	}
	display, err := applyConfigSet(cfg, key, val)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		exitFunc(1)
	}
	if err := tui.SaveConfigExact(*cfg); err != nil {
		fmt.Fprintf(os.Stderr, "error updating config: %v\n", err)
		exitFunc(1)
	}
	// SaveConfig keeps the old value for an empty or zero one: reset these keys.
	if k := embeddingKeyToClear(key, val); k != "" {
		if err := tui.ClearSavedKeys(k); err != nil {
			fmt.Fprintf(os.Stderr, "error updating config: %v\n", err)
			exitFunc(1)
		}
	}
	// The nested spelling must not bring back a value just set or cleared.
	for k, nested := range map[string]string{"rerank_url": "base_url", "rerank-url": "base_url",
		"rerank_max_chars": "max_doc_chars", "rerank-max-chars": "max_doc_chars"} {
		if key == k {
			if err := tui.ClearNestedReranker(nested); err != nil {
				fmt.Fprintf(os.Stderr, "error updating config: %v\n", err)
				exitFunc(1)
			}
		}
	}
	fmt.Printf("✅ Updated %s = %s\n", key, display)
}

// embeddingKeyToClear returns the config.json key `config set key val` must
// remove: the embedding keys whose empty value (or 0 for the sizes) means
// "unset" and that SaveConfig's merge would otherwise keep.
func embeddingKeyToClear(key, val string) string {
	raw := val
	val = strings.TrimSpace(val)
	switch key {
	case "embedding_base_url", "embedding-base-url", "embedding_api_key", "embedding-api-key":
		if val == "" {
			return strings.ReplaceAll(key, "-", "_")
		}
	case "build_prompt_template", "build-prompt-template", "query_prompt_template", "query-prompt-template":
		if p, err := tui.ParsePromptTemplate(raw); err == nil && p == "" {
			return strings.ReplaceAll(key, "-", "_")
		}
	case "embedding_batch_size", "embedding-batch-size", "embedding_concurrency", "embedding-concurrency",
		"rerank_max_chars", "rerank-max-chars":
		if n, err := strconv.Atoi(val); err == nil && n == 0 {
			return strings.ReplaceAll(key, "-", "_")
		}
	case "rerank_url", "rerank-url":
		if val == "" {
			return "rerank_url"
		}
	}
	return ""
}

// applyConfigSet applies `gleann config set <key> <val>` to cfg and returns
// the value to display (secrets are masked). key must already be lowercased.
func applyConfigSet(cfg *tui.OnboardResult, key, val string) (string, error) {
	display := val
	if strings.HasPrefix(key, "rag.") {
		return applyRAGConfigSet(cfg, key, val)
	}
	switch key {
	case "ollama_host", "ollama-host", "host", "port":
		if !strings.Contains(val, "://") {
			if !strings.Contains(val, ":") {
				val = "http://localhost:" + val
			} else {
				val = "http://" + val
			}
		}
		cfg.OllamaHost = val
		display = val
	case "ollama_api_key", "ollama-api-key", "ollama_key", "ollama-key":
		cfg.OllamaAPIKey = val
		display = gleann.MaskSecret(val)
	case "embedding_provider", "emb_provider":
		cfg.EmbeddingProvider = val
	case "embedding_model", "emb_model":
		cfg.EmbeddingModel = val
	case "code_embedding_provider", "code_provider", "code-provider", "code-embedding-provider":
		cfg.CodeEmbeddingProvider = val
	case "code_embedding_model", "code_model", "code-model", "code-embedding-model":
		cfg.CodeEmbeddingModel = val
	case "doc_embedding_provider", "doc_provider", "doc-provider", "docs_provider", "docs-provider", "doc-embedding-provider", "docs-embedding-provider":
		cfg.DocEmbeddingProvider = val
	case "doc_embedding_model", "doc_model", "doc-model", "docs_model", "docs-model", "doc-embedding-model", "docs-embedding-model":
		cfg.DocEmbeddingModel = val
	case "llm_provider":
		cfg.LLMProvider = val
	case "llm_model":
		cfg.LLMModel = val
	case "openai_api_key", "openai_key", "api_key", "api-key", "openai-api-key":
		cfg.OpenAIKey = val
		display = gleann.MaskSecret(val)
	case "openai_base_url", "openai-base-url", "base_url", "base-url":
		cfg.OpenAIBaseURL = val
	case "embedding_base_url", "embedding-base-url":
		cfg.EmbeddingBaseURL = val
	case "embedding_api_key", "embedding-api-key":
		cfg.EmbeddingAPIKey = val
		display = gleann.MaskSecret(val)
	case "embedding_batch_size", "embedding-batch-size":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || n < 0 || n > tui.EmbeddingBatchSizeMax {
			return "", fmt.Errorf("embedding_batch_size must be a whole number from 0 to %d (0 = provider default), got %q", tui.EmbeddingBatchSizeMax, val)
		}
		cfg.EmbeddingBatchSize = n
	case "embedding_concurrency", "embedding-concurrency":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || n < 0 || n > tui.EmbeddingConcurrencyMax {
			return "", fmt.Errorf("embedding_concurrency must be a whole number from 0 to %d (0 = provider default), got %q", tui.EmbeddingConcurrencyMax, val)
		}
		cfg.EmbeddingConcurrency = n
	case "embedding_max_chars", "embedding-max-chars":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || n < -1 || n > tui.EmbeddingMaxCharsMax {
			return "", fmt.Errorf("embedding_max_chars must be a whole number from -1 to %d (-1 = provider default, 0 = no cut), got %q", tui.EmbeddingMaxCharsMax, val)
		}
		cfg.EmbeddingMaxChars = &n
	case "rerank_url", "rerank-url":
		v := strings.TrimRight(strings.TrimSpace(val), "/")
		if v != "" {
			if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return "", fmt.Errorf("rerank_url must be an http(s) URL such as http://127.0.0.1:8791, got %q", val)
			}
		}
		cfg.RerankURL = v
		display = v
	case "rerank_max_chars", "rerank-max-chars":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || n < -1 || n > tui.RerankMaxCharsMax {
			return "", fmt.Errorf("rerank_max_chars must be a whole number from -1 to %d (0 = the engine's default, -1 = no cut), got %q", tui.RerankMaxCharsMax, val)
		}
		cfg.RerankMaxChars = n
	case "anthropic_api_key", "anthropic_key":
		cfg.AnthropicKey = val
		display = gleann.MaskSecret(val)
	case "index_dir", "index-dir":
		cfg.IndexDir = val
	case "server_addr", "server-addr":
		cfg.ServerAddr = val
	case "backend":
		cfg.Backend = val
	case "proxy_response_headers", "proxy-response-headers":
		names := gleann.SplitProxyResponseHeaders(val)
		for _, n := range names {
			if err := gleann.CheckProxyResponseHeader(n); err != nil {
				return "", fmt.Errorf("proxy_response_headers: %w", err)
			}
		}
		cfg.ProxyResponseHeaders = names
		display = strings.Join(names, ", ")
	case "proxy_upstreams", "proxy-upstreams":
		urls, err := gleann.NormalizeProxyUpstreams(gleann.SplitProxyUpstreams(val))
		if err != nil {
			return "", err
		}
		cfg.ProxyUpstreams = urls
		display = strings.Join(urls, ", ")
	case "plugin_start_timeout", "plugin-start-timeout":
		val = strings.TrimSpace(val)
		if val != "" {
			if _, err := gleann.ParsePluginStartTimeout(val); err != nil {
				return "", fmt.Errorf("plugin_start_timeout: %w", err)
			}
		}
		cfg.PluginStartTimeout = val
		display = val
	case "audio_language", "audio-language":
		lang, err := gleann.ParseAudioLanguage(val)
		if err != nil {
			return "", fmt.Errorf("audio_language: %w", err)
		}
		cfg.AudioLanguage = lang
		display = lang
	case "embedding_query_timeout", "embedding-query-timeout":
		val = strings.TrimSpace(val)
		if val != "" {
			if _, err := gleann.ParseEmbeddingQueryTimeout(val); err != nil {
				return "", fmt.Errorf("embedding_query_timeout: %w", err)
			}
		}
		cfg.EmbeddingQueryTimeout = val
		display = val
	case "build_prompt_template", "build-prompt-template", "query_prompt_template", "query-prompt-template":
		p, err := tui.ParsePromptTemplate(val)
		if err != nil {
			return "", fmt.Errorf("%s: %w", strings.ReplaceAll(key, "-", "_"), err)
		}
		if strings.HasPrefix(key, "build") {
			cfg.BuildPromptTemplate = p
		} else {
			cfg.QueryPromptTemplate = p
		}
		display = strconv.Quote(p)
	default:
		return "", fmt.Errorf("unknown config key: %s", key)
	}
	if display == "" {
		display = `""`
	}
	cfg.Completed = true
	return display, nil
}

// applyRAGConfigSet updates one dotted key under the shared rag config subtree
// (for example rag.context.token_budget or rag.graph.crossref). It validates
// that the key exists before changing anything.
func applyRAGConfigSet(cfg *tui.OnboardResult, key, val string) (string, error) {
	if cfg.RAG == nil {
		r := gleann.DefaultRAGConfig()
		cfg.RAG = &r
	}
	raw, err := json.Marshal(cfg.RAG)
	if err != nil {
		return "", err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return "", err
	}
	path := strings.Split(strings.ReplaceAll(strings.TrimPrefix(key, "rag."), "-", "_"), ".")
	cur := root
	for i, part := range path {
		if part == "" {
			return "", fmt.Errorf("invalid RAG config key: %s", key)
		}
		if i == len(path)-1 {
			if _, ok := cur[part]; !ok {
				return "", fmt.Errorf("unknown RAG config key: %s", key)
			}
			cur[part] = parseConfigSetValue(val)
			break
		}
		next, ok := cur[part].(map[string]any)
		if !ok {
			return "", fmt.Errorf("unknown RAG config key: %s", key)
		}
		cur = next
	}
	b, err := json.Marshal(root)
	if err != nil {
		return "", err
	}
	var out gleann.RAGConfig
	if err := json.Unmarshal(b, &out); err != nil {
		return "", fmt.Errorf("rag.%s: %w", strings.Join(path, "."), err)
	}
	out = out.Validate()
	cfg.RAG = &out
	if s, ok := cur[path[len(path)-1]]; ok {
		return fmt.Sprint(s), nil
	}
	return val, nil
}

func parseConfigSetValue(val string) any {
	v := strings.TrimSpace(val)
	if v == "true" {
		return true
	}
	if v == "false" {
		return false
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return f
	}
	if strings.HasPrefix(v, "[") || strings.HasPrefix(v, "{") {
		var x any
		if err := json.Unmarshal([]byte(v), &x); err == nil {
			return x
		}
	}
	return val
}
