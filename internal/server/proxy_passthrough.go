package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// Pass-through RAG proxy (proxy_mode "passthrough", or GLEANN_PROXY_MODE=passthrough).
//
// The default proxy rebuilds the conversation through gleann's chat client, which keeps only each message's role
// and text and streams only the answer text. In pass-through mode the client's request goes to the LLM server
// unchanged (every field, e.g. chat_template_kwargs), except for the retrieved context, and the server's reply goes
// back byte for byte with its status code, so clients keep what their LLM server streams (reasoning, timing
// metrics, errors). X-Request-Id and X-Conversation-Id go to the LLM server and its X-Request-Id comes back; POST /stop
// stops one request by id, or is forwarded to the LLM server (see proxy_requests.go). Upstream response headers
// listed in proxy_response_headers are relayed too.
//
// Indexes come from the model name ("gleann/<index>[,<index>...]", "@tag" allowed) or from the X-Gleann-Index
// header (the same list), and the search is the last user message's text. The passages are appended to the first
// system message, or added as one when there is none, because some chat templates accept only one system message
// at the start. The model name is replaced by llm_model when it named indexes. X-Gleann-Top-K and
// X-Gleann-Min-Score work as in the default mode; with several indexes the passages are ranked together by score
// and the best top-k kept. The reply carries X-Gleann-Sources, the passages in order as a percent-encoded JSON list
// of {"index", "source", "score"}. With several indexes, one that cannot be loaded or searched (for example an
// index in the old store format) is left out, logged, and listed in X-Gleann-Skipped-Indexes, a percent-encoded
// JSON list of {"index", "reason"}. The passages follow an intro sentence (proxy_context_intro; the default follows the
// language of the question, see proxy_lang.go) that always ends with the language rule. Optional headers:
//   - X-Gleann-Context: user puts the passages into the last user message (before its text) instead of the first
//     system message, so the conversation before it stays the same from turn to turn and the LLM server can reuse
//     its prompt cache for it;
//   - X-Gleann-Max-Context-Chars: N keeps the best passages up to N characters (at least one);
//   - X-Gleann-Hybrid-Alpha: A (0 to 1) weighs vector against lexical search for this request, 0 = lexical only;
//   - X-Gleann-Cover: true (several indexes) keeps the best passage of every index whose best passage is close to
//     the overall best, replacing the lowest-ranked extra passages of the others (proxy_cover, X-Gleann-Cover-Margin,
//     -Share and -Floor set what "close" means; see proxy_cover.go);
//   - X-Gleann-Rerank: true (the configured reranker) or a reranker model, X-Gleann-Rerank-Pool: N candidates.
//
// Example: X-Gleann-Index: project-docs,project-code; X-Gleann-Top-K: 8; X-Gleann-Context: user;
// X-Gleann-Max-Context-Chars: 8000.

// defaultPassthroughIntro opens the context the proxy adds to the conversation (proxy_context_intro or
// GLEANN_PROXY_CONTEXT_INTRO replace it).
const defaultPassthroughIntro = "Use the following context, retrieved from the user's documents, to answer. " +
	"If it does not contain the answer, say so."

// passthroughIntro returns the full text that precedes the retrieved passages: the intro (the environment
// variable, else the config, else the default for the language of question), the language rule, and the
// "Context:" label. question is the user's last message only (see detectQuestionLanguage).
func (s *Server) passthroughIntro(question string) string {
	lang := detectQuestionLanguage(question)
	intro := strings.TrimSpace(os.Getenv("GLEANN_PROXY_CONTEXT_INTRO"))
	if intro == "" {
		intro = strings.TrimSpace(s.cfg().ProxyContextIntro)
	}
	if intro == "" && lang == langTurkish {
		return passthroughContextTR
	}
	if intro == "" {
		intro = defaultPassthroughIntro
	}
	return intro + " " + languageRuleFor(lang) + "\n\nContext:\n"
}

// maxPassthroughBody bounds a proxied request body.
const maxPassthroughBody = 64 << 20

func (s *Server) proxyPassthrough() bool {
	if v := os.Getenv("GLEANN_PROXY_MODE"); v != "" {
		return strings.EqualFold(v, "passthrough")
	}
	return strings.EqualFold(s.cfg().ProxyMode, "passthrough")
}

// passthroughUpstream returns the LLM server's base URL (without /v1) and API
// key. For the openai provider without a configured endpoint it falls back to
// OPENAI_BASE_URL only and otherwise fails: OpenAI's cloud is never a default.
func (s *Server) passthroughUpstream() (string, string, error) {
	cfg := s.proxyLLMConfig()
	if cfg.Provider == gleann.LLMOpenAI && cfg.BaseURL == "" {
		cfg.BaseURL = gleann.ResolveOpenAIBaseURL("")
		if cfg.BaseURL == "" {
			return "", "", gleann.ErrOpenAIEndpointUnset
		}
	}
	if cfg.BaseURL == "" {
		return "", "", fmt.Errorf("proxy_mode passthrough: no endpoint for provider %q", cfg.Provider)
	}
	return gleann.NormalizeOpenAIBaseURL(cfg.BaseURL), cfg.APIKey, nil
}

// upstreamModel is the model a pass-through request asks the LLM server for:
// the configured one in place of a gleann/<index> name.
func (s *Server) upstreamModel(model string) string {
	if m := s.cfg().LLMModel; m != "" && strings.HasPrefix(model, "gleann/") {
		return m
	}
	return model
}

func (s *Server) passthroughChatCompletions(w http.ResponseWriter, r *http.Request) {
	// The upstream is chosen first: a refused X-Gleann-Upstream header ends the request before the body is read,
	// an id is registered or anything is searched, and nothing goes upstream.
	up, err := s.resolveUpstream(r)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if up.echo != "" {
		w.Header().Set(upstreamHeader, up.echo)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPassthroughBody+1))
	if err != nil || len(body) > maxPassthroughBody {
		writeError(w, http.StatusBadRequest, "request body unreadable or too large")
		return
	}
	var req map[string]json.RawMessage
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	var messages []map[string]any
	if err := json.Unmarshal(req["messages"], &messages); err != nil || len(messages) == 0 {
		writeError(w, http.StatusBadRequest, "messages array is required")
		return
	}
	for i, m := range messages {
		if m == nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: messages[%d] is null", i))
			return
		}
	}
	var model string
	_ = json.Unmarshal(req["model"], &model)
	reqID, err := requestIDFromHeader(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	indexNames := parseIndexFromModel(model)
	if h := strings.TrimSpace(r.Header.Get("X-Gleann-Index")); h != "" {
		indexNames = parseIndexFromModel("gleann/" + h)
	}
	for _, n := range indexNames {
		if strings.HasPrefix(n, "@") {
			continue
		}
		if err := gleann.ValidateName(n); err != nil {
			writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
			return
		}
	}

	if err := s.checkProxyModelAccess(r, indexNames); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	// A request with an id is tracked while it runs, so it can be stopped (POST /stop) and a second request with
	// the same id is refused. The cancellable context covers the proxy's own work only; once the request is sent
	// on, the client's connection alone bounds it.
	var entry *passthroughRequest
	ctx := r.Context()
	if reqID != "" {
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(r.Context())
		defer cancel(nil)
		entry = &passthroughRequest{indexNames: indexNames, cancel: cancel, upstream: up}
		if !s.inflight.add(reqID, entry) {
			writeError(w, http.StatusConflict, "a request with this X-Request-Id is already in flight")
			return
		}
		defer s.inflight.remove(reqID, entry)
	}
	question := lastUserText(messages)
	stopped := func() bool { return context.Cause(ctx) == errRequestStopped }

	if len(indexNames) > 0 {
		var searchOpts []gleann.SearchOption
		if v := r.Header.Get("X-Gleann-Top-K"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				if n > 100 {
					n = 100
				}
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
		if v := strings.TrimSpace(r.Header.Get("X-Gleann-Rerank")); v != "" && !strings.EqualFold(v, "false") && v != "0" {
			model := ""
			if !strings.EqualFold(v, "true") && v != "1" {
				if !validRerankHeaderModel(v) {
					writeError(w, http.StatusBadRequest, "invalid X-Gleann-Rerank model name")
					return
				}
				model = v
			}
			searchOpts = append(searchOpts, gleann.WithCustomReranker(gleann.NewReranker(gleann.ResolveRerankerConfig(s.cfg(), model))))
			if n, err := strconv.Atoi(r.Header.Get("X-Gleann-Rerank-Pool")); err == nil && n > 0 {
				if n > 200 {
					n = 200
				}
				searchOpts = append(searchOpts, gleann.WithRerankPool(n))
			}
		}
		if !up.alt { // the question goes to the configured server only, for the model that answers
			searchOpts = append(searchOpts, s.proxyTranslation(gleann.ChatConfig{
				Provider: gleann.LLMOpenAI, Model: s.upstreamModel(model), BaseURL: up.base, APIKey: up.key,
			})...)
		}
		maxChars, _ := strconv.Atoi(r.Header.Get("X-Gleann-Max-Context-Chars"))
		if s.beforePassthroughRetrieve != nil {
			s.beforePassthroughRetrieve(ctx)
		}
		block, sources, skipped, err := s.retrieveProxyContextLimited(ctx, retrievalQuery(question), earlierQuestions(messages), indexNames,
			searchOpts, maxChars, coverFromRequest(s.cfg(), r))
		if stopped() {
			writeError(w, statusRequestStopped, "request stopped")
			return
		}
		if err != nil {
			writeError(w, retrievalStatus(err), "RAG retrieval failed: "+err.Error())
			return
		}
		if len(skipped) > 0 {
			if list, err := json.Marshal(skipped); err == nil {
				w.Header().Set("X-Gleann-Skipped-Indexes", url.QueryEscape(string(list)))
			}
		}
		if block != "" {
			intro := s.passthroughIntro(question)
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Gleann-Context")), "user") {
				messages = injectContextUser(messages, intro+block)
			} else {
				messages = injectContext(messages, intro+block)
			}
			raw, _ := json.Marshal(messages)
			req["messages"] = raw
			if list, err := json.Marshal(sources); err == nil {
				w.Header().Set("X-Gleann-Sources", url.QueryEscape(string(list)))
			}
		}
	}
	if m := s.upstreamModel(model); m != model {
		req["model"], _ = json.Marshal(m)
	}
	out, _ := json.Marshal(req)

	if up.err != nil {
		writeError(w, http.StatusServiceUnavailable, up.err.Error())
		return
	}
	if !entry.markForwarded() {
		writeError(w, statusRequestStopped, "request stopped")
		return
	}
	s.forwardPassthroughCtx(ctx, w, r, up, "/v1/chat/completions", out)
	if entry != nil && r.Context().Err() != nil && entry.goneUpstream() {
		s.stopRequestLater(r, up, reqID)
	}
}

// badTargetError marks a request that could not be built (an invalid upstream URL), as opposed to one that failed
// on the way.
type badTargetError struct{ error }

func (e *badTargetError) Unwrap() error { return e.error }

// writeUpstreamError answers a refused X-Gleann-Upstream header.
func writeUpstreamError(w http.ResponseWriter, err error) {
	var ue *upstreamError
	if errors.As(err, &ue) {
		writeError(w, ue.status, ue.msg)
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

// passthroughRoundTrip sends body to up's server at path (with the client's Accept, X-Conversation-Id and
// X-Request-Id, the latter replaced by requestID when given) and returns the upstream's response. Nothing else of
// the client's request is passed on (its Authorization, Cookie and X-Gleann-* headers stay behind). The
// Authorization header carries the API key of the configured server only.
func (s *Server) passthroughRoundTrip(ctx context.Context, r *http.Request, up resolvedUpstream, path string, body []byte, requestID string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, up.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, &badTargetError{err}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accept := r.Header.Get("Accept"); accept != "" {
		req.Header.Set("Accept", accept)
	}
	if requestID == "" {
		requestID = r.Header.Get("X-Request-Id")
	}
	if requestID != "" {
		req.Header.Set("X-Request-Id", requestID)
	}
	if v := r.Header.Get("X-Conversation-Id"); v != "" {
		req.Header.Set("X-Conversation-Id", v)
	}
	if up.key != "" && !up.alt {
		req.Header.Set("Authorization", "Bearer "+up.key)
	}
	// No client timeout: a streamed answer can run for many minutes; the request context bounds it.
	// RoundTrip is used, not an http.Client, so a redirect is never followed (the client gets the 3xx as it is):
	// a followed redirect could leave the allowlist.
	if up.alt {
		return s.altTransport.get().RoundTrip(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// forwardPassthrough sends body to target and copies the answer (status, content headers, body as it arrives).
// The upstream request ends when the client goes away.
func (s *Server) forwardPassthrough(w http.ResponseWriter, r *http.Request, up resolvedUpstream, path string, body []byte) {
	s.forwardPassthroughCtx(r.Context(), w, r, up, path, body)
}

// forwardPassthroughCtx is forwardPassthrough on ctx, which a stop can cancel (it must derive from r.Context()).
func (s *Server) forwardPassthroughCtx(ctx context.Context, w http.ResponseWriter, r *http.Request, up resolvedUpstream, path string, body []byte) {
	resp, err := s.passthroughRoundTrip(ctx, r, up, path, body, "")
	if err != nil {
		if context.Cause(ctx) == errRequestStopped {
			writeError(w, statusRequestStopped, "request stopped")
			return
		}
		var bad *badTargetError
		if errors.As(err, &bad) {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusBadGateway, unreachableMessage(up, err))
		return
	}
	defer resp.Body.Close()
	if err := s.copyPassthroughResponse(w, resp); err != nil && context.Cause(ctx) != errRequestStopped && r.Context().Err() != context.Canceled {
		// The status is out, so breaking the connection is the only way to
		// tell the client that the answer is incomplete.
		log.Printf("proxy: the answer of the LLM server broke off: %v", err)
		panic(http.ErrAbortHandler)
	}
}

// copyPassthroughResponse writes the upstream's status, the headers pass-through mode relays (Content-Type,
// Cache-Control, X-Request-Id and proxy_response_headers) and its body as it arrives. The error is why the
// upstream's body ended early; a client that no longer reads is not one.
func (s *Server) copyPassthroughResponse(w http.ResponseWriter, resp *http.Response) error {
	names, _ := s.passthroughResponseHeaders()
	for _, h := range append(gleann.ProxyAlwaysCopiedHeaders(), names...) {
		if vals := resp.Header.Values(h); len(vals) > 0 {
			w.Header().Del(h)
			for _, v := range vals {
				w.Header().Add(h, v)
			}
		}
	}
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return nil
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// passthroughResponseHeaders returns the extra upstream headers to relay (GLEANN_PROXY_RESPONSE_HEADERS, else
// proxy_response_headers) and the refused entries with their reasons.
func (s *Server) passthroughResponseHeaders() ([]string, map[string]error) {
	return gleann.ProxyResponseHeaders(os.Getenv("GLEANN_PROXY_RESPONSE_HEADERS"), s.cfg().ProxyResponseHeaders)
}

// proxyHeaderWarnings lists one warning per refused proxy_response_headers entry, for the start-up log.
func (s *Server) proxyHeaderWarnings() []string {
	_, refused := s.passthroughResponseHeaders()
	var out []string
	for name, err := range refused {
		out = append(out, fmt.Sprintf("proxy_response_headers: %q skipped: %v", name, err))
	}
	sort.Strings(out)
	return out
}

// lastUserText returns the text of the last user message (a string, or the text parts of a content list).
func lastUserText(messages []map[string]any) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if role, _ := messages[i]["role"].(string); role == "user" {
			return messageText(messages[i])
		}
	}
	return ""
}

// earlierQuestions returns what the user asked before the last user message.
func earlierQuestions(messages []map[string]any) []string {
	var out []string
	for _, m := range messages {
		if role, _ := m["role"].(string); role == "user" {
			out = append(out, retrievalQuery(messageText(m)))
		}
	}
	return out[:max(0, len(out)-1)]
}

func messageText(message map[string]any) string {
	switch c := message["content"].(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, p := range c {
			if m, ok := p.(map[string]any); ok {
				if t, _ := m["type"].(string); t == "text" {
					if text, ok := m["text"].(string); ok {
						parts = append(parts, text)
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// injectContext appends text to the first message when it is a system message, else adds one at the start.
func injectContext(messages []map[string]any, text string) []map[string]any {
	if len(messages) > 0 {
		if role, _ := messages[0]["role"].(string); role == "system" {
			first := make(map[string]any, len(messages[0]))
			for k, v := range messages[0] {
				first[k] = v
			}
			switch c := first["content"].(type) {
			case string:
				if c == "" {
					first["content"] = text
				} else {
					first["content"] = c + "\n\n" + text
				}
			case []any:
				first["content"] = append(append([]any{}, c...), map[string]any{"type": "text", "text": text})
			default:
				first["content"] = text
			}
			return append([]map[string]any{first}, messages[1:]...)
		}
	}
	return append([]map[string]any{{"role": "system", "content": text}}, messages...)
}

// injectContextUser puts text before the content of the last user message, followed by "Question:" and the
// message's own text (a content list gets text as its first part). The messages before it stay unchanged.
func injectContextUser(messages []map[string]any, text string) []map[string]any {
	for i := len(messages) - 1; i >= 0; i-- {
		if role, _ := messages[i]["role"].(string); role != "user" {
			continue
		}
		msg := make(map[string]any, len(messages[i]))
		for k, v := range messages[i] {
			msg[k] = v
		}
		switch c := msg["content"].(type) {
		case string:
			msg["content"] = text + "\n\nQuestion:\n" + c
		case []any:
			msg["content"] = append([]any{map[string]any{"type": "text", "text": text + "\n\nQuestion:"}}, c...)
		default:
			msg["content"] = text
		}
		out := append([]map[string]any{}, messages...)
		out[i] = msg
		return out
	}
	return injectContext(messages, text)
}

// rerankHeaderModel accepts model ids as servers name them: "bge-reranker",
// "BAAI/bge-reranker-v2-m3", "hf.co/org/model:Q4_K_M".
var rerankHeaderModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@+-]*(?:/[A-Za-z0-9][A-Za-z0-9._:@+-]*)*$`)

// validRerankHeaderModel reports whether a client-supplied X-Gleann-Rerank
// value is a model id and not a file path: the in-process engine looks the
// name up on disk, so absolute paths, drive letters, ".." and globs are refused.
func validRerankHeaderModel(v string) bool {
	if strings.Contains(v, "..") || (len(v) > 1 && v[1] == ':') {
		return false
	}
	return rerankHeaderModel.MatchString(v)
}
