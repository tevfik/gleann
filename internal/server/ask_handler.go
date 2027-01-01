package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/roles"
)

type askRequest struct {
	Question       string   `json:"question"`
	TopK           int      `json:"top_k,omitempty"`
	LLMModel       string   `json:"llm_model,omitempty"`
	LLMProvider    string   `json:"llm_provider,omitempty"`
	SystemPrompt   string   `json:"system_prompt,omitempty"`
	Role           string   `json:"role,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	Stream         bool     `json:"stream,omitempty"`
	VisionRAG      bool     `json:"vision_rag,omitempty"`
	Images         []string `json:"images,omitempty"`
	Format         any      `json:"format,omitempty"`
	// Cite links each answer sentence to the context passage it is closest
	// to (gleann.Attribute) and returns the result in "citations".
	Cite bool `json:"cite,omitempty"`
	// Expand enables HyDE query expansion for the retrieval step (see
	// searchRequest.Expand); the expand setting turns it on by default. An
	// explicit false also keeps a question in another language untranslated.
	Expand *bool `json:"expand,omitempty"`
	// TreeSearch enables two-stage hybrid + LLM TOC tree navigation for long
	// structured documents. nil inherits rag.context.tree_search.enabled from
	// config; an explicit true/false overrides it for this request.
	TreeSearch *bool `json:"tree_search,omitempty"`
	// Rerank overrides the saved reranker setting for this request: true enables
	// reranking, false disables it, nil inherits config.SearchConfig.UseReranker.
	Rerank         *bool            `json:"rerank,omitempty"`
	RerankModel    string           `json:"rerank_model,omitempty"`
	RerankPool     int              `json:"rerank_pool,omitempty"`
	RerankerConfig *rerankerRequest `json:"reranker_config,omitempty"`
	// StrictRerank fails the request if reranking fails instead of falling back
	// to first-stage ranking.
	StrictRerank bool `json:"strict_rerank,omitempty"`
	// ContextBudget enables strictly submodular CELF-knapsack budgeted context
	// selection with the given token budget (> 0).
	ContextBudget int `json:"context_budget,omitempty"`
	// ContextMode overrides rag.context.mode for this request:
	// auto|expand|budget|none.
	ContextMode string `json:"context_mode,omitempty"`
	// Temperature optionally overrides the chat temperature for this request.
	Temperature *float64 `json:"temperature,omitempty"`
	// Pipeline ablation overrides for this request.
	DisableParentMerge *bool `json:"disable_parent_merge,omitempty"`
	DisableCrossRef    *bool `json:"disable_crossref,omitempty"`
	PreserveTopM       *int  `json:"preserve_top_m,omitempty"`
}

type askResponse struct {
	Answer string `json:"answer"`
	// Sources are exactly the passages given to the LLM as context, in the
	// [1]..[n] order of the prompt.
	Sources            []gleann.SearchResult        `json:"sources"`
	Citations          *gleann.Citations            `json:"citations,omitempty"`
	RetrievalPath      string                       `json:"retrieval_path,omitempty"`
	TreeFallbackReason string                       `json:"tree_fallback_reason,omitempty"`
	BudgetReport       *gleann.BudgetedSelectReport `json:"budget_report,omitempty"`
	Trace              *gleann.RAGTrace             `json:"trace,omitempty"`
	Warnings           []string                     `json:"warnings,omitempty"`
	QueryMs            int64                        `json:"query_ms"`
}

func (s *Server) handleAsk(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	var req askRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if req.Question == "" {
		writeError(w, http.StatusBadRequest, "question is required")
		return
	}

	// Also support ?stream=true query param.
	if r.URL.Query().Get("stream") == "true" {
		req.Stream = true
	}

	// A restricted client may only continue a conversation it can also read;
	// starting one under a made-up ID would tell which IDs are taken.
	var conv *conversations.Conversation
	if req.ConversationID != "" {
		var err error
		conv, err = conversations.DefaultStore().LoadWhere(req.ConversationID, s.conversationFilter(r))
		if errors.Is(err, conversations.ErrAmbiguous) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err != nil && clientRestricted(r) {
			writeError(w, http.StatusNotFound, "conversation not found: "+req.ConversationID)
			return
		}
	}

	searcher, release, err := s.acquireSearcher(r.Context(), name)
	if err != nil {
		writeSearcherError(w, r, name, err)
		return
	}
	defer release()

	chatConfig := gleann.DefaultChatConfig()
	// Apply server config defaults.
	cfg := s.cfg()
	if cfg.LLMModel != "" {
		chatConfig.Model = cfg.LLMModel
	}
	if cfg.LLMProvider != "" {
		chatConfig.Provider = gleann.LLMProvider(cfg.LLMProvider)
	}

	if req.LLMModel != "" {
		chatConfig.Model = req.LLMModel
	}
	if req.LLMProvider != "" {
		chatConfig.Provider = gleann.LLMProvider(req.LLMProvider)
	}

	// Remove default max tokens limit for server endpoints unless configured.
	chatConfig.MaxTokens = -1
	if cfg.MaxTokens > 0 {
		chatConfig.MaxTokens = cfg.MaxTokens
	}
	if cfg.SystemPrompt != "" {
		chatConfig.SystemPrompt = cfg.SystemPrompt
	}
	if cfg.Temperature != nil {
		chatConfig.Temperature = *cfg.Temperature
	}
	if cfg.RepeatPenalty > 0 {
		chatConfig.RepeatPenalty = cfg.RepeatPenalty
	}

	if req.SystemPrompt != "" {
		chatConfig.SystemPrompt = req.SystemPrompt
	}
	if req.Temperature != nil {
		chatConfig.Temperature = *req.Temperature
	}
	if req.Format != nil {
		chatConfig.Format = req.Format
	}
	// RAG pipeline defaults from saved config, then per-request ablation overrides.
	rag := gleann.DefaultRAGConfig()
	if cfg.RAG != nil {
		rag = *cfg.RAG
	}
	chatConfig.DisableParentMerge = !rag.Graph.ParentMerge
	chatConfig.DisableCrossRef = !rag.Graph.CrossRef
	chatConfig.ContextMode = rag.Context.Mode
	chatConfig.PreserveTopM = rag.Context.PreserveTopM
	chatConfig.Trace = rag.Context.Trace
	chatConfig.PromptOverheadTokens = rag.Context.PromptOverheadTokens
	chatConfig.CELFAlpha = rag.Context.CELF.Alpha
	chatConfig.CELFGamma = rag.Context.CELF.Gamma
	chatConfig.CELFCrossRefLambda = rag.Context.CELF.CrossRefLambda
	chatConfig.CELFCrossRefDecay = rag.Graph.CrossRefDecay
	chatConfig.CELFMaxCrossRefHops = rag.Graph.CrossRefMaxHops
	chatConfig.DisableVectorSimilarity = !rag.Context.CELF.VectorSimilarity
	chatConfig.MaxSectionChars = rag.Graph.MaxSectionChars
	chatConfig.MaxTotalChars = rag.Graph.MaxTotalChars
	chatConfig.CrossRefMaxRefs = rag.Graph.CrossRefMaxRefs
	chatConfig.CrossRefScanTopK = rag.Graph.CrossRefScanTopK
	if rag.Context.TokenBudget > 0 {
		chatConfig.ContextBudget = rag.Context.TokenBudget
	}
	// Legacy Pipeline projection (kept for older config files that used it).
	if cfg.Pipeline.DisableParentMerge {
		chatConfig.DisableParentMerge = true
	}
	if cfg.Pipeline.DisableCrossRef {
		chatConfig.DisableCrossRef = true
	}
	if cfg.Pipeline.PreserveTopM != nil {
		chatConfig.PreserveTopM = *cfg.Pipeline.PreserveTopM
	}
	if req.ContextBudget > 0 {
		chatConfig.ContextBudget = req.ContextBudget
	}
	if req.ContextMode != "" {
		chatConfig.ContextMode = req.ContextMode
	}
	if req.DisableParentMerge != nil {
		chatConfig.DisableParentMerge = *req.DisableParentMerge
	}
	if req.DisableCrossRef != nil {
		chatConfig.DisableCrossRef = *req.DisableCrossRef
	}
	if req.PreserveTopM != nil {
		chatConfig.PreserveTopM = *req.PreserveTopM
	}

	// Resolve named role to system prompt.
	if req.Role != "" && req.SystemPrompt == "" {
		reg := roles.DefaultRegistry()
		if prompt, err := reg.SystemPrompt(req.Role); err == nil {
			chatConfig.SystemPrompt = prompt
		}
	}

	// Endpoint and key follow the final provider: a request that switches
	// to openai gets openai_base_url and the OpenAI key (or fails when no
	// endpoint is set), never the Ollama host.
	cfg.ApplyChatEndpoint(&chatConfig)
	if req.Expand != nil && !*req.Expand {
		chatConfig.NoTranslate = true
	}
	chat := gleann.NewChat(searcher, chatConfig)
	chat.ShareSearcher(s.borrow(name))

	// Restore conversation history if continuing.
	if conv != nil {
		for _, m := range conv.Messages {
			chat.AppendHistory(gleann.ChatMessage{Role: m.Role, Content: m.Content})
		}
	}

	var opts []gleann.SearchOption
	if req.TopK > 0 {
		opts = append(opts, gleann.WithTopK(req.TopK))
	}
	notes := &rerankNotes{}
	useRerank := cfg.SearchConfig.UseReranker
	if req.Rerank != nil {
		useRerank = *req.Rerank
	}
	if useRerank {
		rcfg := cfg
		if err := req.RerankerConfig.apply(&rcfg, callerIsAdmin(r)); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		rerankerCfg := gleann.ResolveRerankerConfig(rcfg, req.RerankModel)
		opts = append(opts, gleann.WithCustomReranker(gleann.NewReranker(rerankerCfg)), gleann.WithRerankWarnings(notes.add))
		if req.RerankPool > 0 {
			opts = append(opts, gleann.WithRerankPool(req.RerankPool))
		}
		if req.StrictRerank {
			opts = append(opts, gleann.WithStrictRerank(true))
		}
	}
	if wantExpand(req.Expand, cfg) {
		opts = append(opts, gleann.WithQueryExpander(s.queryExpander(cfg)))
	}
	var searchStatus gleann.SearchStatus
	opts = append(opts, gleann.WithSearchStatus(&searchStatus))

	serverMetrics.RecordAsk()

	if req.Stream {
		s.handleAskStream(w, r, chat, req, name, opts, &searchStatus, notes)
		return
	}

	visionImages := req.Images
	if visionImages == nil {
		visionImages = []string{}
	}
	if req.VisionRAG {
		meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, name)
		if err == nil && meta.SourceDir != "" {
			sources, _ := s.search(r.Context(), name, searcher, req.Question, opts...)
			renderedPages := make(map[string]bool)

			for _, src := range sources {
				hasImg, _ := src.Metadata["has_image"].(bool)
				if !hasImg {
					continue
				}
				page, ok := src.Metadata["page"].(float64)
				if !ok {
					continue
				}
				relPath, _ := src.Metadata["source"].(string)
				if relPath != "" && strings.HasSuffix(strings.ToLower(relPath), ".pdf") &&
					!filepath.IsAbs(relPath) && filepath.IsLocal(relPath) {
					pageKey := fmt.Sprintf("%s:%d", relPath, int(page))
					if !renderedPages[pageKey] {
						absPath := filepath.Join(meta.SourceDir, relPath)
						if _, cerr := pathpolicy.Contain(absPath, []string{meta.SourceDir}); cerr != nil {
							fmt.Fprintf(os.Stderr, "VisionRAG: rejected out-of-root path %q: %v\n", relPath, cerr)
							continue
						}
						b64, err := multimodal.RenderPDFPageToBase64(absPath, int(page), 150)
						if err == nil && b64 != "" {
							visionImages = append(visionImages, b64)
							renderedPages[pageKey] = true
						} else {
							fmt.Fprintf(os.Stderr, "VisionRAG: failed to render %s page %d: %v\n", relPath, int(page), err)
						}
					}
				}
			}
		}
	}

	start := time.Now()

	// Capture the passages the LLM actually saw instead of searching again
	// (a second search could return different passages than the context).
	var sources []gleann.SearchResult
	chat.SetResultsHandler(func(rs []gleann.SearchResult) { sources = rs })

	var answer string
	var errAsk error
	treeSearch := effectiveTreeSearch(req, s.cfg())
	if len(visionImages) > 0 {
		answer, errAsk = chat.AskWithImages(r.Context(), req.Question, visionImages, opts...)
	} else if treeSearch {
		tsCfg := treeSearchConfigFor(s.cfg(), name)
		answer, _, _, errAsk = chat.AskWithTreeSearch(r.Context(), req.Question, tsCfg, opts...)
	} else {
		answer, errAsk = chat.Ask(r.Context(), req.Question, opts...)
	}

	if errAsk != nil {
		status := http.StatusInternalServerError
		if indexBusy(errAsk) {
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, "ask failed: "+errAsk.Error())
		return
	}

	resp := askResponse{Answer: answer, Sources: sources, BudgetReport: chat.LastBudgetReport(), Trace: chat.LastTrace()}
	if treeSearch && len(sources) > 0 && sources[0].Metadata != nil {
		if rp, ok := sources[0].Metadata["retrieval_path"].(string); ok {
			resp.RetrievalPath = rp
		}
		if fr, ok := sources[0].Metadata["tree_fallback_reason"].(string); ok {
			resp.TreeFallbackReason = fr
		}
	}
	var warnings []string
	if lw := searchStatus.LexicalWarning(); lw != "" {
		warnings = append(warnings, lw)
	}
	warnings = append(warnings, notes.all()...)
	if len(warnings) > 0 {
		resp.Warnings = warnings
	}
	if req.Cite {
		pp, qp := searcher.EmbeddingPrefixes()
		if c, err := gleann.AttributeWithPrefixes(r.Context(), searcher.Embedder(), qp, pp, answer, sources, 0); err == nil {
			resp.Citations = &c
		}
	}
	resp.QueryMs = time.Since(start).Milliseconds()
	writeJSON(w, http.StatusOK, resp)
}

// handleAskStream streams LLM tokens via Server-Sent Events (SSE).
// Event format:
//
//	data: {"token": "partial text"}\n\n     (for each token)
//	data: [DONE]\n\n                         (final event)
func (s *Server) handleAskStream(w http.ResponseWriter, r *http.Request, chat *gleann.LeannChat, req askRequest, indexName string, opts []gleann.SearchOption, searchStatus *gleann.SearchStatus, notes *rerankNotes) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering.
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	var answerBuf strings.Builder
	callback := func(token string) {
		if req.Cite {
			answerBuf.WriteString(token)
		}
		data, _ := json.Marshal(map[string]string{"token": token})
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	sendStatus := func(status string) {
		data, _ := json.Marshal(map[string]string{"status": status})
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	visionImages := req.Images
	if visionImages == nil {
		visionImages = []string{}
	}
	if req.VisionRAG {
		sendStatus("Analysing documents for visual context...")

		meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, indexName)
		if err == nil && meta.SourceDir != "" {
			sources, _ := chat.GetSearcher().Search(r.Context(), req.Question, opts...)
			renderedPages := make(map[string]bool)
			for _, src := range sources {
				hasImg, _ := src.Metadata["has_image"].(bool)
				if !hasImg {
					continue
				}
				page, ok := src.Metadata["page"].(float64)
				if !ok {
					continue
				}
				relPath, _ := src.Metadata["source"].(string)
				if relPath != "" && strings.HasSuffix(strings.ToLower(relPath), ".pdf") &&
					!filepath.IsAbs(relPath) && filepath.IsLocal(relPath) {
					pageKey := fmt.Sprintf("%s:%d", relPath, int(page))
					if !renderedPages[pageKey] {
						absPath := filepath.Join(meta.SourceDir, relPath)
						if _, cerr := pathpolicy.Contain(absPath, []string{meta.SourceDir}); cerr != nil {
							fmt.Fprintf(os.Stderr, "VisionRAG: rejected out-of-root path %q: %v\n", relPath, cerr)
							continue
						}
						sendStatus(fmt.Sprintf("Extracting image from %s (Page %d)...", filepath.Base(relPath), int(page)))
						b64, err := multimodal.RenderPDFPageToBase64(absPath, int(page), 150)
						if err == nil && b64 != "" {
							visionImages = append(visionImages, b64)
							renderedPages[pageKey] = true
						}
					}
				}
			}
		}

		if len(visionImages) > 0 {
			sendStatus(fmt.Sprintf("Sending %d image(s) to multimodal model...", len(visionImages)))
		} else {
			sendStatus("No relevant images found, falling back to text search.")
		}
	}

	var sources []gleann.SearchResult
	var err error
	treeSearch := effectiveTreeSearch(req, s.cfg())
	if len(visionImages) > 0 {
		sources, err = chat.AskStreamWithImages(r.Context(), req.Question, visionImages, callback, opts...)
	} else if treeSearch {
		sendStatus("Navigating document table of contents...")
		tsCfg := treeSearchConfigFor(s.cfg(), indexName)
		sources, _, err = chat.AskStreamWithTreeSearch(r.Context(), req.Question, tsCfg, callback, opts...)
	} else {
		sources, err = chat.AskStream(r.Context(), req.Question, callback, opts...)
	}

	if err != nil {
		errData, _ := json.Marshal(map[string]string{"error": err.Error()})
		fmt.Fprintf(w, "data: %s\n\n", errData)
		flusher.Flush()
	} else {
		payload := map[string]any{}
		if len(sources) > 0 {
			payload["sources"] = sources
		}
		if br := chat.LastBudgetReport(); br != nil {
			payload["budget_report"] = br
		}
		if tr := chat.LastTrace(); tr != nil {
			payload["trace"] = tr
		}
		var warnings []string
		if searchStatus != nil {
			if lw := searchStatus.LexicalWarning(); lw != "" {
				warnings = append(warnings, lw)
			}
		}
		if notes != nil {
			warnings = append(warnings, notes.all()...)
		}
		if len(warnings) > 0 {
			payload["warnings"] = warnings
		}
		if req.Cite && len(sources) > 0 && answerBuf.Len() > 0 {
			if ls, ok := chat.GetSearcher().(*gleann.LeannSearcher); ok && ls != nil {
				pp, qp := ls.EmbeddingPrefixes()
				if c, cerr := gleann.AttributeWithPrefixes(r.Context(), ls.Embedder(), qp, pp, answerBuf.String(), sources, 0); cerr == nil {
					payload["citations"] = &c
				}
			}
		}
		if len(payload) > 0 {
			srcData, _ := json.Marshal(payload)
			fmt.Fprintf(w, "data: %s\n\n", srcData)
			flusher.Flush()
		}
	}

	// Save the conversation history only when the stream completed without error,
	// preserving CreatedAt when continuing an existing conversation.
	if err == nil {
		convStore := conversations.DefaultStore()
		var convID string
		var title string
		var indexes []string
		createdAt := time.Now()
		if req.ConversationID != "" {
			convID = req.ConversationID
			if existing, lerr := convStore.LoadWhere(convID, s.conversationFilter(r)); lerr == nil {
				// The reference may be an ID prefix or the title.
				convID = existing.ID
				title = existing.Title
				indexes = existing.Indexes
				if !existing.CreatedAt.IsZero() {
					createdAt = existing.CreatedAt
				}
			}
		} else {
			title = req.Question
			if r := []rune(title); len(r) > 50 {
				title = string(r[:47]) + "..."
			}
		}
		if !slices.Contains(indexes, indexName) {
			indexes = append(indexes, indexName)
		}

		chatHistory := chat.History()
		var msgs []conversations.Message
		for _, m := range chatHistory {
			msgs = append(msgs, conversations.Message{
				Role:    m.Role,
				Content: m.Content,
			})
		}

		conv := &conversations.Conversation{
			ID:        convID,
			Title:     title,
			Indexes:   indexes,
			Model:     chat.Config().Model,
			Messages:  msgs,
			CreatedAt: createdAt,
			UpdatedAt: time.Now(),
		}

		if serr := convStore.Save(conv); serr == nil {
			convData, _ := json.Marshal(map[string]string{"conversation_id": conv.ID})
			fmt.Fprintf(w, "data: %s\n\n", convData)
			flusher.Flush()
		} else {
			log.Printf("Failed to save conversation: %v", serr)
		}
	}

	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}
