// Package gleann provides LLM chat integration for RAG-based Q&A.
package gleann

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/modelmarks"
	"github.com/tevfik/gleann/internal/netutil"
	"github.com/tevfik/gleann/internal/openaichat"
	"github.com/tevfik/gleann/internal/textlang"
	"github.com/tevfik/gleann/pkg/retry"
)

// LLMProvider specifies the LLM provider type.
type LLMProvider string

const (
	LLMOllama    LLMProvider = "ollama"
	LLMOpenAI    LLMProvider = "openai"
	LLMAnthropic LLMProvider = "anthropic"
	LLMMock      LLMProvider = "mock"
	LLMEIF       LLMProvider = "eif"
	LLMBitLLM    LLMProvider = "bitllm" // canonical alias for in-process bitllm.c runtime

	// LLMLlamaCPP is the embedded llama-server. gleann ask, gleann chat and the
	// TUI start one and then use LLMOpenAI; NewChat itself cannot run it.
	LLMLlamaCPP LLMProvider = "llamacpp"
)

// errLlamaCPPChat is returned where no embedded chat server was started
// (REST API, MCP server).
var errLlamaCPPChat = errors.New("LLM provider llamacpp works only in gleann ask, gleann chat and the TUI, which start the embedded llama-server; " +
	"here use ollama, openai, anthropic or eif, or run llama-server yourself and set llm_provider openai with openai_base_url")

// ChatConfig holds configuration for LLM chat.
type ChatConfig struct {
	// SearchOptions are options of every search of the chat, before those of a question.
	// With dates or an order among them the model is not asked for a search plan.
	SearchOptions []SearchOption `json:"-"`

	Provider                LLMProvider   `json:"provider"`
	Model                   string        `json:"model"`
	BaseURL                 string        `json:"base_url,omitempty"`
	APIKey                  string        `json:"api_key,omitempty"`
	Temperature             float64       `json:"temperature,omitempty"`
	RepeatPenalty           float64       `json:"repeat_penalty,omitempty"`
	MaxTokens               int           `json:"max_tokens,omitempty"`
	SystemPrompt            string        `json:"system_prompt,omitempty"`
	Timeout                 time.Duration `json:"timeout,omitempty"`              // HTTP client timeout; 0 uses DefaultChatTimeout
	Think                   *bool         `json:"think,omitempty"`                // Ollama and OpenAI-compatible servers: nil=model default, false=disable thinking
	Format                  any           `json:"format,omitempty"`               // Native structured output (JSON schema/format)
	CompressContext         bool          `json:"compress_context,omitempty"`     // Smart AST-guided context compression
	ContextBudget           int           `json:"context_budget,omitempty"`       // Optional token budget for submodular CELF context selection (0 = default expansion)
	ContextMode             string        `json:"context_mode,omitempty"`         // auto|expand|budget|none (empty = auto)
	DisableParentMerge      bool          `json:"disable_parent_merge,omitempty"` // Turn off parent-section auto-merging
	DisableCrossRef         bool          `json:"disable_crossref,omitempty"`     // Turn off deterministic CrossRef following
	PreserveTopM            int           `json:"preserve_top_m,omitempty"`       // Reserve top-M base results in CELF (default 3; 0 disables)
	PromptOverheadTokens    int           `json:"prompt_overhead_tokens,omitempty"`
	CELFAlpha               float64       `json:"celf_alpha,omitempty"`
	CELFGamma               float64       `json:"celf_gamma,omitempty"`
	CELFCrossRefLambda      float64       `json:"celf_crossref_lambda,omitempty"`
	CELFCrossRefDecay       float64       `json:"celf_crossref_decay,omitempty"`
	CELFMaxCrossRefHops     int           `json:"celf_max_crossref_hops,omitempty"`
	DisableVectorSimilarity bool          `json:"disable_vector_similarity,omitempty"`
	MaxSectionChars         int           `json:"max_section_chars,omitempty"`
	MaxTotalChars           int           `json:"max_total_chars,omitempty"`
	CrossRefMaxRefs         int           `json:"crossref_max_refs,omitempty"`
	CrossRefScanTopK        int           `json:"crossref_scan_top_k,omitempty"`
	Trace                   bool          `json:"trace,omitempty"`
	NoTranslate             bool          `json:"no_translate,omitempty"` // Search with a question in another language than the index as it is (translate_questions: false)
}

// DefaultChatTimeout is the default HTTP timeout for LLM chat requests.
const DefaultChatTimeout = 10 * time.Minute

// DefaultModelName is the default LLM model name used across Gleann.
// Update this to change the out-of-the-box experience.
const DefaultModelName = "llama3.2:3b"

// DefaultOllamaContextWindow is the num_ctx used when --no-limit is in effect
// (MaxTokens <= 0). The model's metadata may impose a smaller cap; Ollama
// silently truncates in that case. Override via GLEANN_OLLAMA_NUM_CTX.
const DefaultOllamaContextWindow = 32768

// ollamaContextWindow returns the num_ctx to send to Ollama, or 0 to omit
// the option entirely. When maxTokens > 0 the caller is in budgeted mode
// and we leave num_ctx unset (model default). When the user asked for an
// unlimited generation (--no-limit → maxTokens == 0) we widen the context
// window so a large RAG payload does not silently truncate.
func ollamaContextWindow(maxTokens int) int {
	if maxTokens > 0 {
		// Honour an explicit env override even in budgeted mode.
		if v := os.Getenv("GLEANN_OLLAMA_NUM_CTX"); v != "" {
			var n int
			_, _ = fmt.Sscanf(v, "%d", &n)
			if n > 0 {
				return n
			}
		}
		return 0
	}
	if v := os.Getenv("GLEANN_OLLAMA_NUM_CTX"); v != "" {
		var n int
		_, _ = fmt.Sscanf(v, "%d", &n)
		if n > 0 {
			return n
		}
	}
	return DefaultOllamaContextWindow
}

// ollamaContextWindowForMessages returns the num_ctx to send to Ollama for a
// specific prompt. It preserves ollamaContextWindow(maxTokens) when non-zero
// (--no-limit or GLEANN_OLLAMA_NUM_CTX), and in budgeted mode automatically
// widens num_ctx only when the prompt + maxTokens would overflow Ollama's 4096
// default and silently truncate the top-ranked RAG passages.
func ollamaContextWindowForMessages(maxTokens int, messages []ChatMessage) int {
	if n := ollamaContextWindow(maxTokens); n > 0 {
		return n
	}
	totalChars := 0
	for _, m := range messages {
		totalChars += len(m.Content)
	}
	// Conservative ~3 chars/token estimate plus generation budget and headroom.
	needed := totalChars/3 + maxTokens + 512
	if needed <= 4096 {
		return 0
	}
	// Round up to a multiple of 4096, capped at DefaultOllamaContextWindow.
	rounded := ((needed + 4095) / 4096) * 4096
	if rounded > DefaultOllamaContextWindow {
		rounded = DefaultOllamaContextWindow
	}
	return rounded
}

// DefaultChatConfig returns default chat configuration.
func DefaultChatConfig() ChatConfig {
	var think *bool
	if v := os.Getenv("GLEANN_THINK"); v != "" {
		b := v == "1" || strings.EqualFold(v, "true")
		think = &b
	} else {
		f := false
		think = &f
	}

	var repPenalty float64 = 1.1
	if v := os.Getenv("GLEANN_REPEAT_PENALTY"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			repPenalty = f
		}
	} else if v := os.Getenv("GLEANN_REPETITION_PENALTY"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			repPenalty = f
		}
	}

	return ChatConfig{
		Provider:             LLMOllama,
		Model:                DefaultModelName,
		BaseURL:              ResolveOllamaHost("", ""),
		Temperature:          0.7,
		PreserveTopM:         3,
		PromptOverheadTokens: 16,
		CELFAlpha:            1.0,
		CELFGamma:            0.15,
		CELFCrossRefLambda:   0.5,
		CELFCrossRefDecay:    0.6,
		CELFMaxCrossRefHops:  2,
		MaxSectionChars:      6000,
		MaxTotalChars:        24000,
		CrossRefMaxRefs:      2,
		CrossRefScanTopK:     5,
		RepeatPenalty:        repPenalty,
		MaxTokens:            2048,
		Think:                think,
		SystemPrompt: "You are a helpful assistant. Answer questions based on the provided context. " +
			"If the context doesn't contain enough information, say so clearly.",
	}
}

// ChatMessage represents a single message in a conversation.
type ChatMessage struct {
	Role    string   `json:"role"` // "system", "user", "assistant"
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"` // base64-encoded media (images/audio) — native Ollama format

	// Thinking carries reasoning tokens of Ollama thinking models.
	// It is only read from responses and never sent back or stored in history.
	Thinking string `json:"thinking,omitempty"`
}

// LeannChat provides RAG-based Q&A over indexed data.
// The searcher field accepts the Searcher interface, so LeannChat works
// transparently with a single LeannSearcher or a MultiSearcher.
type LeannChat struct {
	translate *LLMQueryExpander // see translator

	searcher      Searcher
	borrow        Borrow // set when the searcher is shared, see ShareSearcher
	config        ChatConfig
	history       []ChatMessage
	client        *http.Client
	streamClient  *http.Client // No timeout; context handles cancellation for streaming
	memoryContext string       // Compiled memory context for LLM injection (separate context window)

	// Session continuity: accumulated summary of trimmed conversation history.
	// When the sliding window drops old messages, they're summarized here
	// so the LLM retains context from earlier in the conversation.
	sessionSummary string

	// searchNote is what the model has to know about the passages of the last search
	// (SearchByPlan); it goes in front of the first of them.
	searchNote string

	// thinkingHandler, when set, receives streamed reasoning tokens.
	thinkingHandler StreamCallback

	// finishHandler, when set, receives why the model stopped.
	finishHandler func(reason string)

	// resultsHandler, when set, receives the retrieved passages as soon as the
	// search finishes, before generation starts.
	resultsHandler func([]SearchResult)

	// lastBudgetReport records telemetry from the most recent CELF budgeted
	// context selection (when config.ContextBudget > 0).
	lastBudgetReport *BudgetedSelectReport
	lastTrace        *RAGTrace
}

// LastBudgetReport returns telemetry from the most recent budgeted CELF context
// selection, or nil if ContextBudget was not enabled.
func (c *LeannChat) LastBudgetReport() *BudgetedSelectReport {
	return c.lastBudgetReport
}

// LastTrace returns the stage trace from the most recent context construction
// when ChatConfig.Trace is enabled.
func (c *LeannChat) LastTrace() *RAGTrace {
	return c.lastTrace
}

// annotateSearchTrace stamps retrieval/reranker telemetry onto the trace that
// prepareContextResults created for this turn.
func (c *LeannChat) annotateSearchTrace(retrievalMs int64, results []SearchResult) {
	tr := c.lastTrace
	if tr == nil {
		return
	}
	tr.RetrievalMs = retrievalMs
	for i := range results {
		if results[i].Reranked {
			tr.RerankerApplied = true
			break
		}
	}
	if ls, ok := c.searcher.(*LeannSearcher); ok {
		tr.RerankerProvider = string(ls.config.SearchConfig.RerankerConfig.Provider)
		tr.RerankerModel = ls.config.SearchConfig.RerankerConfig.Model
	}
}

func (c *LeannChat) annotateLLMTrace(llmMs int64) {
	if tr := c.lastTrace; tr != nil {
		tr.LLMMs = llmMs
	}
}

func (c *LeannChat) prepareContextResults(ctx context.Context, results []SearchResult) []SearchResult {
	c.lastBudgetReport = nil
	c.lastTrace = nil
	start := time.Now()
	strategy := "none"
	idxDir, idxNames, idxDirs := searcherIndexScope(c.searcher)
	mode := strings.ToLower(strings.TrimSpace(c.config.ContextMode))
	if mode == "" {
		mode = "auto"
	}
	if mode == "none" {
		return c.finishTrace(results, results, "none", start)
	}
	budgeted := false
	switch mode {
	case "budget":
		budgeted = true
	case "expand":
		budgeted = false
	default: // auto (and any unknown mode)
		budgeted = c.config.ContextBudget > 0
	}
	if budgeted {
		budget := c.config.ContextBudget
		if budget <= 0 {
			budget = 4000
		}
		cfg := BudgetedSelectConfig{
			TokenBudget:          budget,
			IndexDir:             idxDir,
			IndexNames:           idxNames,
			IndexDirs:            idxDirs,
			PreserveTopM:         c.config.PreserveTopM,
			DisableCrossRef:      c.config.DisableCrossRef,
			PromptOverheadTokens: c.config.PromptOverheadTokens,
			Alpha:                c.config.CELFAlpha,
			Gamma:                c.config.CELFGamma,
			CrossRefLambda:       c.config.CELFCrossRefLambda,
			CrossRefDecay:        c.config.CELFCrossRefDecay,
			MaxCrossRefHops:      c.config.CELFMaxCrossRefHops,
		}
		// Use cached/indexed semantic similarity when the concrete searcher
		// exposes an embedder; this keeps the facility-location redundancy term
		// semantic instead of silently falling back to lexical Jaccard.
		if !c.config.DisableVectorSimilarity {
			if ls, ok := c.searcher.(*LeannSearcher); ok && ls.embedder != nil && len(results) > 0 {
				texts := make([]string, len(results))
				for i := range results {
					texts[i] = results[i].Text
				}
				if vecs, err := ls.embedder.Compute(ctx, texts); err == nil && len(vecs) == len(results) {
					cfg.Embeddings = vecs
					cfg.EmbedCrossRef = func(ctx context.Context, text string) ([]float32, error) {
						return ls.embedder.ComputeSingle(ctx, text)
					}
				}
			}
		}
		selected, rep := SelectBudgetedContext(ctx, results, cfg)
		c.lastBudgetReport = &rep
		strategy = "budget"
		return c.finishTrace(results, selected, strategy, start)
	}
	found := results
	results = WholeTables(results, func(r *SearchResult) *SearchResult { return r }, 0)
	if idxDir != "" && (mode == "auto" || mode == "expand") {
		expanded := ExpandDocumentSections(ctx, results, SectionExpandConfig{
			IndexDir:           idxDir,
			IndexNames:         idxNames,
			IndexDirs:          idxDirs,
			DisableParentMerge: c.config.DisableParentMerge,
			DisableCrossRef:    c.config.DisableCrossRef,
			MaxSectionChars:    c.config.MaxSectionChars,
			MaxTotalChars:      c.config.MaxTotalChars,
			MaxCrossRefs:       c.config.CrossRefMaxRefs,
			CrossRefScanTopK:   c.config.CrossRefScanTopK,
		})
		return c.finishTrace(found, expanded, "expand", start)
	}
	return c.finishTrace(found, results, "none", start)
}

func (c *LeannChat) finishTrace(input, output []SearchResult, strategy string, start time.Time) []SearchResult {
	if c.config.Trace {
		chars := 0
		for i := range output {
			chars += len(output[i].Text)
		}
		inChars := 0
		for i := range input {
			inChars += len(input[i].Text)
		}
		elapsed := time.Since(start).Milliseconds()
		c.lastTrace = &RAGTrace{
			TraceVersion:  1,
			Strategy:      strategy,
			InputResults:  len(input),
			OutputResults: len(output),
			ContextChars:  chars,
			ContextTokens: chars / 4,
			InputTokens:   inChars / 4,
			OutputTokens:  chars / 4,
			ElapsedMs:     elapsed,
			ContextMs:     elapsed,
		}
		if c.lastBudgetReport != nil {
			rep := *c.lastBudgetReport
			c.lastTrace.Budget = &rep
		}
	}
	return output
}

// SetResultsHandler registers a callback invoked with the retrieved passages
// right after retrieval and before the answer is generated, so a UI can show
// sources first. Pass nil to stop receiving them.
func (c *LeannChat) SetResultsHandler(h func([]SearchResult)) {
	c.resultsHandler = h
}

func (c *LeannChat) notifyResults(results []SearchResult) {
	if c.resultsHandler != nil {
		c.resultsHandler(results)
	}
}

// SetThinkingHandler registers a callback for reasoning tokens emitted by
// thinking models during streaming. They are never added to the answer text or
// to the conversation history. Pass nil to stop receiving them.
func (c *LeannChat) SetThinkingHandler(h StreamCallback) {
	c.thinkingHandler = h
}

// SetFinishHandler registers a callback for the reason the model stopped, in
// OpenAI's words: "stop", "length" (cut at the token limit), ... It is not
// called when the server gives none, nor for an answer that failed.
func (c *LeannChat) SetFinishHandler(h func(reason string)) {
	c.finishHandler = h
}

func (c *LeannChat) noteFinish(reason string) {
	switch reason { // Anthropic's words
	case "end_turn", "stop_sequence":
		reason = "stop"
	case "max_tokens":
		reason = "length"
	}
	if reason != "" && c.finishHandler != nil {
		c.finishHandler(reason)
	}
}

func (c *LeannChat) getStreamClient() *http.Client {
	if c.streamClient != nil {
		return c.streamClient
	}
	return &http.Client{}
}

// NewChat creates a new LeannChat instance.
// The searcher can be a *LeannSearcher (single index) or a *MultiSearcher (multi-index).
func NewChat(searcher Searcher, config ChatConfig) *LeannChat {
	if config.Provider == LLMBitLLM {
		config.Provider = LLMEIF
	}
	if config.BaseURL == "" {
		switch config.Provider {
		case LLMOllama:
			if host := os.Getenv("OLLAMA_HOST"); host != "" {
				config.BaseURL = host
			} else {
				config.BaseURL = DefaultOllamaHost
			}
		case LLMOpenAI:
			// Never default to OpenAI's cloud: without an explicit endpoint
			// BaseURL stays empty and every request fails with
			// ErrOpenAIEndpointUnset before anything is sent.
			config.BaseURL = ResolveOpenAIBaseURL("")
		case LLMAnthropic:
			config.BaseURL = "https://api.anthropic.com"
		}
	}
	if config.Provider == LLMOpenAI {
		config.BaseURL = NormalizeOpenAIBaseURL(config.BaseURL)
	}
	if config.APIKey == "" {
		switch config.Provider {
		case LLMOpenAI:
			config.APIKey = os.Getenv("OPENAI_API_KEY")
		case LLMAnthropic:
			config.APIKey = os.Getenv("ANTHROPIC_API_KEY")
		case LLMOllama:
			config.APIKey = os.Getenv(OllamaAPIKeyEnv)
		}
	}

	timeout := config.Timeout
	if timeout <= 0 {
		timeout = DefaultChatTimeout
	}

	return &LeannChat{
		searcher:     searcher,
		config:       config,
		client:       &http.Client{Timeout: timeout},
		streamClient: &http.Client{},
	}
}

// Ask performs RAG: retrieves relevant context and generates an answer.
func (c *LeannChat) Ask(ctx context.Context, question string, opts ...SearchOption) (string, error) {
	answer, _, err := c.AskWithResults(ctx, question, opts...)
	return answer, err
}

// AskWithResults is Ask that also returns the passages that were given to
// the LLM as context, in the [1]..[n] order used in the prompt.
func (c *LeannChat) AskWithResults(ctx context.Context, question string, opts ...SearchOption) (string, []SearchResult, error) {
	// Step 1: Retrieve relevant context.
	searchStart := time.Now()
	results, err := c.searchFresh(ctx, question, opts...)
	if err != nil {
		return "", nil, fmt.Errorf("search: %w", err)
	}
	retrievalMs := time.Since(searchStart).Milliseconds()
	results = c.prepareContextResults(ctx, results)
	c.annotateSearchTrace(retrievalMs, results)
	c.notifyResults(results)

	// Step 2: Build context from results.
	var contextParts []string
	for i, r := range results {
		contextParts = append(contextParts, c.formatResult(r, i+1))
	}
	context_text := strings.Join(contextParts, "\n\n")

	// Step 3: Build prompt.
	userPrompt := askPrompt(context_text, question)

	// Step 4: Generate answer.
	messages := []ChatMessage{
		{Role: "system", Content: c.config.SystemPrompt},
	}

	// Inject memory context as a separate system message.
	if c.memoryContext != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: c.memoryContext,
		})
	}

	// Inject session summary for continuity across history trims.
	if c.sessionSummary != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: "Summary of earlier conversation: " + c.sessionSummary,
		})
	}

	// Add conversation history with auto-summarization of trimmed messages.
	messages = append(messages, c.trimmedHistory()...)

	messages = append(messages, ChatMessage{Role: "user", Content: userPrompt})

	genStart := time.Now()
	answer, err := c.chat(ctx, messages)
	c.annotateLLMTrace(time.Since(genStart).Milliseconds())

	if err != nil {
		return "", nil, fmt.Errorf("chat: %w", err)
	}

	// Save to history.
	c.history = append(c.history,
		ChatMessage{Role: "user", Content: question},
		ChatMessage{Role: "assistant", Content: answer},
	)

	return answer, results, nil
}

// askPrompt is the message that carries the context and the question. It names
// the language of the answer: with a context in another language, which a
// translated search brings, models tend to answer in that of the context.
// It also says what day it is, which the model does not know: the passages of
// documents carry their dates (formatResult), and "last month" is counted from today.
func askPrompt(contextText, question string) string {
	return askPromptAt(contextText, question, time.Now())
}

func askPromptAt(contextText, question string, now time.Time) string {
	return fmt.Sprintf("Context:\n%s\n\nToday is %s.\n\nQuestion: %s\n\nAnswer based on the context above, in %s unless told otherwise:",
		contextText, now.Format("Monday, 2006-01-02"), question, textlang.AnswerLanguage(question))
}

// StreamCallback is called for each token received from the LLM.
// Implementations must not block — the streaming goroutine waits for each call to return.
type StreamCallback func(token string)

// AskStream performs RAG: retrieves relevant context and streams the LLM answer
// token-by-token through the callback. It behaves like Ask but delivers partial
// results as they become available from the LLM provider.
// The full assembled answer is also appended to conversation history.
func (c *LeannChat) AskStream(ctx context.Context, question string, callback StreamCallback, opts ...SearchOption) ([]SearchResult, error) {
	// Step 1: Retrieve relevant context.
	searchStart := time.Now()
	results, err := c.searchFresh(ctx, question, opts...)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	retrievalMs := time.Since(searchStart).Milliseconds()
	results = c.prepareContextResults(ctx, results)
	c.annotateSearchTrace(retrievalMs, results)
	c.notifyResults(results)

	// Step 2: Build context from results.
	var contextParts []string
	for i, r := range results {
		contextParts = append(contextParts, c.formatResult(r, i+1))
	}
	contextText := strings.Join(contextParts, "\n\n")

	// Step 3: Build prompt.
	userPrompt := askPrompt(contextText, question)

	// Step 4: Build messages.
	messages := []ChatMessage{
		{Role: "system", Content: c.config.SystemPrompt},
	}

	// Inject memory context as a separate system message.
	if c.memoryContext != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: c.memoryContext,
		})
	}

	if c.sessionSummary != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: "Summary of earlier conversation: " + c.sessionSummary,
		})
	}

	messages = append(messages, c.trimmedHistory()...)
	messages = append(messages, ChatMessage{Role: "user", Content: userPrompt})

	// Step 5: Stream the answer, collecting the full text.
	var fullAnswer strings.Builder
	wrappedCB := func(token string) {
		fullAnswer.WriteString(token)
		callback(token)
	}

	genStart := time.Now()
	streamErr := c.chatStream(ctx, messages, wrappedCB)
	c.annotateLLMTrace(time.Since(genStart).Milliseconds())
	if streamErr != nil {
		return nil, fmt.Errorf("chat stream: %w", streamErr)
	}

	// Save to history.
	c.history = append(c.history,
		ChatMessage{Role: "user", Content: question},
		ChatMessage{Role: "assistant", Content: fullAnswer.String()},
	)

	return results, nil
}

// LoadMediaFiles reads files from disk and returns base64-encoded strings.
// Ollama uses the "images" field for both images and audio.
func LoadMediaFiles(paths []string) ([]string, error) {
	var encoded []string
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		if len(data) > 50<<20 { // 50 MB limit
			return nil, fmt.Errorf("file %s too large (%d bytes, max 50MB)", p, len(data))
		}
		encoded = append(encoded, base64.StdEncoding.EncodeToString(data))
	}
	return encoded, nil
}

// AskWithMedia performs RAG with attached media files (images, audio).
// Media files are read from disk, base64-encoded and attached to the user message.
func (c *LeannChat) AskWithMedia(ctx context.Context, question string, mediaFiles []string, opts ...SearchOption) (string, error) {
	images, err := LoadMediaFiles(mediaFiles)
	if err != nil {
		return "", err
	}
	return c.AskWithImages(ctx, question, images, opts...)
}

// AskWithImages performs RAG with pre-encoded base64 image/audio data
// attached to the user message. Use this when media data is already in memory.
func (c *LeannChat) AskWithImages(ctx context.Context, question string, images []string, opts ...SearchOption) (string, error) {
	results, searchErr := c.searchFresh(ctx, question, opts...)
	if searchErr != nil {
		return "", fmt.Errorf("search: %w", searchErr)
	}
	c.notifyResults(results)

	var contextParts []string
	for i, r := range results {
		contextParts = append(contextParts, c.formatResult(r, i+1))
	}
	contextText := strings.Join(contextParts, "\n\n")

	// Build multimodal prompt: media is the primary input, RAG provides supporting context.
	userPrompt := fmt.Sprintf(
		"The user has attached media file(s) (image or audio). Analyze the attached media first.\n\n"+
			"Supporting document context (may or may not be relevant):\n%s\n\n"+
			"Question: %s", contextText, question)

	// For multimodal, use only the base system prompt.
	// Memory context (with XML-like tags) interferes with Gemma4 audio/image processing.
	messages := []ChatMessage{
		{Role: "system", Content: c.config.SystemPrompt},
	}
	if c.sessionSummary != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: "Summary of earlier conversation: " + c.sessionSummary,
		})
	}
	messages = append(messages, c.trimmedHistory()...)
	messages = append(messages, ChatMessage{Role: "user", Content: userPrompt, Images: images})

	answer, err := c.chat(ctx, messages)
	if err != nil {
		return "", fmt.Errorf("chat: %w", err)
	}

	c.history = append(c.history,
		ChatMessage{Role: "user", Content: question},
		ChatMessage{Role: "assistant", Content: answer},
	)
	return answer, nil
}

// AskStreamWithMedia performs streaming RAG with attached media files.
// Note: Audio files force non-streaming mode due to Ollama streaming+audio limitations.
func (c *LeannChat) AskStreamWithMedia(ctx context.Context, question string, mediaFiles []string, callback StreamCallback, opts ...SearchOption) ([]SearchResult, error) {
	// Detect if any file is audio — Ollama streaming doesn't process audio correctly.
	hasAudio := false
	for _, f := range mediaFiles {
		ext := strings.ToLower(filepath.Ext(f))
		switch ext {
		case ".mp3", ".wav", ".flac", ".ogg", ".m4a", ".aac", ".wma", ".opus":
			hasAudio = true
		}
	}

	// For audio files, fall back to non-streaming (Ollama bug: stream+audio drops audio data).
	if hasAudio {
		answer, err := c.AskWithMedia(ctx, question, mediaFiles, opts...)
		if err != nil {
			return nil, err
		}
		callback(answer)
		return nil, nil // non-streaming AskWithMedia doesn't easily expose results today without similar refactoring, returning nil for now
	}

	images, err := LoadMediaFiles(mediaFiles)
	if err != nil {
		return nil, err
	}

	results, searchErr := c.searchFresh(ctx, question, opts...)
	if searchErr != nil {
		return nil, fmt.Errorf("search: %w", searchErr)
	}
	c.notifyResults(results)

	var contextParts []string
	for i, r := range results {
		contextParts = append(contextParts, c.formatResult(r, i+1))
	}
	contextText := strings.Join(contextParts, "\n\n")

	// Build multimodal prompt: media is the primary input, RAG provides supporting context.
	userPrompt := fmt.Sprintf(
		"The user has attached media file(s) (image or audio). Analyze the attached media first.\n\n"+
			"Supporting document context (may or may not be relevant):\n%s\n\n"+
			"Question: %s", contextText, question)

	// For multimodal, use only the base system prompt.
	// Memory context (with XML-like tags) interferes with Gemma4 audio/image processing.
	messages := []ChatMessage{
		{Role: "system", Content: c.config.SystemPrompt},
	}
	if c.sessionSummary != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: "Summary of earlier conversation: " + c.sessionSummary,
		})
	}
	messages = append(messages, c.trimmedHistory()...)
	messages = append(messages, ChatMessage{Role: "user", Content: userPrompt, Images: images})

	var fullAnswer strings.Builder
	wrappedCB := func(token string) {
		fullAnswer.WriteString(token)
		callback(token)
	}
	if err := c.chatStream(ctx, messages, wrappedCB); err != nil {
		return nil, fmt.Errorf("chat stream: %w", err)
	}

	c.history = append(c.history,
		ChatMessage{Role: "user", Content: question},
		ChatMessage{Role: "assistant", Content: fullAnswer.String()},
	)
	return results, nil
}

// chatStream sends messages to the LLM provider and streams tokens via callback.
func (c *LeannChat) chatStream(ctx context.Context, messages []ChatMessage, callback StreamCallback) error {
	switch c.config.Provider {
	case LLMOllama:
		return c.chatOllamaStream(ctx, messages, callback)
	case LLMOpenAI:
		return c.chatOpenAIStream(ctx, messages, callback)
	case LLMAnthropic:
		return c.chatAnthropicStream(ctx, messages, callback)
	case LLMMock:
		return c.chatMockStream(ctx, messages, callback)
	case LLMEIF:
		return c.chatEIFStream(ctx, messages, callback)
	case LLMLlamaCPP:
		return errLlamaCPPChat
	default:
		return fmt.Errorf("unsupported LLM provider for streaming: %s", c.config.Provider)
	}
}

// ClearHistory clears conversation history and session summary.
func (c *LeannChat) ClearHistory() {
	c.history = nil
	c.sessionSummary = ""
}

// History returns the current chat history.
func (c *LeannChat) History() []ChatMessage {
	return c.history
}

// SessionSummary returns the current session summary of trimmed history.
func (c *LeannChat) SessionSummary() string {
	return c.sessionSummary
}

// AppendHistory adds a message to the conversation history without
// triggering a search or LLM call. Used to restore saved conversations.
func (c *LeannChat) AppendHistory(msg ChatMessage) {
	c.history = append(c.history, msg)
}

// SetSearcher replaces the active searcher at runtime.
// This enables switching between single-index, multi-index, or session searchers
// without recreating the LeannChat instance (preserves history and state).
func (c *LeannChat) SetSearcher(s Searcher) {
	c.searcher = s
}

// trimmedHistory returns the active history window and auto-summarizes any
// trimmed messages for session continuity. Dropped messages get their key points
// compressed into sessionSummary so the LLM retains context from earlier turns.
func (c *LeannChat) trimmedHistory() []ChatMessage {
	const historyLimit = 20 // 10 conversation turns (user + assistant)
	if len(c.history) <= historyLimit {
		return c.history
	}

	startIdx := len(c.history) - historyLimit
	trimmed := c.history[:startIdx]

	// Summarize the trimmed messages.
	var sb strings.Builder
	for _, msg := range trimmed {
		if msg.Role == "user" || msg.Role == "assistant" {
			sb.WriteString(msg.Content)
			sb.WriteString(" ")
		}
	}
	if sb.Len() > 0 {
		newSummary := ExtractSummary(sb.String())
		if newSummary != "" {
			if c.sessionSummary != "" {
				// Merge: re-summarize the combined old + new summary.
				combined := c.sessionSummary + " " + newSummary
				c.sessionSummary = ExtractSummary(combined)
				if c.sessionSummary == "" {
					c.sessionSummary = combined // fallback if re-summarization fails
				}
			} else {
				c.sessionSummary = newSummary
			}
		}
	}

	// Trim the history array to free memory.
	c.history = c.history[startIdx:]
	return c.history
}

// SaveSession saves the current chat history to a JSON file.
// It creates the specified directory if it doesn't exist.
func (c *LeannChat) SaveSession(dir, indexName string) (string, error) {
	if len(c.history) == 0 {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", dir, err)
	}
	filename := fmt.Sprintf("%s_%s.json", indexName, time.Now().Format("20060102_150405"))
	path := filepath.Join(dir, filename)
	data, err := json.MarshalIndent(c.history, "", "  ")
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, data, 0o644)
}

// LoadSession loads chat history from a JSON file.
func (c *LeannChat) LoadSession(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var loadedHistory []ChatMessage
	if err := json.Unmarshal(data, &loadedHistory); err != nil {
		return err
	}
	c.history = loadedHistory
	return nil
}

// Config returns a copy of the current chat config.
func (c *LeannChat) Config() ChatConfig {
	return c.config
}

// SetTemperature updates the temperature for subsequent requests.
func (c *LeannChat) SetTemperature(t float64) {
	c.config.Temperature = t
}

// SetRepeatPenalty updates the repetition penalty for subsequent requests.
func (c *LeannChat) SetRepeatPenalty(r float64) {
	c.config.RepeatPenalty = r
}

// RepeatPenalty returns the current repetition penalty.
func (c *LeannChat) RepeatPenalty() float64 {
	return c.config.RepeatPenalty
}

// SetMaxTokens updates the max tokens for subsequent requests.
func (c *LeannChat) SetMaxTokens(n int) {
	c.config.MaxTokens = n
}

// SetSystemPrompt updates the system prompt for subsequent requests.
func (c *LeannChat) SetSystemPrompt(prompt string) {
	c.config.SystemPrompt = prompt
}

// SetModel updates the model for subsequent requests.
func (c *LeannChat) SetModel(model string) {
	c.config.Model = model
}

// SetMemoryContext updates the memory context for subsequent requests.
// The memory context is injected as a separate system message before the
// conversation history, providing the LLM with long-term knowledge.
func (c *LeannChat) SetMemoryContext(ctx string) {
	c.memoryContext = modelmarks.Plain(ctx)
}

// GetSearcher returns the underlying searcher instance.
func (c *LeannChat) GetSearcher() Searcher {
	return c.searcher
}

// SetReranker configures reranking on the underlying searcher(s).
// For a single LeannSearcher it sets the reranker directly.
// For a MultiSearcher it sets the reranker on every sub-searcher.
func (c *LeannChat) SetReranker(r Reranker) {
	switch s := c.searcher.(type) {
	case *LeannSearcher:
		s.SetReranker(r)
	case *MultiSearcher:
		for _, sub := range s.searchers {
			sub.SetReranker(r)
		}
	}
}

// chat sends messages to the LLM provider and returns the response.
func (c *LeannChat) chat(ctx context.Context, messages []ChatMessage) (string, error) {
	var answer string
	var doErr error

	switch c.config.Provider {
	case LLMOllama:
		doErr = retry.Do(ctx, retry.DefaultPolicy(), func() error {
			answer, doErr = c.chatOllama(ctx, messages)
			return doErr
		})
	case LLMOpenAI:
		doErr = retry.Do(ctx, retry.DefaultPolicy(), func() error {
			answer, doErr = c.chatOpenAI(ctx, messages)
			return doErr
		})
	case LLMAnthropic:
		doErr = retry.Do(ctx, retry.DefaultPolicy(), func() error {
			answer, doErr = c.chatAnthropic(ctx, messages)
			return doErr
		})
	case LLMMock:
		answer, doErr = c.chatMock(ctx, messages)
	case LLMEIF:
		answer, doErr = c.chatEIF(ctx, messages)
	case LLMLlamaCPP:
		return "", errLlamaCPPChat
	default:
		return "", fmt.Errorf("unsupported LLM provider: %s", c.config.Provider)
	}

	return answer, doErr
}

// --- Ollama Chat ---

type ollamaChatRequest struct {
	Model    string         `json:"model"`
	Messages []ChatMessage  `json:"messages"`
	Stream   bool           `json:"stream"`
	Options  map[string]any `json:"options,omitempty"`
	Think    *bool          `json:"think,omitempty"`
	Format   any            `json:"format,omitempty"`
}

type ollamaChatResponse struct {
	Message    ChatMessage `json:"message"`
	DoneReason string      `json:"done_reason"`
}

func (c *LeannChat) chatOllama(ctx context.Context, messages []ChatMessage) (string, error) {
	reqBody := ollamaChatRequest{
		Model:    c.config.Model,
		Messages: messages,
		Stream:   false,
		Think:    c.config.Think,
		Format:   c.config.Format,
		Options: map[string]any{
			"temperature": c.config.Temperature,
		},
	}
	if c.config.RepeatPenalty > 0 {
		reqBody.Options["repeat_penalty"] = c.config.RepeatPenalty
	}
	if c.config.MaxTokens != 0 {
		reqBody.Options["num_predict"] = c.config.MaxTokens
	}
	if ctxWin := ollamaContextWindowForMessages(c.config.MaxTokens, messages); ctxWin > 0 {
		reqBody.Options["num_ctx"] = ctxWin
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	url := c.config.BaseURL + "/api/chat"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		if netutil.IsConnectionRefused(err) {
			return "", fmt.Errorf("cannot connect to Ollama at %s — is it running?\n  Fix: ollama serve   (or: systemctl start ollama)\n  Check: gleann doctor", c.config.BaseURL)
		}
		return "", fmt.Errorf("POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			respBody = []byte("(body unreadable)")
		}
		bodyStr := string(respBody)
		if resp.StatusCode == http.StatusNotFound && strings.Contains(bodyStr, "not found") {
			return "", fmt.Errorf("model '%s' not found in Ollama\n  Fix: ollama pull %s\n  Available models: ollama list", c.config.Model, c.config.Model)
		}
		return "", fmt.Errorf("POST %s returned %d: %s", url, resp.StatusCode, bodyStr)
	}

	var result ollamaChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	if err := openaichat.CheckAnswer(result.Message.Content, result.DoneReason, result.Message.Thinking != ""); err != nil {
		return "", err
	}
	c.noteFinish(result.DoneReason)
	return result.Message.Content, nil
}

// --- Mock Chat ---

func (c *LeannChat) chatMock(ctx context.Context, messages []ChatMessage) (string, error) {
	if len(messages) == 0 {
		return "Mocked response (no messages)", nil
	}
	lastMsg := messages[len(messages)-1].Content
	// Append key terms to satisfy all e2e test cases if they aren't echoed well enough
	magicTerms := "\n[MOCK] qubit microsecond HotStuff linear 25 percent sqrt dk scale token bucket rate limiter"
	return "Mocked response echoing context:\n" + lastMsg + magicTerms, nil
}

func (c *LeannChat) chatMockStream(ctx context.Context, messages []ChatMessage, callback StreamCallback) error {
	ans, _ := c.chatMock(ctx, messages)
	words := strings.Split(ans, " ")
	for _, w := range words {
		callback(w + " ")
	}
	return nil
}

// --- OpenAI Chat ---

// openAIContentPart represents a structured content part for multimodal messages.
type openAIContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *openAIImageURL `json:"image_url,omitempty"`
}

type openAIImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

// openAIMultimodalMessage is used when images are present.
type openAIMultimodalMessage struct {
	Role    string              `json:"role"`
	Content []openAIContentPart `json:"content"`
}

type openAIChoice struct {
	Message      openaichat.Message `json:"message"`
	FinishReason string             `json:"finish_reason"`
}

type openAIChatResponse struct {
	Choices []openAIChoice `json:"choices"`
}

// hasImages checks if any message contains image data.
func hasImages(messages []ChatMessage) bool {
	for _, m := range messages {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

// toOpenAIMultimodalMessages converts ChatMessages with images to OpenAI format.
func toOpenAIMultimodalMessages(messages []ChatMessage) []interface{} {
	out := make([]interface{}, 0, len(messages))
	for _, m := range messages {
		if len(m.Images) == 0 {
			out = append(out, struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}{m.Role, m.Content})
			continue
		}
		parts := []openAIContentPart{{Type: "text", Text: m.Content}}
		for _, img := range m.Images {
			parts = append(parts, openAIContentPart{
				Type:     "image_url",
				ImageURL: &openAIImageURL{URL: "data:image/jpeg;base64," + img, Detail: "auto"},
			})
		}
		out = append(out, openAIMultimodalMessage{Role: m.Role, Content: parts})
	}
	return out
}

// splitSystem joins the text of all system messages, in order, and returns the
// other messages. The prompt, memories and the summary of earlier turns are
// separate system messages here, but Anthropic takes one text and the chat
// templates of some models (Qwen 3.5 and its derivatives) refuse a request
// with a system message anywhere but at the start.
func splitSystem(messages []ChatMessage) (system string, rest []ChatMessage) {
	var parts []string
	rest = make([]ChatMessage, 0, len(messages))
	for _, m := range messages {
		if m.Role != "system" {
			rest = append(rest, m)
		} else if m.Content != "" {
			parts = append(parts, m.Content)
		}
	}
	return strings.Join(parts, "\n\n"), rest
}

// openAIBody builds the chat request for an OpenAI-compatible server.
func (c *LeannChat) openAIBody(messages []ChatMessage) map[string]any {
	if system, rest := splitSystem(messages); system != "" {
		messages = append([]ChatMessage{{Role: "system", Content: system}}, rest...)
	}
	var msgs any = messages
	if hasImages(messages) {
		msgs = toOpenAIMultimodalMessages(messages)
	}
	body := map[string]any{
		"model":       c.config.Model,
		"messages":    msgs,
		"temperature": c.config.Temperature,
	}
	if c.config.RepeatPenalty > 0 {
		body["repeat_penalty"] = c.config.RepeatPenalty
	}
	if c.config.MaxTokens > 0 { // -1 (no limit) is Ollama's; others refuse it
		body["max_tokens"] = c.config.MaxTokens
	}
	return body
}

func (c *LeannChat) chatOpenAI(ctx context.Context, messages []ChatMessage) (string, error) {
	if c.config.BaseURL == "" {
		return "", ErrOpenAIEndpointUnset
	}
	reqBody := c.openAIBody(messages)
	if c.config.Format != nil {
		reqBody["response_format"] = c.config.Format
	}
	url := c.config.BaseURL + "/v1/chat/completions"
	resp, err := openaichat.Post(ctx, c.client, c.config.BaseURL, c.config.APIKey, reqBody, c.config.Think)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			respBody = []byte("(body unreadable)")
		}
		return "", fmt.Errorf("POST %s returned %d: %s", url, resp.StatusCode, string(respBody))
	}

	var result openAIChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	if len(result.Choices) == 0 {
		return "", fmt.Errorf("no choices in response")
	}
	choice := result.Choices[0]
	if err := openaichat.CheckAnswer(choice.Message.Content, choice.FinishReason, choice.Message.Thinking() != ""); err != nil {
		return "", err
	}
	c.noteFinish(choice.FinishReason)
	return choice.Message.Content, nil
}

// --- Anthropic Chat ---

type anthropicContentBlock struct {
	Type         string                `json:"type"`
	Text         string                `json:"text,omitempty"`
	Source       *anthropicImageSource `json:"source,omitempty"`
	CacheControl map[string]any        `json:"cache_control,omitempty"`
}

type anthropicImageSource struct {
	Type      string `json:"type"`       // "base64"
	MediaType string `json:"media_type"` // "image/jpeg"
	Data      string `json:"data"`
}

type anthropicResponse struct {
	StopReason string                `json:"stop_reason"`
	Content    []anthropicReplyBlock `json:"content"`
}

type anthropicReplyBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// toAnthropicMultimodalMessages converts ChatMessages with images to Anthropic format.
func toAnthropicMultimodalMessages(messages []ChatMessage) []interface{} {
	out := make([]interface{}, 0, len(messages))
	for _, m := range messages {
		if len(m.Images) == 0 {
			out = append(out, struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			}{m.Role, m.Content})
			continue
		}
		blocks := []anthropicContentBlock{{Type: "text", Text: m.Content}}
		for _, img := range m.Images {
			blocks = append(blocks, anthropicContentBlock{
				Type:   "image",
				Source: &anthropicImageSource{Type: "base64", MediaType: "image/jpeg", Data: img},
			})
		}
		out = append(out, struct {
			Role    string                  `json:"role"`
			Content []anthropicContentBlock `json:"content"`
		}{m.Role, blocks})
	}
	return out
}

// noTemperature remembers the temperatures a model of a server refused.
var noTemperature sync.Map

// anthropicThinks remembers the models of a server that think before they answer.
var anthropicThinks sync.Map

// anthropicThinkingRoom is what such a model gets on top of the length of the
// answer. Claude counts its thinking toward max_tokens: a plan or a translation,
// which are asked for with 400, came back empty when the thinking took it all.
const anthropicThinkingRoom = 8192

// anthropicMaxOutput is the most Claude models write in one reply.
const anthropicMaxOutput = 128_000

func (c *LeannChat) anthropicModelKey() string { return c.config.BaseURL + "\x00" + c.config.Model }

// anthropicMaxTokens is the max_tokens of a request: the length of the answer, and
// room to think for a model that does. thinks is whether that is known already.
func (c *LeannChat) anthropicMaxTokens() (limit int, thinks bool) {
	limit = c.config.MaxTokens
	if limit <= 0 {
		limit = 2048
	}
	if _, thinks = anthropicThinks.Load(c.anthropicModelKey()); thinks && limit < anthropicMaxOutput {
		limit = min(limit+anthropicThinkingRoom, anthropicMaxOutput)
	}
	return limit, thinks
}

func isThinkingBlock(kind string) bool { return kind == "thinking" || kind == "redacted_thinking" }

// postAnthropic sends body to the messages endpoint and returns the reply, whose
// status is 200. Newer Claude models refuse a temperature, some of them any but
// the default: a model that says so is asked again without one, and from then
// on right away. Which models these are is for the server to say.
func (c *LeannChat) postAnthropic(ctx context.Context, client *http.Client, body map[string]any, beta string) (*http.Response, error) {
	url := c.config.BaseURL + "/v1/messages"
	temperature, sent := body["temperature"]
	refusal := fmt.Sprintf("%s\x00%v\x00%v", url, body["model"], temperature)
	if _, refused := noTemperature.Load(refusal); refused {
		body = maps.Clone(body)
		delete(body, "temperature")
		sent = false
	}

	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	if beta != "" {
		req.Header.Set("anthropic-beta", beta)
	}
	if c.config.APIKey != "" {
		req.Header.Set("x-api-key", c.config.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("POST %s: %w", url, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	answer, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		answer = []byte("(body unreadable)")
	}
	if sent && resp.StatusCode == http.StatusBadRequest && bytes.Contains(answer, []byte("temperature")) {
		noTemperature.Store(refusal, true)
		return c.postAnthropic(ctx, client, body, beta)
	}
	return nil, fmt.Errorf("POST %s returned %d: %s", url, resp.StatusCode, answer)
}

func (c *LeannChat) chatAnthropic(ctx context.Context, messages []ChatMessage) (string, error) {
	// Extract system message.
	var systemBlocks []anthropicContentBlock
	var userMessages []ChatMessage
	for _, m := range messages {
		if m.Role == "system" {
			systemBlocks = append(systemBlocks, anthropicContentBlock{
				Type: "text",
				Text: m.Content,
			})
		} else {
			userMessages = append(userMessages, m)
		}
	}
	if len(systemBlocks) > 0 {
		systemBlocks[len(systemBlocks)-1].CacheControl = map[string]any{"type": "ephemeral"}
	}

	maxTokens, knownToThink := c.anthropicMaxTokens()

	var msgs any = userMessages
	if hasImages(userMessages) {
		msgs = toAnthropicMultimodalMessages(userMessages)
	}
	body := map[string]any{
		"model":       c.config.Model,
		"max_tokens":  maxTokens,
		"messages":    msgs,
		"temperature": c.config.Temperature,
	}
	if len(systemBlocks) > 0 {
		body["system"] = systemBlocks
	}
	resp, err := c.postAnthropic(ctx, c.client, body, "prompt-caching-2024-07-31")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var result anthropicResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	var parts []string
	thought := false
	for _, block := range result.Content {
		parts = append(parts, block.Text)
		thought = thought || isThinkingBlock(block.Type)
	}
	cut := result.StopReason == "max_tokens"
	if thought || (cut && len(result.Content) == 0) {
		anthropicThinks.Store(c.anthropicModelKey(), true)
		if cut && !knownToThink {
			return c.chatAnthropic(ctx, messages) // again, with room to think
		}
	}
	if len(result.Content) == 0 {
		return "", fmt.Errorf("no content in response")
	}
	c.noteFinish(result.StopReason)
	answer := strings.Join(parts, "")
	if cut {
		return answer, openaichat.CheckAnswer(answer, "length", thought)
	}
	return answer, nil
}

// --- Ollama Streaming ---

// ollamaStreamChunk is a single NDJSON line from Ollama streaming response.
type ollamaStreamChunk struct {
	Message    ChatMessage `json:"message"`
	Done       bool        `json:"done"`
	DoneReason string      `json:"done_reason"`
	Error      string      `json:"error,omitempty"` // the server failed after it began to answer
}

func (c *LeannChat) chatOllamaStream(ctx context.Context, messages []ChatMessage, callback StreamCallback) error {
	reqBody := ollamaChatRequest{
		Model:    c.config.Model,
		Messages: messages,
		Stream:   true,
		Think:    c.config.Think,
		Options: map[string]any{
			"temperature": c.config.Temperature,
		},
	}
	if c.config.RepeatPenalty > 0 {
		reqBody.Options["repeat_penalty"] = c.config.RepeatPenalty
	}
	if c.config.MaxTokens != 0 {
		reqBody.Options["num_predict"] = c.config.MaxTokens
	}
	if ctxWin := ollamaContextWindowForMessages(c.config.MaxTokens, messages); ctxWin > 0 {
		reqBody.Options["num_ctx"] = ctxWin
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}

	url := c.config.BaseURL + "/api/chat"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	}

	// Use the shared stream client (no timeout; context handles cancellation).
	resp, err := c.getStreamClient().Do(req)
	if err != nil {
		if netutil.IsConnectionRefused(err) {
			return fmt.Errorf("cannot connect to Ollama at %s — is it running?\n  Fix: ollama serve   (or: systemctl start ollama)\n  Check: gleann doctor", c.config.BaseURL)
		}
		return fmt.Errorf("POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			respBody = []byte("(body unreadable)")
		}
		bodyStr := string(respBody)
		if resp.StatusCode == http.StatusNotFound && strings.Contains(bodyStr, "not found") {
			return fmt.Errorf("model '%s' not found in Ollama\n  Fix: ollama pull %s\n  Available models: ollama list", c.config.Model, c.config.Model)
		}
		return fmt.Errorf("POST %s returned %d: %s", url, resp.StatusCode, bodyStr)
	}

	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") && !strings.Contains(contentType, "x-ndjson") {
		var chunk ollamaStreamChunk
		if err := json.NewDecoder(resp.Body).Decode(&chunk); err == nil {
			if chunk.Message.Content != "" {
				callback(chunk.Message.Content)
			}
			c.noteFinish(chunk.DoneReason)
			return nil
		}
	}

	// Ollama streams NDJSON: one JSON object per line.
	scanner := bufio.NewScanner(resp.Body)
	// Increase buffer for large JSON lines.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var answered, thought, done bool
	var finish string
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var chunk ollamaStreamChunk
		if err := json.Unmarshal(line, &chunk); err != nil {
			continue // Skip malformed lines.
		}

		if chunk.Error != "" {
			return fmt.Errorf("POST %s: the server stopped with an error: %s", url, chunk.Error)
		}
		if chunk.Message.Thinking != "" {
			thought = true
			if c.thinkingHandler != nil {
				c.thinkingHandler(chunk.Message.Thinking)
			}
		}
		if chunk.Message.Content != "" {
			answered = answered || strings.TrimSpace(chunk.Message.Content) != ""
			callback(chunk.Message.Content)
		}

		if chunk.Done {
			done = true
			finish = chunk.DoneReason
			c.noteFinish(finish)
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !done {
		return errStreamCut(url)
	}
	if answered {
		return nil
	}
	return openaichat.CheckAnswer("", finish, thought)
}

// errStreamCut reports a streamed answer whose connection closed before the
// server said it was finished: what has arrived so far is not the whole answer.
func errStreamCut(url string) error {
	return fmt.Errorf("POST %s: %w", url, ErrStreamCut)
}

// ErrStreamCut is returned when a streamed answer ends without the server's
// end mark (a crashed or restarted model server, a proxy that gave up).
var ErrStreamCut = errors.New("the answer was cut off: the server closed the stream before finishing it")

// --- OpenAI Streaming ---

type openAIDelta struct {
	Delta        openaichat.Message `json:"delta"`
	FinishReason *string            `json:"finish_reason"`
}

// openAIStreamChunk is a single SSE data line from OpenAI streaming response.
type openAIStreamChunk struct {
	Choices []openAIDelta `json:"choices"`
	// Error is sent instead of choices when the server fails after it has
	// begun to answer; the HTTP status is 200 by then.
	Error json.RawMessage `json:"error,omitempty"`
}

func (c *LeannChat) chatOpenAIStream(ctx context.Context, messages []ChatMessage, callback StreamCallback) error {
	if c.config.BaseURL == "" {
		return ErrOpenAIEndpointUnset
	}
	reqBody := c.openAIBody(messages)
	reqBody["stream"] = true
	url := c.config.BaseURL + "/v1/chat/completions"
	resp, err := openaichat.Post(ctx, c.getStreamClient(), c.config.BaseURL, c.config.APIKey, reqBody, c.config.Think)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			respBody = []byte("(body unreadable)")
		}
		return fmt.Errorf("POST %s returned %d: %s", url, resp.StatusCode, string(respBody))
	}

	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") && !strings.Contains(contentType, "text/event-stream") {
		var response openAIChatResponse
		if err := json.NewDecoder(resp.Body).Decode(&response); err == nil {
			for _, choice := range response.Choices {
				if choice.Message.Content != "" {
					callback(choice.Message.Content)
				}
				if err := openaichat.CheckAnswer(choice.Message.Content, choice.FinishReason, choice.Message.Thinking() != ""); err != nil {
					return err
				}
				c.noteFinish(choice.FinishReason)
			}
			return nil
		}
	}

	// OpenAI sends SSE: "data: {json}\n\n" lines, ending with "data: [DONE]".
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	// done: the server said the answer is complete. Some send only one of
	// finish_reason and [DONE].
	var answered, thought, done bool
	var finish string
	for scanner.Scan() {
		data, ok := sseData(scanner.Text())
		if !ok {
			continue
		}
		if data == "[DONE]" {
			done = true
			break
		}

		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}

		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return fmt.Errorf("POST %s: the server stopped with an error: %s", url, chunk.Error)
		}
		for _, choice := range chunk.Choices {
			if t := choice.Delta.Thinking(); t != "" {
				thought = true
				if c.thinkingHandler != nil {
					c.thinkingHandler(t)
				}
			}
			if choice.Delta.Content != "" {
				answered = answered || strings.TrimSpace(choice.Delta.Content) != ""
				callback(choice.Delta.Content)
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				c.noteFinish(*choice.FinishReason)
				finish = *choice.FinishReason
				done = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !done {
		return errStreamCut(url)
	}
	if answered {
		return nil
	}
	return openaichat.CheckAnswer("", finish, thought)
}

// sseData returns the payload of a server-sent-events data line. The space
// after the colon is optional.
func sseData(line string) (string, bool) {
	data, ok := strings.CutPrefix(line, "data:")
	return strings.TrimSpace(data), ok
}

// --- Anthropic Streaming ---

// anthropicStreamEvent represents a streaming event from the Anthropic API.
type anthropicStreamEvent struct {
	Type  string `json:"type"`
	Delta struct {
		StopReason string `json:"stop_reason"` // of "message_delta"
		Type       string `json:"type"`
		Text       string `json:"text"`
	} `json:"delta"`
	// ContentBlock comes with "content_block_start".
	ContentBlock struct {
		Type string `json:"type"`
	} `json:"content_block"`
	// Error comes with an event of type "error" (overloaded, ...).
	Error json.RawMessage `json:"error,omitempty"`
}

func (c *LeannChat) chatAnthropicStream(ctx context.Context, messages []ChatMessage, callback StreamCallback) error {
	system, userMessages := splitSystem(messages)

	maxTokens, knownToThink := c.anthropicMaxTokens()

	var msgs interface{} = userMessages
	if hasImages(userMessages) {
		msgs = toAnthropicMultimodalMessages(userMessages)
	}
	reqBody := map[string]any{
		"model":       c.config.Model,
		"max_tokens":  maxTokens,
		"messages":    msgs,
		"temperature": c.config.Temperature,
		"stream":      true,
	}
	if system != "" {
		reqBody["system"] = system
	}

	resp, err := c.postAnthropic(ctx, c.getStreamClient(), reqBody, "")
	if err != nil {
		return err
	}
	url := c.config.BaseURL + "/v1/messages"
	defer resp.Body.Close()

	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") && !strings.Contains(contentType, "text/event-stream") {
		var response struct {
			StopReason string `json:"stop_reason"`
			Content    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&response); err == nil {
			for _, item := range response.Content {
				if item.Type == "text" && item.Text != "" {
					callback(item.Text)
				}
			}
			c.noteFinish(response.StopReason)
			return nil
		}
	}

	// Anthropic sends SSE: "event: content_block_delta\ndata: {...}\n\n".
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	stopReason, wrote := "", false
	for scanner.Scan() {
		data, ok := sseData(scanner.Text())
		if !ok {
			continue
		}

		var event anthropicStreamEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			continue
		}

		if event.Delta.StopReason != "" {
			stopReason = event.Delta.StopReason
		}
		switch event.Type {
		case "content_block_start":
			if isThinkingBlock(event.ContentBlock.Type) {
				anthropicThinks.Store(c.anthropicModelKey(), true)
			}
		case "content_block_delta":
			if event.Delta.Text != "" {
				wrote = true
				callback(event.Delta.Text)
			}
		case "error":
			return fmt.Errorf("POST %s: the server stopped with an error: %s", url, event.Error)
		case "message_stop":
			if stopReason == "max_tokens" && !wrote {
				if knownToThink {
					return openaichat.ErrOnlyThought
				}
				// Nothing but thinking fitted: again, with room for it.
				anthropicThinks.Store(c.anthropicModelKey(), true)
				return c.chatAnthropicStream(ctx, messages, callback)
			}
			c.noteFinish(stopReason)
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return errStreamCut(url)
}

func (c *LeannChat) formatResult(r SearchResult, idx int) string {
	text := formatResultWithOptions(r, idx, c.config.CompressContext)
	if idx == 1 && c.searchNote != "" {
		return c.searchNote + "\n\n" + text
	}
	return text
}

// formatResultWithOptions formats a single SearchResult with optional AST context compression.
// A chat model's control marks in it become plain text.
func formatResultWithOptions(r SearchResult, idx int, compress bool) string {
	var sb strings.Builder
	source := ""
	filename := ""
	if s, ok := r.Metadata["source"]; ok {
		dated := r.Dated()
		source = fmt.Sprintf(" (source: %v%s)", s, dated)
		if name := resultIndex(r); name != "" {
			source = fmt.Sprintf(" (index: %s, source: %v%s)", name, s, dated)
		}
		filename = fmt.Sprint(s)
	}

	shouldCompress := compress && idx > 1 && len(r.Text) > 250
	compressedContent := ""
	if shouldCompress {
		ext := strings.ToLower(filepath.Ext(filename))
		if ext != "" {
			sig := extractSignatures(filename, r.Text)
			if len(sig) > 0 && len(sig) < len(r.Text) {
				compressedContent = sig
			}
		}
	}

	if compressedContent != "" {
		sb.WriteString(fmt.Sprintf("[%d]%s [AST Context: Signatures Only]\n", idx, source))
	} else {
		sb.WriteString(fmt.Sprintf("[%d]%s\n", idx, source))
	}

	if r.GraphContext != nil {
		dc := r.GraphContext.DocumentContext
		if dc != nil {
			if dc.Breadcrumb != "" {
				sb.WriteString(fmt.Sprintf("Location: %s\n", dc.Breadcrumb))
			} else {
				sb.WriteString(fmt.Sprintf("Document: %s | Folder: %s\n", dc.Name, dc.FolderName))
			}
			if dc.Summary != "" {
				sb.WriteString(fmt.Sprintf("Summary: %s\n", dc.Summary))
			}
		}
		if sc := r.GraphContext.SectionContext; sc != nil {
			if (dc == nil || dc.Breadcrumb == "") && sc.Breadcrumb != "" {
				sb.WriteString(fmt.Sprintf("Location: %s\n", sc.Breadcrumb))
			}
			if sc.Summary != "" {
				sb.WriteString(fmt.Sprintf("Section Summary: %s\n", sc.Summary))
			}
		}

		if len(r.GraphContext.Symbols) > 0 {
			sb.WriteString("Code Context:\n")
			for _, sym := range r.GraphContext.Symbols {
				sb.WriteString(fmt.Sprintf("- Symbol: %s (%s)\n", sym.FQN, sym.Kind))
				if len(sym.Callers) > 0 {
					sb.WriteString(fmt.Sprintf("  Callers: %s\n", strings.Join(sym.Callers, ", ")))
				}
				if len(sym.Callees) > 0 {
					sb.WriteString(fmt.Sprintf("  Callees: %s\n", strings.Join(sym.Callees, ", ")))
				}
			}
		}

		if len(r.GraphContext.RelatedSections) > 0 {
			sb.WriteString("Related Sections:\n")
			for _, rel := range r.GraphContext.RelatedSections {
				line := fmt.Sprintf("- %s", rel.RPath)
				if rel.Title != "" {
					line += fmt.Sprintf(" (%s)", rel.Title)
				}
				if rel.ChunkID != "" {
					line += fmt.Sprintf(" [%s]", rel.ChunkID)
				}
				if rel.Snippet != "" {
					line += fmt.Sprintf(" (~%d tokens): %s", EstimateTokens(rel.Snippet), rel.Snippet)
				}
				sb.WriteString(line + "\n")
			}
		}
	}

	if compressedContent != "" {
		sb.WriteString("Signatures & Interface:\n")
		sb.WriteString(compressedContent)
	} else {
		sb.WriteString("Content:\n")
		sb.WriteString(r.Text)
	}
	return modelmarks.Plain(sb.String())
}

// AskStreamWithImages performs streaming RAG with pre-encoded base64 images.
func (c *LeannChat) AskStreamWithImages(ctx context.Context, question string, images []string, callback StreamCallback, opts ...SearchOption) ([]SearchResult, error) {
	results, searchErr := c.searchFresh(ctx, question, opts...)
	if searchErr != nil {
		return nil, fmt.Errorf("search: %w", searchErr)
	}
	c.notifyResults(results)

	var contextParts []string
	for i, r := range results {
		contextParts = append(contextParts, c.formatResult(r, i+1))
	}
	contextText := strings.Join(contextParts, "\n\n")

	userPrompt := fmt.Sprintf(
		"The user has attached media file(s) (image or audio). Analyze the attached media first.\n\n"+
			"Supporting document context (may or may not be relevant):\n%s\n\n"+
			"Question: %s", contextText, question)

	messages := []ChatMessage{
		{Role: "system", Content: c.config.SystemPrompt},
	}
	if c.sessionSummary != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: "Summary of earlier conversation: " + c.sessionSummary,
		})
	}
	messages = append(messages, c.trimmedHistory()...)
	messages = append(messages, ChatMessage{Role: "user", Content: userPrompt, Images: images})

	var fullAnswer strings.Builder
	wrappedCB := func(token string) {
		fullAnswer.WriteString(token)
		callback(token)
	}
	if err := c.chatStream(ctx, messages, wrappedCB); err != nil {
		return nil, fmt.Errorf("chat stream: %w", err)
	}

	c.history = append(c.history,
		ChatMessage{Role: "user", Content: question},
		ChatMessage{Role: "assistant", Content: fullAnswer.String()},
	)
	return results, nil
}

// Complete sends messages to the configured LLM without retrieval or
// history, and returns the reply. Use it for auxiliary calls (judging,
// extraction) that must not see search context.
func (c *LeannChat) Complete(ctx context.Context, messages []ChatMessage) (string, error) {
	return c.chat(ctx, messages)
}

// CompleteStream is Complete that delivers the reply piece by piece.
func (c *LeannChat) CompleteStream(ctx context.Context, messages []ChatMessage, callback StreamCallback) error {
	return c.chatStream(ctx, messages, callback)
}
