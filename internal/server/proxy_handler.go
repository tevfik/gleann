package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/internal/modelmarks"
	"github.com/tevfik/gleann/internal/retrieval"
	"github.com/tevfik/gleann/internal/textlang"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ---------------------------------------------------------------------------
// OpenAI-compatible types
// ---------------------------------------------------------------------------

type oaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// UnmarshalJSON reads a message whose content is a string or a list of parts.
// The text parts are joined; any other part is refused, because this mode
// sends text only and would drop it.
func (m *oaiMessage) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return errors.New("a message is null")
	}
	var raw struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*m = oaiMessage{Role: raw.Role}
	if len(raw.Content) == 0 || raw.Content[0] != '[' {
		if len(raw.Content) == 0 {
			return nil
		}
		return json.Unmarshal(raw.Content, &m.Content)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw.Content, &parts); err != nil {
		return err
	}
	var texts []string
	for _, p := range parts {
		if p.Type != "text" {
			return fmt.Errorf("content part of type %q is not supported (only text is; proxy_mode passthrough forwards every part)", p.Type)
		}
		texts = append(texts, p.Text)
	}
	m.Content = strings.Join(texts, "\n")
	return nil
}

type oaiChatRequest struct {
	Model    string       `json:"model"`
	Messages []oaiMessage `json:"messages"`
	Stream   bool         `json:"stream"`
	// Optional passthrough fields (forwarded to real LLM).
	Temperature *float64 `json:"temperature,omitempty"`
	MaxTokens   *int     `json:"max_tokens,omitempty"`
}

type oaiChoice struct {
	Index        int        `json:"index"`
	Message      oaiMessage `json:"message"`
	FinishReason string     `json:"finish_reason"`
}

type oaiChatResponse struct {
	ID      string      `json:"id"`
	Object  string      `json:"object"`
	Created int64       `json:"created"`
	Model   string      `json:"model"`
	Choices []oaiChoice `json:"choices"`
}

type oaiDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}

type oaiStreamChoice struct {
	Index        int      `json:"index"`
	Delta        oaiDelta `json:"delta"`
	FinishReason *string  `json:"finish_reason"`
}

type oaiChunk struct {
	ID      string            `json:"id"`
	Object  string            `json:"object"`
	Created int64             `json:"created"`
	Model   string            `json:"model"`
	Choices []oaiStreamChoice `json:"choices"`
}

type oaiModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
	// Description says what choosing the model does. It is an extension: OpenAI
	// clients ignore unknown fields, and UIs that show it make the bare
	// "gleann/" entry understandable.
	Description string `json:"description,omitempty"`
}

// passthroughModelDescription describes the "gleann/" model entry.
const passthroughModelDescription = "Pass-through to the configured LLM with no index retrieval (no RAG). Use gleann/<index> to answer from an index."

type oaiModelList struct {
	Object string     `json:"object"`
	Data   []oaiModel `json:"data"`
}

// ---------------------------------------------------------------------------
// GET /v1/models
// ---------------------------------------------------------------------------

// handleListModels returns all gleann indexes as OpenAI model objects.
// Each index is exposed as "gleann/<name>". A special "gleann/" entry
// represents pure-LLM mode (no RAG).
func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	indexes, _ := gleann.ListIndexes(s.cfg().IndexDir)

	now := time.Now().Unix()
	models := []oaiModel{
		// Pure-LLM entry (no index). The id stays "gleann/" (the empty index
		// name) because clients already send it, and a reserved word such as
		// "gleann/passthrough" would shadow an index of that name.
		{ID: "gleann/", Object: "model", Created: now, OwnedBy: "gleann", Description: passthroughModelDescription},
	}
	seenTags := make(map[string]bool)
	for _, idx := range indexes {
		// Governance: only expose public (MCP exposed) indexes to AI agents
		if !s.isIndexAccessibleMeta(&idx) {
			continue
		}
		models = append(models, oaiModel{
			ID:          "gleann/" + idx.Name,
			Object:      "model",
			Created:     now,
			OwnedBy:     "gleann",
			Description: "Answers grounded in the " + idx.Name + " index (RAG).",
		})
		for _, tag := range idx.Tags {
			cleanTag := strings.TrimPrefix(tag, "@")
			if cleanTag != "" && !seenTags[cleanTag] {
				seenTags[cleanTag] = true
				models = append(models, oaiModel{
					ID:      "gleann/@" + cleanTag,
					Object:  "model",
					Created: now,
					OwnedBy: "gleann",
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, oaiModelList{Object: "list", Data: models})
}

// ---------------------------------------------------------------------------
// POST /v1/chat/completions
// ---------------------------------------------------------------------------

// checkProxyModelAccess refuses (before anything is loaded) a model that
// names an index the client may not use: GLEANN_TAGS and the client target
// apply as on the index routes, and under a restriction a missing index looks
// like a forbidden one. An @tag reference is not checked here; it expands only
// to the indexes the restriction allows (expandProxyIndexNames).
func (s *Server) checkProxyModelAccess(r *http.Request, indexNames []string) error {
	// X-Gleann-Index selects the model on the pass-through path, so only an
	// explicit X-Gleann-Target (or ?target=) pins the client here.
	pin := clientpin.ExplicitTarget(r)
	for _, n := range indexNames {
		if err := pin.Check(n); err != nil {
			return err
		}
		if strings.HasPrefix(n, "@") {
			continue
		}
		if err := s.checkIndexTags(n); err != nil {
			return err
		}
	}
	return nil
}

// handleChatCompletions is the OpenAI-compatible RAG proxy endpoint.
// It accepts standard chat completion requests, performs RAG retrieval
// based on the model name prefix, injects context, and streams or
// returns the LLM response in OpenAI format.
func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if s.proxyPassthrough() {
		s.passthroughChatCompletions(w, r)
		return
	}
	if refuseUpstreamHeaderInDefaultMode(w, r) {
		return
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxPassthroughBody)
	}
	var req oaiChatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, http.StatusBadRequest, "messages array is required")
		return
	}

	// Parse index names from model field.
	indexNames := parseIndexFromModel(req.Model)
	for _, n := range indexNames {
		if strings.HasPrefix(n, "@") {
			continue // tag reference, resolved against index metadata
		}
		if err := gleann.ValidateName(n); err != nil {
			writeError(w, http.StatusBadRequest, "invalid index name in model: "+err.Error())
			return
		}
	}

	if err := s.checkProxyModelAccess(r, indexNames); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	// Per-request RAG option overrides from headers.
	var searchOpts []gleann.SearchOption
	if v := r.Header.Get("X-Gleann-Top-K"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			searchOpts = append(searchOpts, gleann.WithTopK(n))
		}
	} else if s.cfg().SearchConfig.TopK > 0 {
		searchOpts = append(searchOpts, gleann.WithTopK(s.cfg().SearchConfig.TopK))
	}
	if v := r.Header.Get("X-Gleann-Min-Score"); v != "" {
		if f, err := strconv.ParseFloat(v, 32); err == nil {
			searchOpts = append(searchOpts, gleann.WithMinScore(float32(f)))
		}
	}
	if o, ok := hybridAlphaOption(r); ok {
		searchOpts = append(searchOpts, o)
	}

	// Build LLM chat config from server config.
	chatCfg := s.proxyLLMConfig()
	if req.Temperature != nil {
		chatCfg.Temperature = *req.Temperature
	}
	if req.MaxTokens != nil {
		chatCfg.MaxTokens = *req.MaxTokens
	}

	// Build messages with RAG context injected.
	messages, err := s.buildProxyMessages(r.Context(), req.Messages, indexNames, searchOpts)
	if err != nil {
		writeError(w, retrievalStatus(err), "RAG retrieval failed: "+err.Error())
		return
	}

	// The conversation goes to the LLM as the client sent it. Asking through
	// the chat's history would keep only its last 20 messages, which drops the
	// context and the client's own system prompt, and would ask to answer from
	// a context even when there is none.
	gcMessages := make([]gleann.ChatMessage, 0, len(messages)+1)
	if s.cfg().SystemPrompt != "" { // a prompt the operator chose, not the default
		gcMessages = append(gcMessages, gleann.ChatMessage{Role: "system", Content: chatCfg.SystemPrompt})
	}
	for _, m := range messages {
		gcMessages = append(gcMessages, gleann.ChatMessage{Role: m.Role, Content: m.Content})
	}

	reqID := fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano())
	now := time.Now().Unix()

	if req.Stream {
		s.streamChatCompletions(w, r, chatCfg, gcMessages, req.Model, reqID, now)
		return
	}
	s.syncChatCompletions(w, r, chatCfg, gcMessages, req.Model, reqID, now)
}

// ---------------------------------------------------------------------------
// Sync (non-streaming) response
// ---------------------------------------------------------------------------

func (s *Server) syncChatCompletions(
	w http.ResponseWriter, r *http.Request,
	chatCfg gleann.ChatConfig, messages []gleann.ChatMessage,
	model, reqID string, created int64,
) {
	chat := gleann.NewChat(gleann.NullSearcher{}, chatCfg)
	finish := "stop" // unless the LLM server says otherwise
	chat.SetFinishHandler(func(reason string) { finish = reason })
	answer, err := chat.Complete(r.Context(), messages)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "LLM error: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, oaiChatResponse{
		ID:      reqID,
		Object:  "chat.completion",
		Created: created,
		Model:   model,
		Choices: []oaiChoice{{
			Index:        0,
			Message:      oaiMessage{Role: "assistant", Content: answer},
			FinishReason: finish,
		}},
	})
}

// ---------------------------------------------------------------------------
// Streaming response (SSE)
// ---------------------------------------------------------------------------

func (s *Server) streamChatCompletions(
	w http.ResponseWriter, r *http.Request,
	chatCfg gleann.ChatConfig, messages []gleann.ChatMessage,
	model, reqID string, created int64,
) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	sendChunk := func(content string, finishReason *string) {
		chunk := oaiChunk{
			ID:      reqID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []oaiStreamChoice{{
				Index:        0,
				Delta:        oaiDelta{Content: content},
				FinishReason: finishReason,
			}},
		}
		data, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	// The answer starts with the first token (or thought), so that a request
	// the LLM server refuses still gets an error status.
	started := false
	start := func() {
		if started {
			return
		}
		started = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		data, _ := json.Marshal(oaiChunk{
			ID:      reqID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []oaiStreamChoice{{
				Index: 0,
				Delta: oaiDelta{Role: "assistant"},
			}},
		})
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	// Stream tokens.
	chat := gleann.NewChat(gleann.NullSearcher{}, chatCfg)
	finish := "stop" // unless the LLM server says otherwise
	chat.SetFinishHandler(func(reason string) { finish = reason })
	chat.SetThinkingHandler(func(string) { start() })
	err := chat.CompleteStream(r.Context(), messages, func(token string) {
		start()
		sendChunk(token, nil)
	})
	if err != nil {
		if !started {
			writeError(w, http.StatusInternalServerError, "LLM error: "+err.Error())
			return
		}
		// As OpenAI does: an error object, and no finish reason or [DONE],
		// which would mark the answer as complete.
		data, _ := json.Marshal(map[string]any{"error": map[string]string{"message": "LLM error: " + err.Error(), "type": "server_error"}})
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
		return
	}
	start()
	sendChunk("", &finish)

	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// parseIndexFromModel extracts index names from model strings like:
//
//	"gleann/my-docs"  → ["my-docs"]
//	"gleann/a,b"      → ["a","b"]
//	"gleann/"         → nil  (pure LLM)
//	"gpt-4o"          → nil  (pass-through, no prefix)
func parseIndexFromModel(model string) []string {
	const prefix = "gleann/"
	if !strings.HasPrefix(model, prefix) {
		return nil
	}
	rest := strings.TrimPrefix(model, prefix)
	if rest == "" {
		return nil
	}
	parts := strings.Split(rest, ",")
	var names []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			names = append(names, p)
		}
	}
	return names
}

// expandProxyIndexNames expands any @tag references into public indexes that contain the tag.
func (s *Server) expandProxyIndexNames(rawNames []string) ([]string, error) {
	var expanded []string
	seen := make(map[string]bool)

	for _, name := range rawNames {
		if strings.HasPrefix(name, "@") {
			tag := strings.TrimPrefix(name, "@")
			allIndexes, err := gleann.ListIndexes(s.cfg().IndexDir)
			if err != nil {
				return nil, err
			}
			found := false
			for _, idx := range allIndexes {
				if s.isIndexAccessibleMeta(&idx) && idx.HasTag(tag) {
					found = true
					if !seen[idx.Name] {
						seen[idx.Name] = true
						expanded = append(expanded, idx.Name)
					}
				}
			}
			if !found {
				return nil, fmt.Errorf("no public index found with tag %q", name)
			}
		} else {
			if !seen[name] {
				seen[name] = true
				expanded = append(expanded, name)
			}
		}
	}
	return expanded, nil
}

// buildProxyMessages performs RAG retrieval (if indexNames non-empty) and
// injects context into the message list as a leading system message.
func (s *Server) buildProxyMessages(
	ctx context.Context,
	messages []oaiMessage,
	indexNames []string,
	searchOpts []gleann.SearchOption,
) ([]oaiMessage, error) {
	if len(indexNames) == 0 {
		return messages, nil
	}
	var earlier []string
	for _, m := range messages {
		if m.Role == "user" {
			earlier = append(earlier, m.Content)
		}
	}
	earlier = earlier[:max(0, len(earlier)-1)]
	searchOpts = append(searchOpts, s.proxyTranslation(s.proxyLLMConfig())...)
	contextBlock, _, err := s.retrieveProxyContext(ctx, lastUserContent(messages), earlier, indexNames, searchOpts)
	if err != nil {
		return nil, err
	}
	if contextBlock == "" {
		return messages, nil
	}
	systemMsg := oaiMessage{
		Role: "system",
		Content: "You are a helpful assistant. Use the following context to answer the user's question. " +
			"Answer in " + textlang.AnswerLanguage(retrievalQuery(lastUserContent(messages))) + ", unless told otherwise.\n\n" +
			"Context:\n" + contextBlock,
	}

	// Prepend context system message; keep any existing system messages after it.
	return append([]oaiMessage{systemMsg}, messages...), nil
}

// proxyTranslation has cc, the LLM that answers the request, translate a question
// in another language than the index for the search; none when that is off.
func (s *Server) proxyTranslation(cc gleann.ChatConfig) []gleann.SearchOption {
	if !s.cfg().TranslatesQuestions() {
		return nil
	}
	return []gleann.SearchOption{gleann.WithQueryTranslator(s.expanderFor(gleann.ChatConfig{
		Provider: cc.Provider, Model: cc.Model, BaseURL: cc.BaseURL, APIKey: cc.APIKey,
	}))}
}

// proxySource is the shared source entry written to X-Gleann-Sources.
type proxySource = retrieval.Source

// hybridAlphaOption reads X-Gleann-Hybrid-Alpha: the weight of the vector leg against the lexical (BM25) leg, a
// number in [0, 1]; 0 searches lexically only (no query embedding), 1 by vectors only. Like the other
// X-Gleann-* search headers, a value that is not a number in that range is ignored (the configured weight stays).
func hybridAlphaOption(r *http.Request) (gleann.SearchOption, bool) {
	v := strings.TrimSpace(r.Header.Get("X-Gleann-Hybrid-Alpha"))
	if v == "" {
		return nil, false
	}
	f, err := strconv.ParseFloat(v, 32)
	if err != nil || math.IsNaN(f) || f < 0 || f > 1 {
		return nil, false
	}
	return gleann.WithHybridAlpha(float32(f)), true
}

// proxyAlpha is the vector/BM25 weight of a search with searchOpts over base (the server's search settings).
func proxyAlpha(base gleann.SearchConfig, searchOpts []gleann.SearchOption) float32 {
	for _, o := range searchOpts {
		o(&base)
	}
	return base.HybridAlpha
}

// proxyTopK is the number of passages searchOpts ask for (the searcher's default 10 when they set none).
func proxyTopK(searchOpts []gleann.SearchOption) int {
	var c gleann.SearchConfig
	for _, o := range searchOpts {
		o(&c)
	}
	if c.TopK <= 0 {
		return 10
	}
	return c.TopK
}

// retrieveProxyContext searches indexNames (after @tag expansion and the governance checks) for query and
// returns the numbered passages as one block, and the passages' sources in order. With several indexes the
// results are ranked together and the best top-k kept (mergeProxyHits).
func (s *Server) retrieveProxyContext(
	ctx context.Context,
	query string,
	earlier []string,
	indexNames []string,
	searchOpts []gleann.SearchOption,
) (string, []proxySource, error) {
	block, sources, _, err := s.retrieveProxyContextLimited(ctx, query, earlier, indexNames, searchOpts, 0, nil)
	return block, sources, err
}

// proxySkip is an index left out of a multi-index proxy search, with a short
// reason for the client (X-Gleann-Skipped-Indexes); the full error is logged.
type proxySkip struct {
	Index  string `json:"index"`
	Reason string `json:"reason"`
}

// skipReason is the client-facing reason for a failed index: short, without
// file paths.
func skipReason(err error, searching bool) string {
	switch {
	case errors.Is(err, gleann.ErrOldStoreFormat):
		return "old store format; run: gleann index migrate"
	case indexBusy(err):
		return "busy; retry"
	case errors.Is(err, gleann.ErrNoDates):
		return "no dates; run: gleann index rebuild"
	case searching:
		return "search failed"
	case errors.Is(err, fs.ErrNotExist):
		return "not found"
	default:
		return "could not be loaded"
	}
}

// retrieveProxyContextLimited is retrieveProxyContext keeping the best passages up to maxChars characters of
// passage text (at least one passage; 0 = no limit). With cover set, an index whose best passage is close to the
// overall best keeps it among several indexes' passages (selectProxyHits). With several indexes, one that cannot
// be loaded or searched is left out and listed in skipped (and logged), so the answer does not silently miss it;
// a private index is left out and only logged, so its name is not confirmed to the client.
// earlier are the user's questions before query, which say what a follow-up question is about.
func (s *Server) retrieveProxyContextLimited(
	ctx context.Context,
	query string,
	earlier []string,
	indexNames []string,
	searchOpts []gleann.SearchOption,
	maxChars int,
	cover *coverConfig,
) (block string, sources []proxySource, skipped []proxySkip, err error) {
	if query == "" || len(indexNames) == 0 {
		return "", nil, nil, nil
	}

	// Expand any @tag references into public matching indexes.
	resolvedNames, err := s.expandProxyIndexNames(indexNames)
	if err != nil {
		return "", nil, nil, err
	}
	if len(resolvedNames) == 0 {
		return "", nil, nil, nil
	}

	single := len(resolvedNames) == 1
	searchOpts = append(searchOpts[:len(searchOpts):len(searchOpts)], gleann.WithWholeTables())
	// A question about a time is searched by the dates of the documents
	// (gleann.SearchPlan), and as it was typed when that finds nothing in any index;
	// the note then tells the model so (gleann.SearchByPlan).
	var plan gleann.SearchPlan
	planned, byPlan := false, false
	typedQuery, typedEarlier, typedOpts := query, earlier, searchOpts
	// searchAll searches every index for query; undated are the indexes that have no
	// dates for a search by plan.
	searchAll := func() (perIndex map[string][]gleann.SearchResult, skipped []proxySkip, undated []string, found int, err error) {
		perIndex = make(map[string][]gleann.SearchResult)
		for _, name := range resolvedNames {
			// Governance: a private index is refused when asked for alone and skipped in multi-index queries.
			// Under GLEANN_TAGS an index that is missing, unreadable or other-tagged
			// is refused the same way (the handler has normally answered 403 already).
			meta, merr := gleann.GetIndexMeta(s.cfg().IndexDir, name)
			if len(allowedTags()) > 0 && (merr != nil || !s.isIndexAccessibleMeta(meta)) || merr == nil && !meta.IsMCPExposed() {
				if single {
					return nil, nil, nil, 0, fmt.Errorf("index %q is private and not exposed via proxy", name)
				}
				log.Printf("proxy: index %q skipped: private", name)
				continue
			}
			searcher, release, err := s.acquireSearcher(ctx, name)
			if err != nil {
				if single {
					return nil, nil, nil, 0, fmt.Errorf("load index %q: %w", name, err)
				}
				log.Printf("proxy: index %q skipped: %v", name, err)
				skipped = append(skipped, proxySkip{Index: name, Reason: skipReason(err, false)})
				continue
			}
			// The model is asked once there is an index to search.
			if !planned {
				planned = true
				if plan, byPlan = gleann.PlanSearch(ctx, query, earlier, searchOpts); byPlan {
					query, earlier = plan.Query, nil
					searchOpts = append(searchOpts[:len(searchOpts):len(searchOpts)], plan.Options()...)
				}
			}
			results, err := gleann.SearchFollowUp(earlier, query, func(q string) ([]gleann.SearchResult, error) {
				return s.search(ctx, name, searcher, q, searchOpts...)
			})
			release()
			if byPlan && errors.Is(err, gleann.ErrNoDates) {
				undated = append(undated, name)
				continue
			}
			if err != nil {
				if single {
					return nil, nil, nil, 0, fmt.Errorf("search: %w", err)
				}
				log.Printf("proxy: index %q skipped: search: %v", name, err)
				skipped = append(skipped, proxySkip{Index: name, Reason: skipReason(err, true)})
				continue
			}
			perIndex[name] = results
			found += len(results)
		}
		return perIndex, skipped, undated, found, nil
	}
	perIndex, skipped, undated, found, err := searchAll()
	if err != nil {
		return "", nil, nil, err
	}
	note, typed := "", false
	switch {
	case byPlan && found > 0:
		note = plan.Note()
	case byPlan:
		note = plan.FallbackNote(len(undated) > 0)
		typed = note != ""
	}
	if typed {
		byPlan, query, earlier, searchOpts = false, typedQuery, typedEarlier, typedOpts
		if perIndex, skipped, _, _, err = searchAll(); err != nil {
			return "", nil, nil, err
		}
	} else {
		for _, name := range undated { // the other indexes answered by date
			log.Printf("proxy: index %q skipped: %v", name, gleann.ErrNoDates)
			skipped = append(skipped, proxySkip{Index: name, Reason: skipReason(gleann.ErrNoDates, true)})
		}
	}

	k := 0 // one index: its own top-k as searched
	if !single {
		k = proxyTopK(searchOpts)
	}
	alpha := proxyAlpha(s.cfg().SearchConfig, searchOpts)
	if single {
		cover = nil
	}
	built := retrieval.Build(retrieval.BuildInput{
		Order:    gleann.OrderOf(searchOpts),
		PerIndex: perIndex,
		Names:    resolvedNames,
		Single:   single,
		Alpha:    alpha,
		K:        k,
		MaxChars: maxChars,
		Cover:    cover,
		Search:   searchOpts,
	})
	if note != "" && built.Context != "" {
		built.Context = note + "\n\n" + built.Context
	}
	return modelmarks.Plain(built.Context), built.Sources, skipped, nil
}

// lastUserContent returns the content of the last user message.
func lastUserContent(messages []oaiMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return messages[i].Content
		}
	}
	return ""
}

// proxyLLMConfig builds a ChatConfig from server saved config (same as TUI flow).
func (s *Server) proxyLLMConfig() gleann.ChatConfig {
	cfg := gleann.DefaultChatConfig()

	// Provider: the configured one; without it, an explicit OpenAI-compatible
	// URL selects openai, otherwise Ollama. A stored OpenAI key alone never
	// switches the provider: that used to send chats to api.openai.com when
	// a key was left in the config.
	sc := s.cfg()
	switch {
	case sc.LLMProvider != "":
		cfg.Provider = gleann.LLMProvider(strings.ToLower(sc.LLMProvider))
	case sc.OpenAIBaseURL != "":
		cfg.Provider = gleann.LLMOpenAI
	default:
		cfg.Provider = gleann.LLMOllama
	}
	sc.ApplyChatEndpoint(&cfg)

	if sc.LLMModel != "" {
		cfg.Model = sc.LLMModel
	}
	if sc.SystemPrompt != "" {
		cfg.SystemPrompt = sc.SystemPrompt
	}
	if sc.Temperature != nil {
		cfg.Temperature = *sc.Temperature
	}
	if sc.RepeatPenalty > 0 {
		cfg.RepeatPenalty = sc.RepeatPenalty
	}
	if sc.MaxTokens > 0 {
		cfg.MaxTokens = sc.MaxTokens
	}

	return cfg
}

// proxyRedactedKey is the placeholder GET /api/config uses for stored secrets.
const proxyRedactedKey = "********"

// proxyStoredKey returns the stored API key for provider, but only when the
// requested host is the configured one (or empty), so a stored secret is
// never forwarded to an arbitrary host passed in the query string.
func (s *Server) proxyStoredKey(provider, host string) string {
	norm := func(u string) string {
		return strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(u), "/"), "/v1")
	}
	cfg := s.cfg()
	switch provider {
	case "ollama":
		stored := cfg.OllamaHost
		if stored == "" {
			stored = gleann.DefaultOllamaHost
		}
		if host == "" || norm(host) == norm(stored) {
			return cfg.APIKeyForProvider("ollama")
		}
	case "openai":
		stored := cfg.OpenAIBaseURL
		if stored == "" {
			stored = "https://api.openai.com"
		}
		if host == "" || norm(host) == norm(stored) {
			return cfg.OpenAIAPIKey
		}
	}
	return ""
}

// handleProxyModels handles GET /api/proxy/models?provider=X&host=Y&apikey=Z
// It proxies the request to the target provider to fetch models, bypassing CORS.
//
// It makes the server send a GET to the named host, and a browser sends a GET
// without preflight, so a request that a page of another origin caused is
// refused (403). A host that is not configured (ollama_host, openai_base_url,
// the defaults) needs the admin scope; the route itself is admin-only in the
// auth middleware, this is the second line. The answer is the model names
// only: the upstream's body and error text are never copied.
func (s *Server) handleProxyModels(w http.ResponseWriter, r *http.Request) {
	if s.refuseForeignBrowserRequest(w, r) {
		return
	}
	provider := r.URL.Query().Get("provider")
	host := r.URL.Query().Get("host")
	if err := validateProxyHost(host); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// "" = no scope attached (a direct handler call); the middleware always
	// attaches one, so only a known non-admin scope is refused here.
	if sc := a2a.ScopeFromContext(r.Context()); sc != "" && sc != string(auth.ScopeAdmin) &&
		host != "" && !s.isConfiguredProviderHost(host) {
		writeError(w, http.StatusForbidden, "naming another host needs the admin scope; only the configured provider hosts can be queried")
		return
	}
	apiKey := r.URL.Query().Get("apikey")
	// An empty or redacted ("********") key means "use the stored key" for
	// this provider — the Web UI round-trips redacted secrets from /api/config.
	if apiKey == "" || apiKey == proxyRedactedKey {
		apiKey = s.proxyStoredKey(provider, host)
	}

	if provider == "ollama" {
		if host == "" {
			host = "http://localhost:11434"
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimSuffix(host, "/")+"/api/tags", nil)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid host: "+err.Error())
			return
		}
		gleann.SetBearerAuth(req, apiKey)
		resp, err := s.proxyClientFor(host).Do(req)
		if err != nil {
			writeProxyUpstreamError(w, err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			writeError(w, http.StatusBadGateway, fmt.Sprintf("the provider answered HTTP %d", resp.StatusCode))
			return
		}
		var data map[string]any
		if err := json.NewDecoder(io.LimitReader(resp.Body, proxyModelsMaxBody)).Decode(&data); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to decode ollama response")
			return
		}

		// Map ollama models to standard format
		var models []string
		if mList, ok := data["models"].([]any); ok {
			for _, m := range mList {
				if mObj, ok := m.(map[string]any); ok {
					if name, ok := mObj["name"].(string); ok {
						models = append(models, name)
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}

	if provider == "openai" {
		if host == "" {
			host = defaultOpenAIBaseURL
		}
		// The web UI only ever sees the redacted key; substitute the real
		// one server-side, but only when talking to the configured endpoint
		// so the stored key cannot be exfiltrated to an arbitrary host.
		if apiKey == gleann.RedactedSecret {
			apiKey = ""
			cfg := s.cfg()
			configured := cfg.OpenAIBaseURL
			if configured == "" {
				configured = defaultOpenAIBaseURL
			}
			if sameBaseURL(host, configured) {
				apiKey = cfg.OpenAIAPIKey
			}
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimSuffix(host, "/")+"/models", nil)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid host: "+err.Error())
			return
		}
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
		resp, err := s.proxyClientFor(host).Do(req)
		if err != nil {
			writeProxyUpstreamError(w, err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			writeError(w, http.StatusBadGateway, fmt.Sprintf("the provider answered HTTP %d", resp.StatusCode))
			return
		}
		var data map[string]any
		if err := json.NewDecoder(io.LimitReader(resp.Body, proxyModelsMaxBody)).Decode(&data); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to decode openai response")
			return
		}

		// Map openai models to standard format
		var models []string
		if dataList, ok := data["data"].([]any); ok {
			for _, m := range dataList {
				if mObj, ok := m.(map[string]any); ok {
					if id, ok := mObj["id"].(string); ok {
						models = append(models, id)
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"models": []string{}})
}

// proxyModelsMaxBody bounds the provider answer that is parsed.
const proxyModelsMaxBody = 4 << 20

// writeProxyUpstreamError answers a failed provider request without echoing
// the network error (it would tell a caller which addresses and ports of the
// LAN answer). A refused restricted address says so, because that is the
// operator's cue to configure the host or set GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE.
func writeProxyUpstreamError(w http.ResponseWriter, err error) {
	if strings.Contains(err.Error(), "restricted address") {
		writeError(w, http.StatusBadGateway, "host is a restricted (private, loopback or link-local) address; configure it as the provider host or set GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE=1")
		return
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		writeError(w, http.StatusGatewayTimeout, "the provider did not answer in time")
		return
	}
	writeError(w, http.StatusBadGateway, "could not reach the provider")
}

// defaultOpenAIBaseURL is used when no OpenAI-compatible host is given.
const defaultOpenAIBaseURL = "https://api.openai.com/v1"

// proxyModelTimeout bounds a model-list request so an unresponsive provider
// never hangs a handler.
const proxyModelTimeout = 15 * time.Second

// proxyGuardedClient talks to client-supplied hosts. Like webhooks and model
// downloads it refuses private, loopback and link-local targets (also behind
// DNS and redirects) unless GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE=1.
var proxyGuardedClient = &http.Client{
	Timeout:   proxyModelTimeout,
	Transport: newGuardedTransport(modelDownloadAllowPrivate, proxyModelTimeout),
	// A model list is one GET: a redirect is never followed (it would be a
	// way to reach another service through the named host).
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// proxyConfiguredClient talks to a provider the operator configured
// (ollama_host, openai_base_url or the built-in default). Those are normally
// local or on the LAN, so private addresses are allowed, but a redirect may
// not leave the configured host: it would otherwise be a way to reach other
// internal services through a trusted endpoint.
var proxyConfiguredClient = &http.Client{
	Timeout:   proxyModelTimeout,
	Transport: newGuardedTransport(func() bool { return true }, proxyModelTimeout),
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return fmt.Errorf("refusing redirect from the configured provider to another host")
		}
		return nil
	},
}

// proxyClientFor picks the HTTP client for a model-list request to host: the
// configured providers stay reachable, any other target is guarded.
func (s *Server) proxyClientFor(host string) *http.Client {
	if s.isConfiguredProviderHost(host) {
		return proxyConfiguredClient
	}
	return proxyGuardedClient
}

// isConfiguredProviderHost reports whether host is a provider base URL from
// the server configuration (or the default local Ollama).
func (s *Server) isConfiguredProviderHost(host string) bool {
	norm := func(u string) string {
		return strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(u), "/"), "/v1")
	}
	h := norm(host)
	if h == "" {
		return false
	}
	cfg := s.cfg()
	for _, c := range []string{cfg.OllamaHost, cfg.OpenAIBaseURL, gleann.DefaultOllamaHost, "http://localhost:11434"} {
		if c != "" && !strings.Contains(c, "(auto-scan") && sameBaseURL(h, norm(c)) {
			return true
		}
	}
	return false
}

// sameBaseURL reports whether two base URLs refer to the same endpoint,
// ignoring trailing slashes and scheme/host case.
func sameBaseURL(a, b string) bool {
	norm := func(s string) string {
		s = strings.TrimSpace(strings.TrimRight(s, "/"))
		if i := strings.Index(s, "://"); i >= 0 {
			rest := s[i+3:]
			hostEnd := strings.IndexByte(rest, '/')
			if hostEnd < 0 {
				hostEnd = len(rest)
			}
			return strings.ToLower(s[:i+3]+rest[:hostEnd]) + rest[hostEnd:]
		}
		return s
	}
	return norm(a) == norm(b)
}

// validateProxyHost rejects hosts that could be used to smuggle a path/query
// into the upstream request (the handler appends /api/tags or /models).
func validateProxyHost(host string) error {
	if host == "" {
		return nil
	}
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid host: must be an http(s) URL")
	}
	if u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(host, "?#") || u.User != nil {
		return fmt.Errorf("invalid host: query, fragment and credentials are not allowed")
	}
	return nil
}

// retrievalStatus is the status of a chat request whose retrieval failed: an
// index that does not exist is the client's mistake, and one that keeps changing
// can be asked again.
func retrievalStatus(err error) int {
	if errors.Is(err, fs.ErrNotExist) {
		return http.StatusNotFound
	}
	if indexBusy(err) {
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}
