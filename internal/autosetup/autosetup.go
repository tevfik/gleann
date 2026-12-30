// Package autosetup provides zero-config auto-detection and bootstrap
// for gleann. When no config exists, it detects Ollama, picks optimal
// models, and creates a ready-to-use configuration automatically.
package autosetup

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tevfik/gleann/internal/cfgfile"
	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
)

func gleannConfigDir() (string, error) {
	return configpath.GetConfigDir()
}

// ollamaAPIKey holds an optional Ollama API key set via SetOllamaAPIKey.
var ollamaAPIKey atomic.Value // string

// SetOllamaAPIKey sets the API key sent as a Bearer token on all Ollama
// requests made by this package (detect, list, pull). When unset or empty,
// the OLLAMA_API_KEY environment variable is used.
func SetOllamaAPIKey(key string) {
	ollamaAPIKey.Store(key)
}

// apiKey returns the effective Ollama API key for requests.
func apiKey() string {
	k, _ := ollamaAPIKey.Load().(string)
	return gleann.ResolveOllamaAPIKey(k)
}

// Result holds the auto-detected configuration.
type Result struct {
	OllamaHost     string
	OllamaFound    bool
	EmbeddingModel string
	LLMModel       string
	RerankModel    string
	ModelsFound    []string
}

// ollamaTagsResponse is the JSON shape returned by GET /api/tags.
type ollamaTagsResponse struct {
	Models []struct {
		Name string `json:"name"`
	} `json:"models"`
}

// DefaultLLMModel is the chat model setup writes when it cannot pick one from
// the models a server lists, in the wizard, --bootstrap and --auto alike.
const DefaultLLMModel = "gemma3:4b"

// DetectOllama probes the given host (or localhost:11434) and returns
// the available model list. It is safe to call even when Ollama is down.
func DetectOllama(host string) Result {
	host = gleann.ResolveOllamaHost(host, "")

	res := Result{
		OllamaHost:     host,
		EmbeddingModel: "bge-m3",
		LLMModel:       DefaultLLMModel,
	}

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := gleann.OllamaGet(client, host+"/api/tags", apiKey())
	if err != nil {
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return res
	}

	res.OllamaFound = true

	var tags ollamaTagsResponse
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return res
	}

	for _, m := range tags.Models {
		res.ModelsFound = append(res.ModelsFound, m.Name)
	}

	res.EmbeddingModel = pickModel(res.ModelsFound, []string{
		"bge-m3", "snowflake-arctic-embed", "nomic-embed-text",
	}, "bge-m3")

	res.LLMModel = pickModel(res.ModelsFound, []string{
		"gemma3", "gemma4", "qwen2.5", "qwen3", "llama3", "phi-4", "mistral",
	}, DefaultLLMModel)

	// A reranker model that Ollama lists is not usable: Ollama has no rerank
	// API, so enabling one made every search warn and fall back. RerankModel
	// stays empty here; rerank needs the eif or llamacpp provider, set by hand.

	return res
}

// pickModel searches available models for a preferred prefix. Returns
// fallback if nothing matches.
func pickModel(available []string, prefixes []string, fallback string) string {
	for _, prefix := range prefixes {
		for _, m := range available {
			if strings.HasPrefix(m, prefix) {
				return m
			}
		}
	}
	return fallback
}

// EnsureConfig checks whether ~/.gleann/config.json exists and is
// complete. If not, it auto-detects Ollama and writes minimal defaults.
// Returns true if bootstrap was performed, false if config already existed.
func EnsureConfig(ollamaHost string, quiet bool) (bool, error) {
	cfgDir, err := gleannConfigDir()
	if err != nil {
		return false, err
	}

	cfgPath := filepath.Join(cfgDir, "config.json")
	// existing holds the user's current keys; defaults are only ever added
	// for keys that are missing, never replacing what the user wrote.
	var existing map[string]any
	if data, rerr := fsretry.ReadFile(cfgPath); rerr == nil {
		if uerr := json.Unmarshal(data, &existing); uerr != nil {
			// Never overwrite a file we cannot parse: it may hold hand-written
			// settings and API keys. Let the user fix it.
			return false, fmt.Errorf("%s is not valid JSON (%v); fix or remove it — it was left untouched", cfgPath, uerr)
		}
		if completed, ok := existing["completed"].(bool); ok && completed {
			clearStaleNotice(cfgDir, cfgPath, existing, ollamaHost)
			return false, nil
		}
		// If embedding or LLM settings are already defined, preserve user configuration.
		if (existing["embedding_provider"] != nil && existing["embedding_provider"] != "") ||
			(existing["embedding_model"] != nil && existing["embedding_model"] != "") ||
			(existing["llm_provider"] != nil && existing["llm_provider"] != "") {
			clearStaleNotice(cfgDir, cfgPath, existing, ollamaHost)
			return false, nil
		}
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return false, rerr
	}

	// Auto-detect.
	if !quiet {
		fmt.Println("🔧 No configuration found — auto-detecting...")
	}
	det := DetectOllama(ollamaHost)

	if !quiet {
		if det.OllamaFound {
			fmt.Printf("   ✓ Ollama found at %s (%d models)\n", det.OllamaHost, len(det.ModelsFound))
			fmt.Printf("   → Embedding: %s\n", det.EmbeddingModel)
			fmt.Printf("   → LLM: %s\n", det.LLMModel)
		} else {
			fmt.Printf("   ⚠ Ollama not found at %s — using defaults\n", det.OllamaHost)
			// T1: inform, never download in the background; the same
			// guidance is persisted below as setup_notice.
			fmt.Println(NoOllamaGuidance())
		}
	} else if !det.OllamaFound {
		// Quiet mode (serve --quiet) still leaves one log line: the user must
		// learn that nothing was downloaded; the details are saved below as
		// setup_notice in config.json.
		log.Printf("auto-setup: Ollama not found at %s; no models were downloaded. See setup_notice in config.json (install Ollama and 'ollama pull', or use llamacpp and 'gleann models download %s')", det.OllamaHost, downloadExampleID())
	}

	// Build minimal config.
	cfg := map[string]any{
		"embedding_provider": "ollama",
		"embedding_model":    det.EmbeddingModel,
		"ollama_host":        det.OllamaHost,
		"llm_provider":       "ollama",
		"llm_model":          det.LLMModel,
		"index_dir":          filepath.Join(cfgDir, "indexes"),
		"mcp_enabled":        true,
		"server_enabled":     true,
		"completed":          true,
		"temperature":        0.7,
		"max_tokens":         4096,
		"top_k":              10,
	}
	if !det.OllamaFound {
		// T1: persist the auto-download guidance so the user can act on it
		// later; nothing is downloaded here.
		cfg["setup_notice"] = NoOllamaNotice(det.OllamaHost)
	}
	// Keys the user already has win over detected defaults: only the missing ones are added (through cfgfile, which
	// leaves every other key as it is), and the file is marked completed. A .bak keeps any previous file.
	for k := range existing {
		delete(cfg, k)
	}
	cfg["completed"] = true
	if prev, perr := fsretry.ReadFile(cfgPath); perr == nil {
		_ = os.WriteFile(cfgPath+".bak", prev, 0o600)
	}
	if err := cfgfile.Edit(cfgPath, cfg, nil); err != nil {
		return false, err
	}

	if !quiet {
		fmt.Println("   ✓ Config saved to ~/.gleann/config.json")
	}
	return true, nil
}

// clearStaleNotice removes the first-run "setup_notice" from an existing
// config once it is out of date: Ollama answers now, or the configured local
// (llamacpp/eif) embedding model is on disk. The notice is informational, so
// a failure to rewrite the file is ignored.
func clearStaleNotice(home, cfgPath string, existing map[string]any, ollamaHost string) {
	if n, _ := existing["setup_notice"].(string); n == "" {
		return
	}
	if !DetectOllama(ollamaHost).OllamaFound && !localEmbeddingModelPresent(existing) {
		return
	}
	_ = cfgfile.Edit(cfgPath, nil, []string{"setup_notice"})
}

// localEmbeddingModelPresent reports whether the config selects a local
// (llamacpp or eif) embedding model whose file is installed.
func localEmbeddingModelPresent(cfg map[string]any) bool {
	provider, _ := cfg["embedding_provider"].(string)
	model, _ := cfg["embedding_model"].(string)
	if (provider != "llamacpp" && provider != "eif" && provider != "bitllm") || model == "" {
		return false
	}
	if e, ok := modelcatalog.Find(model); ok && e.Installed() {
		return true
	}
	for _, p := range []string{model, filepath.Join(modelcatalog.Dir(), model)} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// ── Model Tier System ─────────────────────────────────────────────────────

// QuickStartEmbeddingModel returns the smallest embedding model for fast onboarding.
func QuickStartEmbeddingModel() string {
	return "nomic-embed-text"
}

// ── Ollama Model Pull ─────────────────────────────────────────────────────

// ollamaPullResponse is a line of the streaming /api/pull response.
type ollamaPullResponse struct {
	Status    string `json:"status"`
	Digest    string `json:"digest,omitempty"`
	Total     int64  `json:"total,omitempty"`
	Completed int64  `json:"completed,omitempty"`
	Error     string `json:"error,omitempty"`
}

// pullStall is how long a download may go without a word from Ollama, which is
// also silent while it verifies a large file. A variable for the tests.
var pullStall = 10 * time.Minute

// PullModel downloads a model via Ollama's POST /api/pull endpoint.
// It streams progress and calls progressFn for each update.
// If progressFn is nil, progress is printed to stdout.
func PullModel(host, model string, progressFn func(status string, completed, total int64)) error {
	host = gleann.ResolveOllamaHost(host, "")

	body, _ := json.Marshal(map[string]any{
		"name":   model,
		"stream": true,
	})

	// No limit on the whole download: a large model takes hours on a slow line.
	resp, err := gleann.OllamaPost(&http.Client{}, host+"/api/pull", "application/json", strings.NewReader(string(body)), apiKey())
	if err != nil {
		return fmt.Errorf("cannot reach Ollama at %s: %w", host, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("ollama pull failed (HTTP %d): %s", resp.StatusCode, string(respBody))
	}

	var stalled atomic.Bool
	watchdog := time.AfterFunc(pullStall, func() {
		stalled.Store(true)
		_ = resp.Body.Close()
	})
	defer watchdog.Stop()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 1MB line limit
	var lastStatus string

	for scanner.Scan() {
		watchdog.Reset(pullStall)
		var line ollamaPullResponse
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			continue
		}
		if line.Error != "" {
			return fmt.Errorf("ollama pull failed for %s: %s", model, line.Error)
		}

		if progressFn != nil {
			progressFn(line.Status, line.Completed, line.Total)
		} else if line.Status != lastStatus || line.Total > 0 {
			if line.Total > 0 && line.Total != line.Completed {
				pct := float64(line.Completed) / float64(line.Total) * 100
				fmt.Printf("\r   %-30s %5.1f%%", line.Status, pct)
			} else {
				fmt.Printf("\r   %-50s", line.Status)
			}
			lastStatus = line.Status
		}
	}

	if progressFn == nil {
		fmt.Println() // final newline
	}

	if stalled.Load() {
		return fmt.Errorf("the download of %s stopped: Ollama reported nothing for %s; run it again to continue", model, pullStall)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("the download of %s was interrupted: %w", model, err)
	}
	return nil
}

// HasModel checks if a model is available in Ollama.
func HasModel(host, model string) bool {
	host = gleann.ResolveOllamaHost(host, "")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := gleann.OllamaGet(client, host+"/api/tags", apiKey())
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	var tags ollamaTagsResponse
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return false
	}

	// Match by prefix (e.g., "bge-m3" matches "bge-m3:latest").
	for _, m := range tags.Models {
		if m.Name == model || strings.HasPrefix(m.Name, model+":") {
			return true
		}
	}
	return false
}

// EnsureModels checks that all required models are available in Ollama.
// Missing models are automatically pulled. Returns the list of models that were pulled.
func EnsureModels(host string, quiet bool, models ...string) ([]string, error) {
	host = gleann.ResolveOllamaHost(host, "")

	var pulled []string
	for _, model := range models {
		if model == "" {
			continue
		}
		if HasModel(host, model) {
			if !quiet {
				fmt.Printf("   ✓ %s (available)\n", model)
			}
			continue
		}

		if !quiet {
			fmt.Printf("   ↓ Pulling %s...\n", model)
		}
		if err := PullModel(host, model, nil); err != nil {
			return pulled, fmt.Errorf("failed to pull %s: %w", model, err)
		}
		pulled = append(pulled, model)
		if !quiet {
			fmt.Printf("   ✓ %s (installed)\n", model)
		}
	}
	return pulled, nil
}

// ── Detect + Show + Confirm ───────────────────────────────────────────────

// DetectedConfig holds a fully resolved configuration ready for user confirmation.
type DetectedConfig struct {
	OllamaHost         string `json:"ollama_host"`
	OllamaAPIKey       string `json:"-"` // optional; persisted as ollama_api_key, never echoed
	OllamaRunning      bool   `json:"ollama_running"`
	EmbeddingModel     string `json:"embedding_model"`
	CodeEmbeddingModel string `json:"code_embedding_model,omitempty"`
	DocEmbeddingModel  string `json:"doc_embedding_model,omitempty"`
	LLMModel           string `json:"llm_model"`
	RerankModel        string `json:"rerank_model"`
	IndexDir           string `json:"index_dir"`
	MCPEnabled         bool   `json:"mcp_enabled"`
	ServerEnabled      bool   `json:"server_enabled"`
}

// DetectAll performs comprehensive auto-detection and returns a
// DetectedConfig suitable for user confirmation.
// If quickStart is true, prefers smaller models (tier 1) for faster onboarding.
func DetectAll(ollamaHost string, quickStart ...bool) DetectedConfig {
	det := DetectOllama(ollamaHost)

	// In quick-start mode, if no embedding model was found in the available
	// models, prefer the small tier-1 model for faster first experience.
	if len(quickStart) > 0 && quickStart[0] {
		hasEmbed := false
		for _, m := range det.ModelsFound {
			for _, prefix := range []string{"bge-m3", "snowflake-arctic-embed", "nomic-embed-text", "mxbai-embed"} {
				if strings.HasPrefix(m, prefix) {
					hasEmbed = true
					break
				}
			}
			if hasEmbed {
				break
			}
		}
		if !hasEmbed {
			det.EmbeddingModel = QuickStartEmbeddingModel() // nomic-embed-text (270 MB)
		}
	}

	cfgDir, _ := configpath.GetConfigDir()
	indexDir := filepath.Join(cfgDir, "indexes")

	return DetectedConfig{
		OllamaHost:     det.OllamaHost,
		OllamaRunning:  det.OllamaFound,
		EmbeddingModel: det.EmbeddingModel,
		LLMModel:       det.LLMModel,
		RerankModel:    det.RerankModel,
		IndexDir:       indexDir,
		MCPEnabled:     true,
		ServerEnabled:  false,
	}
}

// FormatDetectedConfig returns a human-readable summary of the detected config.
func FormatDetectedConfig(dc DetectedConfig) string {
	var sb strings.Builder
	sb.WriteString("  ┌─────────────────────────────────────────────────────┐\n")
	sb.WriteString("  │  gleann — auto-detected configuration               │\n")
	sb.WriteString("  │                                                     │\n")

	status := "✓ running"
	if !dc.OllamaRunning {
		status = "✗ not found"
	}
	sb.WriteString(fmt.Sprintf("  │  Ollama     : %-20s (%s)     │\n", dc.OllamaHost, status))
	sb.WriteString(fmt.Sprintf("  │  Embedding  : %-37s │\n", dc.EmbeddingModel))
	if dc.CodeEmbeddingModel != "" {
		sb.WriteString(fmt.Sprintf("  │  Code Embed : %-37s │\n", dc.CodeEmbeddingModel))
	}
	if dc.DocEmbeddingModel != "" {
		sb.WriteString(fmt.Sprintf("  │  Docs Embed : %-37s │\n", dc.DocEmbeddingModel))
	}
	sb.WriteString(fmt.Sprintf("  │  LLM        : %-37s │\n", dc.LLMModel))

	rerank := "(none)"
	if dc.RerankModel != "" {
		rerank = dc.RerankModel
	}
	sb.WriteString(fmt.Sprintf("  │  Reranker   : %-37s │\n", rerank))
	sb.WriteString(fmt.Sprintf("  │  Index dir  : %-37s │\n", dc.IndexDir))

	mcp := "disabled"
	if dc.MCPEnabled {
		mcp = "enabled"
	}
	sb.WriteString(fmt.Sprintf("  │  MCP server : %-37s │\n", mcp))

	srv := "disabled"
	if dc.ServerEnabled {
		srv = "enabled"
	}
	sb.WriteString(fmt.Sprintf("  │  REST API   : %-37s │\n", srv))

	sb.WriteString("  │                                                     │\n")
	sb.WriteString("  │  [y] Accept & continue (downloads models)           │\n")
	sb.WriteString("  │  [e] Edit a setting       [a] Advanced setup        │\n")
	sb.WriteString("  └─────────────────────────────────────────────────────┘\n")
	return sb.String()
}

// ApplyDetectedConfig writes the DetectedConfig to ~/.gleann/config.json.
func ApplyDetectedConfig(dc DetectedConfig) error {
	cfgDir, err := gleannConfigDir()
	if err != nil {
		return err
	}

	cfg := map[string]any{
		"embedding_provider": "ollama",
		"embedding_model":    dc.EmbeddingModel,
		"ollama_host":        dc.OllamaHost,
		"llm_provider":       "ollama",
		"llm_model":          dc.LLMModel,
		"index_dir":          dc.IndexDir,
		"mcp_enabled":        dc.MCPEnabled,
		"server_enabled":     dc.ServerEnabled,
		"completed":          true,
		"temperature":        0.7,
		"max_tokens":         4096,
		"top_k":              10,
	}
	if dc.OllamaAPIKey != "" {
		cfg["ollama_api_key"] = dc.OllamaAPIKey
	}
	if dc.CodeEmbeddingModel != "" {
		cfg["code_embedding_model"] = dc.CodeEmbeddingModel
	}
	if dc.DocEmbeddingModel != "" {
		cfg["doc_embedding_model"] = dc.DocEmbeddingModel
	}
	// Only these keys are set; every other key of an existing config.json (auth, allowed_roots, proxy_*, keys of
	// other versions) stays, and the file is written privately and atomically.
	// The optional keys this writer owns are removed when it has no value for them.
	return cfgfile.Edit(filepath.Join(cfgDir, "config.json"), cfg, []string{"ollama_api_key", "code_embedding_model", "doc_embedding_model"})
}
