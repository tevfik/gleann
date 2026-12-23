// Package embedding provides embedding computation via various providers
// (Ollama, OpenAI-compatible APIs).
package embedding

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/netutil"
	gleann "github.com/tevfik/gleann/pkg/gleann"

	"github.com/tevfik/gleann/pkg/retry"
)

// Provider is the embedding computation provider type.
type Provider string

const (
	ProviderOllama   Provider = "ollama"
	ProviderLlamaCPP Provider = "llamacpp"
	ProviderOpenAI   Provider = "openai"
	ProviderGemini   Provider = "gemini"
	ProviderNative   Provider = "native"
	ProviderEIF      Provider = "eif"
	ProviderBitLLM   Provider = "bitllm" // canonical alias for in-process bitllm.c runtime
	ProviderMock     Provider = "mock"
)

// ProgressCallback is called when a batch of embeddings completes with completed items and total items.
//
// It is an alias, not a defined type, on purpose: callers (the index builder)
// look for `SetProgressCallback(func(int, int))` through an interface, and a
// method taking a defined func type does not satisfy that. With a defined type
// no embedding progress was ever reported during a build.
type ProgressCallback = func(completed, total int)

// Computer computes embeddings using a specified provider.
type Computer struct {
	provider       Provider
	model          string
	baseURL        string
	apiKey         string
	dimensions     int
	batchSize      int
	concurrency    int
	promptTemplate string
	maxChars       *int // see Options.MaxChars
	client         *http.Client
	mu             sync.Mutex

	progressCb ProgressCallback
	cbMu       sync.RWMutex
}

// Options configures the embedding computer.
type Options struct {
	Provider       Provider
	Model          string
	BaseURL        string
	APIKey         string
	BatchSize      int
	Concurrency    int    // Number of concurrent batches
	PromptTemplate string // Prepended to text before embedding

	// MaxChars is the character cut applied to every text before it is
	// embedded. nil or -1 = the provider default (the token-limit estimate of
	// the model; none for eif, which tokenizes itself); 0 = no cut, the whole
	// text goes to the embedder; a positive value caps the text at that many
	// bytes (on a rune boundary).
	MaxChars *int

	// OwnKeyOnly stops NewComputer from filling an empty APIKey from the
	// environment (OPENAI_API_KEY): set for a separate embedding server,
	// which only ever gets its own key.
	OwnKeyOnly bool
}

// OptionsFromConfig builds the Options every embedder of cfg uses: the
// provider's endpoint and key (cfg.EmbeddingEndpoint), the batch size and
// concurrency (embedding_batch_size / embedding_concurrency, else batch_size /
// concurrency, else the provider default) and the character cut
// (embedding_max_chars). model is the embedding model to use.
func OptionsFromConfig(cfg gleann.Config, model string) Options {
	baseURL, apiKey := cfg.EmbeddingEndpoint()
	opts := Options{
		Provider:    Provider(cfg.EmbeddingProvider),
		Model:       model,
		BaseURL:     baseURL,
		APIKey:      apiKey,
		BatchSize:   cfg.BatchSize,
		Concurrency: cfg.Concurrency,
		MaxChars:    cfg.EmbeddingMaxChars,
		OwnKeyOnly:  cfg.EmbeddingKeyIsOwn(),
	}
	if cfg.EmbeddingBatchSize > 0 {
		opts.BatchSize = cfg.EmbeddingBatchSize
	}
	if cfg.EmbeddingConcurrency > 0 {
		opts.Concurrency = cfg.EmbeddingConcurrency
	}
	return opts
}

// NewComputer creates a new embedding computer.
func NewComputer(opts Options) *Computer {
	if opts.Provider == ProviderBitLLM {
		opts.Provider = ProviderEIF
	}
	if opts.BatchSize <= 0 {
		if opts.Provider == ProviderOllama {
			opts.BatchSize = 256 // Optimized for stability and GPU throughput without OOM
		} else if opts.Provider == ProviderLlamaCPP {
			opts.BatchSize = 32 // Optimal for local CPU llama-server without memory or token limit contention
		} else if opts.Provider == ProviderEIF {
			opts.BatchSize = 64 // In-process bitllm.c CPU batch
		} else {
			opts.BatchSize = 100 // External APIs handle larger batches
		}
	}
	if opts.Model == "" {
		opts.Model = "bge-m3"
	}
	if opts.Provider == "" {
		opts.Provider = ProviderOllama
	}
	if opts.BaseURL == "" {
		switch opts.Provider {
		case ProviderOllama:
			opts.BaseURL = resolveOllamaHost()
		case ProviderLlamaCPP:
			opts.BaseURL = gleann.DefaultLlamaCPPHost
		case ProviderOpenAI:
			opts.BaseURL = resolveOpenAIBaseURL()
		case ProviderGemini:
			opts.BaseURL = "https://generativelanguage.googleapis.com"
		}
	} else if opts.Provider == ProviderLlamaCPP && (strings.Contains(opts.BaseURL, "11434") || strings.Contains(opts.BaseURL, "(auto-scan")) {
		// Prevent cross-contamination from shared Config.OllamaHost defaults in callers
		opts.BaseURL = gleann.DefaultLlamaCPPHost
	} else if opts.Provider == ProviderOpenAI && strings.Contains(opts.BaseURL, "(auto-scan") {
		// The onboarding placeholder is not an endpoint.
		opts.BaseURL = resolveOpenAIBaseURL()
	}
	// An OpenAI-compatible URL on port 11434 is kept: it is Ollama's own
	// /v1 API. It used to be rewritten to api.openai.com, which sent the
	// whole corpus to OpenAI's cloud. Callers pass openai_base_url for this
	// provider (gleann.Config.EmbeddingEndpoint), never the Ollama host.
	if opts.Provider == ProviderOpenAI {
		opts.BaseURL = gleann.NormalizeOpenAIBaseURL(opts.BaseURL)
	}

	if opts.APIKey == "" && !opts.OwnKeyOnly {
		switch opts.Provider {
		case ProviderOllama:
			opts.APIKey = os.Getenv(gleann.OllamaAPIKeyEnv)
		case ProviderOpenAI:
			opts.APIKey = os.Getenv("OPENAI_API_KEY")
		case ProviderGemini:
			opts.APIKey = os.Getenv("GEMINI_API_KEY")
			if opts.APIKey == "" {
				opts.APIKey = os.Getenv("GOOGLE_API_KEY")
			}
		}
	}
	if opts.Concurrency <= 0 {
		if opts.Provider == ProviderOllama {
			opts.Concurrency = 2 // Prevents GPU VRAM exhaustion and thread contention
		} else if opts.Provider == ProviderLlamaCPP {
			opts.Concurrency = 2 // Embedded CPU server performs best with low concurrency
		} else if opts.Provider == ProviderEIF {
			opts.Concurrency = 1 // EIF runtime handles multi-core OpenMP parallelization internally
		} else {
			opts.Concurrency = 20 // External providers
		}
	}

	return &Computer{
		provider:       opts.Provider,
		model:          opts.Model,
		baseURL:        opts.BaseURL,
		apiKey:         opts.APIKey,
		batchSize:      opts.BatchSize,
		concurrency:    opts.Concurrency,
		promptTemplate: opts.PromptTemplate,
		maxChars:       opts.MaxChars,
		client: &http.Client{
			// Per-batch timeout: 5 minutes covers even large batches on modest GPUs.
			Timeout: 5 * time.Minute,
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   30 * time.Second,
					KeepAlive: 5 * time.Minute,
				}).DialContext,
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          100,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
				ResponseHeaderTimeout: 5 * time.Minute, // Waiting for Ollama to process the batch
			},
		},
	}
}

// SetProgressCallback registers a callback invoked as embedding batches complete.
func (c *Computer) SetProgressCallback(cb ProgressCallback) {
	c.cbMu.Lock()
	defer c.cbMu.Unlock()
	c.progressCb = cb
}

// Compute computes embeddings for the given texts.
func (c *Computer) Compute(ctx context.Context, texts []string) ([][]float32, error) {
	return c.compute(ctx, texts, retry.DefaultPolicy())
}

// compute is Compute with the retry policy of the batch calls.
func (c *Computer) compute(ctx context.Context, texts []string, policy retry.Policy) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	// Apply prompt template if set.
	c.mu.Lock()
	tmpl := c.promptTemplate
	c.mu.Unlock()
	processedTexts := make([]string, len(texts))
	if tmpl != "" {
		for i, t := range texts {
			processedTexts[i] = tmpl + t
		}
	} else {
		copy(processedTexts, texts)
	}

	// Cut texts that exceed the model's limit (or the configured cap).
	for i, t := range processedTexts {
		processedTexts[i] = c.cutText(t, 1)
	}

	allEmbeddings := make([][]float32, len(processedTexts))

	sem := make(chan struct{}, c.concurrency)
	var wg sync.WaitGroup
	var errOnce sync.Once
	var firstErr error
	var errMu sync.Mutex // protects firstErr reads

	// Calculate number of batches to avoid math.Ceil overhead
	numBatches := (len(processedTexts) + c.batchSize - 1) / c.batchSize
	var processedBatches atomic.Int32
	var processedItems atomic.Int64

	if len(processedTexts) > 50 {
		fmt.Fprintf(os.Stderr, "🚀 Starting embedding computation for %d items over %d batches (concurrency: %d)\n", len(processedTexts), numBatches, c.concurrency)
	}

	for i := 0; i < numBatches; i++ {
		start := i * c.batchSize
		end := start + c.batchSize
		if end > len(processedTexts) {
			end = len(processedTexts)
		}

		wg.Add(1)
		sem <- struct{}{} // Acquire semaphore

		go func(startIdx, endIdx int, batch []string) {
			defer wg.Done()
			defer func() { <-sem }() // Release semaphore

			// Don't start new work if there's an error
			errMu.Lock()
			hasErr := firstErr != nil
			errMu.Unlock()
			if hasErr {
				return
			}

			var embeddings [][]float32
			var err error

			err = retry.Do(ctx, policy, func() error {
				switch c.provider {
				case ProviderOllama:
					embeddings, err = c.computeOllama(ctx, batch)
				case ProviderOpenAI, ProviderLlamaCPP:
					embeddings, err = c.computeOpenAI(ctx, batch)
				case ProviderGemini:
					embeddings, err = c.computeGemini(ctx, batch)
				case ProviderNative:
					embeddings, err = c.computeNative(ctx, batch)
				case ProviderEIF:
					embeddings, err = c.computeEIF(ctx, batch)
				case ProviderMock:
					embeddings, err = c.computeMock(ctx, batch)
				default:
					return fmt.Errorf("unsupported provider: %s", c.provider)
				}
				return err
			})

			if err != nil {
				// Retry one-by-one (or adaptively halve a single oversized text on context overflow).
				if len(batch) > 1 || shouldHalveForRetry(err, batch[0]) {
					if len(batch) > 1 {
						fmt.Fprintf(os.Stderr, "⚠️ Batch %d failed, retrying one-by-one: %v\n", startIdx, err)
					}
					var singleRetryEmbeddings [][]float32
					for j, text := range batch {
						single, singleErr := c.computeSingleWithOverflowRetry(ctx, text)
						if singleErr != nil {
							errOnce.Do(func() {
								errMu.Lock()
								firstErr = fmt.Errorf("compute text %d (retry): %w", startIdx+j, singleErr)
								errMu.Unlock()
							})
							return
						}
						if len(single) == 0 {
							errOnce.Do(func() {
								errMu.Lock()
								firstErr = fmt.Errorf("compute text %d (retry): provider %q returned 0 embeddings", startIdx+j, c.provider)
								errMu.Unlock()
							})
							return
						}
						singleRetryEmbeddings = append(singleRetryEmbeddings, single...)
					}
					embeddings = singleRetryEmbeddings
				} else {
					errOnce.Do(func() {
						errMu.Lock()
						firstErr = fmt.Errorf("compute batch %d-%d: %w", startIdx, endIdx, err)
						errMu.Unlock()
					})
					return
				}
			}

			// Wait until embeddings are ready, then copy to master array thread-safe
			for i, emb := range embeddings {
				allEmbeddings[startIdx+i] = emb
			}

			// Atomic progress tracking
			current := processedBatches.Add(1)
			doneCount := int(processedItems.Add(int64(len(batch))))

			c.cbMu.RLock()
			cb := c.progressCb
			c.cbMu.RUnlock()
			if cb != nil {
				cb(doneCount, len(processedTexts))
			} else if len(processedTexts) > 50 {
				if current%10 == 0 || current == int32(numBatches) {
					fmt.Fprintf(os.Stderr, "⏳ Embeddings progress: %d / %d batches (%d/%d items) complete...\n", current, numBatches, doneCount, len(processedTexts))
				}
			}
		}(start, end, processedTexts[start:end])
	}

	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}

	// Cache dimensions from first result.
	// (Checked under the lock: Compute runs concurrently for parallel searches.)
	if len(allEmbeddings) > 0 {
		c.mu.Lock()
		if c.dimensions == 0 {
			c.dimensions = len(allEmbeddings[0])
		}
		c.mu.Unlock()
	}

	return allEmbeddings, nil
}

// isContextOverflowError reports whether err looks like an embedding provider
// rejecting an input because it exceeded the model's token/context limit
// (e.g. llama-server HTTP 400 "exceeds the available context size", Ollama
// "input length exceeds the context length", OpenAI "maximum context length").
func isContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"context size",
		"context length",
		"exceeds the available context",
		"too many tokens",
		"token limit",
		"n_ctx",
		"input is too long",
		"exceeds max",
		"maximum context",
		"input length",
		"sequence length",
		"max_tokens",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func (c *Computer) computeSingleRaw(ctx context.Context, text string) ([][]float32, error) {
	switch c.provider {
	case ProviderOllama:
		return c.computeOllama(ctx, []string{text})
	case ProviderOpenAI, ProviderLlamaCPP:
		return c.computeOpenAI(ctx, []string{text})
	case ProviderGemini:
		return c.computeGemini(ctx, []string{text})
	case ProviderNative:
		return c.computeNative(ctx, []string{text})
	case ProviderEIF:
		return c.computeEIF(ctx, []string{text})
	case ProviderMock:
		return c.computeMock(ctx, []string{text})
	default:
		return nil, fmt.Errorf("unsupported provider: %s", c.provider)
	}
}

// computeSingleWithOverflowRetry embeds one text after a failed batch or
// context-overflow error. It first tries the text as it is for a model with
// a short limit (its chunks fill that limit, and only one text of the batch
// may be at fault), then c.cutText(text, 2), and if the
// provider still reports a context/token overflow (or a bare HTTP 500 on an
// oversized input > 512 bytes, common on strict ctx=512 embedding servers),
// iteratively halves the text (down to a 128-byte floor, up to 4 halvings) so
// dense multilingual/technical passages never abort an index build.
func (c *Computer) computeSingleWithOverflowRetry(ctx context.Context, text string) ([][]float32, error) {
	if _, short := ShortTokenLimit(c.model); short {
		single, err := c.computeSingleRaw(ctx, text)
		if err == nil || !shouldHalveForRetry(err, text) {
			return single, err
		}
	}
	candidate := c.cutText(text, 2)
	single, err := c.computeSingleRaw(ctx, candidate)
	if err == nil || !shouldHalveForRetry(err, candidate) {
		return single, err
	}
	for attempt := 0; attempt < 4 && len(candidate) > 128; attempt++ {
		nextLen := len(candidate) / 2
		if nextLen < 128 {
			nextLen = 128
		}
		candidate = capText(candidate, nextLen)
		single, err = c.computeSingleRaw(ctx, candidate)
		if err == nil || !shouldHalveForRetry(err, candidate) {
			return single, err
		}
	}
	return single, err
}

func shouldHalveForRetry(err error, candidate string) bool {
	if isContextOverflowError(err) {
		return true
	}
	if len(candidate) > 512 && isHTTP500Error(err) {
		return true
	}
	return false
}

func isHTTP500Error(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "returned 500") ||
		strings.Contains(msg, "status 500") ||
		strings.Contains(msg, "500 internal server error")
}

// InProcess reports whether the provider runs inside gleann's own process
// (eif, native): such a call cannot be cancelled, and the first one loads the
// model, so a search gives it no deadline.
func (c *Computer) InProcess() bool {
	return c.provider == ProviderEIF || c.provider == ProviderNative
}

// ComputeInteractive is Compute for a call a person is waiting for (a search
// query, an explanation): it uses retry.InteractivePolicy, so an unreachable
// server fails at once instead of after the back-off of a build.
func (c *Computer) ComputeInteractive(ctx context.Context, texts []string) ([][]float32, error) {
	return c.compute(ctx, texts, retry.InteractivePolicy())
}

// ComputeSingle computes an embedding for a single text (a search query). A
// person is waiting for it, so it uses retry.InteractivePolicy: an unreachable
// server fails at once instead of after the back-off of a build.
func (c *Computer) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	results, err := c.ComputeInteractive(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("no embedding returned")
	}
	return results[0], nil
}

// Dimensions returns the embedding dimensions (0 if not yet computed).
func (c *Computer) Dimensions() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dimensions == 0 && c.provider == ProviderEIF {
		if d := c.getEIFDim(); d > 0 {
			c.dimensions = d
		}
	}
	return c.dimensions
}

// ModelName returns the model name.
func (c *Computer) ModelName() string {
	return c.model
}

// EngineRev tags the numerics of the engine for this model (gleann.GemmaDenseRev for eif with EmbeddingGemma-300m).
func (c *Computer) EngineRev() string {
	if c != nil && c.provider == ProviderEIF && gleann.IsEmbeddingGemma300(c.model) {
		return gleann.GemmaDenseRev
	}
	return ""
}

// EngineName is the provider that computes the vectors ("eif", "llamacpp", ...); the index meta records it.
func (c *Computer) EngineName() string {
	if c == nil { // a nil *Computer held in an interface (a server without an embedder) must not panic a search
		return ""
	}
	return string(c.provider)
}

// SetPromptTemplate updates the prompt template (e.g., switch between build/query templates).
func (c *Computer) SetPromptTemplate(template string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.promptTemplate = template
}

// modelTokenLimits maps model names to their maximum token limits.
var modelTokenLimits = map[string]int{
	// OpenAI
	"text-embedding-3-small": 8191,
	"text-embedding-3-large": 8191,
	"text-embedding-ada-002": 8191,
	// Ollama / open-source (Using safer constraints to avoid 400 errors)
	"bge-m3":                 2048,
	"bge-large-en-v1.5":      512,
	"bge-small-en-v1.5":      512,
	"nomic-embed-text":       2048,
	"mxbai-embed-large":      512,
	"all-minilm":             256,
	"snowflake-arctic-embed": 512,
	"qwen3-embedding":        8192,
	"embeddinggemma":         2048,
	"bilge-embedding":        2048,
	"multilingual-e5":        512,
	"e5-small":               512,
	// Gemini
	"text-embedding-004": 2048,
	// Default fallback
	"default": 384,
}

// cutPolicy resolves the character cut: cap > 0 is an explicit byte cap,
// none means the text is sent whole, and neither means the token-limit
// estimate of the model. eif tokenizes itself, so its default is none.
func (c *Computer) cutPolicy() (capChars int, none bool) {
	if c.maxChars != nil {
		switch {
		case *c.maxChars == 0:
			return 0, true
		case *c.maxChars > 0:
			return *c.maxChars, false
		}
	}
	return 0, c.provider == ProviderEIF
}

// cutText applies the cut policy to t. shrink > 1 makes the cut tighter for
// the one-by-one retry after a failed batch; a text that is sent whole stays
// whole.
func (c *Computer) cutText(t string, shrink int) string {
	capChars, none := c.cutPolicy()
	switch {
	case none:
		return t
	case capChars > 0:
		return capText(t, max(1, capChars/shrink))
	}
	if limit, short := ShortTokenLimit(c.model); short {
		return truncateTokens(t, shortCutTokens(limit)/shrink)
	}
	return TruncateToTokenLimit(t, GetModelTokenLimit(c.model)/shrink)
}

// cacheSalt names the cut policy for the embedding cache key. The default
// token-limit policy of the non-eif providers returns "" (except for the
// models of ShortTokenLimit, whose cut has changed) so existing cache
// entries stay valid; any other policy yields different vectors for long texts
// and gets its own keys.
func (c *Computer) cacheSalt() string {
	salt := ""
	capChars, none := c.cutPolicy()
	switch {
	case none:
		salt = "cut=none"
	case capChars > 0:
		salt = fmt.Sprintf("cut=%d", capChars)
	default:
		if limit, short := ShortTokenLimit(c.model); short {
			// Releases before the token estimate cut these at 800 to 1120 bytes.
			salt = fmt.Sprintf("cut=%dt", shortCutTokens(limit))
		}
	}
	// eif before bitllm.c's Dense-head fix left the EmbeddingGemma-300m Dense head out of its vectors; cached ones from
	// those releases are in the wrong space, so the fixed engine gets its own keys. (The key still has no provider:
	// a llamacpp computer with the same explicit cut and model string shares keys with eif, as before; that edge is
	// not worth invalidating every eif user's cache for.)
	if c.provider == ProviderEIF && gleann.IsEmbeddingGemma300(c.model) {
		salt += ";gemma-dense=1"
	}
	return salt
}

// capText cuts t to at most n bytes without splitting a UTF-8 sequence.
func capText(t string, n int) string {
	if n <= 0 || len(t) <= n {
		return t
	}
	for n > 0 && !utf8.RuneStart(t[n]) {
		n--
	}
	return t[:n]
}

// GetModelTokenLimit returns the token limit for a model.
func GetModelTokenLimit(model string) int {
	if limit, ok := modelTokenLimits[model]; ok {
		return limit
	}
	baseModel := strings.ToLower(model)
	if idx := strings.Index(baseModel, ":"); idx != -1 {
		baseModel = baseModel[:idx]
	}
	if limit, ok := modelTokenLimits[baseModel]; ok {
		return limit
	}
	if limit, ok := ShortTokenLimit(model); ok {
		return limit
	}
	return modelTokenLimits["default"]
}

// TruncateToTokenLimit approximates token count and truncates if needed.
func TruncateToTokenLimit(text string, maxTokens int) string {
	if maxTokens <= 0 {
		return text
	}

	// Aggressive truncation for very long files causing LLM context crash
	// Safety margin for Ollama context window overhead
	maxTokens = maxTokens - 64
	if maxTokens < 128 {
		maxTokens = 128
	}

	// 1 token approx = 2.5 chars average (for code, symbols take more tokens).
	maxChars := int(float64(maxTokens) * 2.5)

	if len(text) <= maxChars {
		return text
	}
	// Truncate on a valid UTF-8 rune boundary, then prefer a word boundary.
	truncated := capText(text, maxChars)
	lastSpace := strings.LastIndexByte(truncated, ' ')
	if lastSpace > 0 {
		return truncated[:lastSpace]
	}
	return truncated
}

// --- Ollama Provider ---

type ollamaEmbedRequest struct {
	Model    string `json:"model"`
	Input    any    `json:"input"`    // string or []string
	Truncate bool   `json:"truncate"` // let Ollama truncate if too long
}

type ollamaEmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
}

func (c *Computer) computeOllama(ctx context.Context, texts []string) ([][]float32, error) {
	// Ollama /api/embed supports batch input.
	reqBody := ollamaEmbedRequest{
		Model:    c.model,
		Input:    texts,
		Truncate: true,
	}

	// Use Encoder to avoid escaping <, >, & in HTML content.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(reqBody); err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	body := buf.Bytes()

	url := c.baseURL + "/api/embed"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "keep-alive")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		if isConnectionRefused(err) {
			return nil, fmt.Errorf("cannot connect to Ollama at %s — is it running?\n  Fix: ollama serve   (or: systemctl start ollama)\n  Check: gleann doctor", c.baseURL)
		}
		return nil, fmt.Errorf("POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, fmt.Errorf("POST %s returned %d (body unreadable: %v)", url, resp.StatusCode, readErr)
		}
		bodyStr := string(respBody)
		if resp.StatusCode == http.StatusNotFound && strings.Contains(bodyStr, "not found") {
			return nil, fmt.Errorf("model '%s' not found in Ollama\n  Fix: ollama pull %s\n  Available models: ollama list", c.model, c.model)
		}
		return nil, fmt.Errorf("POST %s returned %d: %s", url, resp.StatusCode, bodyStr)
	}

	var result ollamaEmbedResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if len(result.Embeddings) != len(texts) {
		return nil, fmt.Errorf("expected %d embeddings, got %d", len(texts), len(result.Embeddings))
	}

	return result.Embeddings, nil
}

// --- OpenAI Provider ---

type openAIEmbedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type openAIEmbedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

func (c *Computer) computeOpenAI(ctx context.Context, texts []string) ([][]float32, error) {
	if c.baseURL == "" {
		return nil, gleann.ErrOpenAIEndpointUnset
	}
	reqBody := openAIEmbedRequest{
		Model: c.model,
		Input: texts,
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	url := c.baseURL + "/v1/embeddings"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, fmt.Errorf("POST %s returned %d (body unreadable: %v)", url, resp.StatusCode, readErr)
		}
		return nil, fmt.Errorf("POST %s returned %d: %s", url, resp.StatusCode, string(respBody))
	}

	var result openAIEmbedResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	// Sort by index to preserve order.
	embeddings := make([][]float32, len(texts))
	allZeros := true
	for i, d := range result.Data {
		if d.Index != 0 || i == 0 {
			if d.Index != 0 {
				allZeros = false
			}
		}
	}
	if len(result.Data) > 1 && allZeros {
		// Server didn't populate index field, assume sequential order
		for i, d := range result.Data {
			if i < len(embeddings) {
				embeddings[i] = d.Embedding
			}
		}
	} else {
		for _, d := range result.Data {
			if d.Index >= 0 && d.Index < len(embeddings) {
				embeddings[d.Index] = d.Embedding
			}
		}
	}

	for i, emb := range embeddings {
		if emb == nil {
			return nil, fmt.Errorf("missing embedding at index %d from response (%d total returned for %d texts)", i, len(result.Data), len(texts))
		}
	}

	return embeddings, nil
}

// --- Settings ---

func resolveOllamaHost() string {
	if host := os.Getenv("OLLAMA_HOST"); host != "" {
		return host
	}
	return gleann.DefaultOllamaHost
}

// resolveOpenAIBaseURL returns OPENAI_BASE_URL or "": OpenAI's cloud is never
// a default (see gleann.ErrOpenAIEndpointUnset).
func resolveOpenAIBaseURL() string {
	return gleann.ResolveOpenAIBaseURL("")
}

// --- Gemini Provider ---

type geminiEmbedRequest struct {
	Requests []geminiEmbedPart `json:"requests"`
}

type geminiEmbedPart struct {
	Model   string        `json:"model"`
	Content geminiContent `json:"content"`
}

type geminiContent struct {
	Parts []geminiTextPart `json:"parts"`
}

type geminiTextPart struct {
	Text string `json:"text"`
}

type geminiEmbedResponse struct {
	Embeddings []struct {
		Values []float32 `json:"values"`
	} `json:"embeddings"`
}

func (c *Computer) computeGemini(ctx context.Context, texts []string) ([][]float32, error) {
	model := c.model
	if model == "" {
		model = "text-embedding-004"
	}

	// Gemini batch embed endpoint.
	requests := make([]geminiEmbedPart, len(texts))
	for i, text := range texts {
		requests[i] = geminiEmbedPart{
			Model: "models/" + model,
			Content: geminiContent{
				Parts: []geminiTextPart{{Text: text}},
			},
		}
	}

	reqBody := geminiEmbedRequest{Requests: requests}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	url := fmt.Sprintf("%s/v1beta/models/%s:batchEmbedContents", c.baseURL, model)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("x-goog-api-key", c.apiKey)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST gemini: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, fmt.Errorf("gemini returned %d (body unreadable: %v)", resp.StatusCode, readErr)
		}
		return nil, fmt.Errorf("gemini returned %d: %s", resp.StatusCode, string(respBody))
	}

	var result geminiEmbedResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if len(result.Embeddings) != len(texts) {
		return nil, fmt.Errorf("gemini returned %d embeddings for %d texts", len(result.Embeddings), len(texts))
	}
	embeddings := make([][]float32, len(result.Embeddings))
	for i, emb := range result.Embeddings {
		embeddings[i] = emb.Values
	}

	return embeddings, nil
}

// isConnectionRefused checks if an error is a "connection refused" network
// error, on every platform (see netutil.IsConnectionRefused).
func isConnectionRefused(err error) bool {
	return netutil.IsConnectionRefused(err)
}

// --- Mock Provider ---

// mockDims is the vector size of the mock provider.
const mockDims = 16

// computeMock returns a deterministic bag-of-words vector per text: each
// lowercase word adds 1 to the dimension its FNV hash selects, and the vector
// is normalised. Texts that share words are close, so tests that use the mock
// provider see a real ranking instead of every distance being equal (with a
// constant vector, vector search returned an arbitrary order and hybrid
// search could drop a strong lexical match). A text without words gets a
// fixed non-zero vector so cosine distance stays defined.
func (c *Computer) computeMock(ctx context.Context, texts []string) ([][]float32, error) {
	embeddings := make([][]float32, len(texts))
	for i, text := range texts {
		embeddings[i] = mockVector(text)
	}
	return embeddings, nil
}

func mockVector(text string) []float32 {
	emb := make([]float32, mockDims)
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, w := range words {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		emb[h.Sum32()%mockDims]++
	}
	var norm float64
	for _, v := range emb {
		norm += float64(v) * float64(v)
	}
	if norm == 0 {
		emb[0] = 0.1
		return emb
	}
	inv := float32(1 / math.Sqrt(norm))
	for j := range emb {
		emb[j] *= inv
	}
	return emb
}
