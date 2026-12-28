package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/store"
)

// RerankerProvider specifies which reranking service to use.
type RerankerProvider string

const (
	// RerankerOllama is accepted for configuration compatibility, but Ollama
	// has no cross-encoder (rerank) API: embedding a reranker model and
	// comparing vectors is not reranking (it lowered MRR on the gleann
	// benchmark and crashes for bge-reranker-v2-m3). Rerank returns an
	// error, so search keeps the first-stage order. Use "eif" (in process)
	// or "llamacpp" with a llama-server --reranking URL.
	// Reranks by computing query-document cosine similarity with a
	// different (typically stronger) embedding model.
	RerankerOllama RerankerProvider = "ollama"

	// RerankerJina uses Jina AI's reranking API.
	RerankerJina RerankerProvider = "jina"

	// RerankerCohere uses Cohere's reranking API.
	RerankerCohere RerankerProvider = "cohere"

	// RerankerVoyage uses Voyage AI's reranking API.
	RerankerVoyage RerankerProvider = "voyage"

	// RerankerLlamacpp calls a llama-server started with --reranking
	// (POST {BaseURL}/v1/rerank, Jina-compatible).
	RerankerLlamacpp RerankerProvider = "llamacpp"

	// RerankerEIF runs a GGUF cross-encoder (bge-reranker-v2-m3,
	// mmarco-mMiniLMv2, ...) in process through bitllm.c. Needs a build with
	// the eif tag; Model is a path or a file name in ~/.gleann/models.
	RerankerEIF    RerankerProvider = "eif"
	RerankerBitLLM RerankerProvider = "bitllm" // canonical alias for in-process bitllm.c runtime
)

// EIFRankFunc scores docs against query with an in-process cross-encoder and
// returns one relevance logit per doc (higher is more relevant).
type EIFRankFunc func(ctx context.Context, model, query string, docs []string) ([]float32, error)

var eifRank EIFRankFunc

// RegisterEIFRanker installs the in-process cross-encoder used by the "eif"
// reranker provider. The eif build of internal/embedding calls it from init.
func RegisterEIFRanker(fn EIFRankFunc) { eifRank = fn }

// eifRerankModelInstalled reports whether a reranker model resolves to a
// local file (set by the eif build of internal/embedding), so that catalog ids
// are recognised.
var eifRerankModelInstalled func(model string) bool

// RegisterEIFRerankModelCheck installs the check behind
// eifRerankModelInstalled.
func RegisterEIFRerankModelCheck(fn func(model string) bool) { eifRerankModelInstalled = fn }

// RerankerConfig configures the reranker.
type RerankerConfig struct {
	// Provider selects the reranking service.
	Provider RerankerProvider `json:"provider"`

	// Model is the reranking model name.
	//   - ollama/llamacpp:  e.g. "bge-reranker-v2-m3" or "bge-reranker-v2-gemma-Q4_K_M-GGUF"
	//   - jina:             e.g. "jina-reranker-v2-base-multilingual"
	//   - cohere:           e.g. "rerank-v3.5"
	//   - voyage:           e.g. "rerank-2"
	Model string `json:"model"`

	// BaseURL is the API base URL (required for ollama, optional for others).
	BaseURL string `json:"base_url,omitempty"`

	// APIKey is the API key (required for jina, cohere, voyage).
	APIKey string `json:"api_key,omitempty"`

	// TopN is how many results to keep after reranking (0 = keep all).
	TopN int `json:"top_n,omitempty"`

	// MaxDocChars cuts each candidate's text to this many characters before
	// scoring. 0 = the provider's default (see ResolveRerankerConfig),
	// -1 = no cut. The cost of a cross-encoder grows with the input length,
	// and a cut that is too short ranks worse: see DefaultEIFRerankChars.
	// The llamacpp provider also cuts to the server's context.
	MaxDocChars int `json:"max_doc_chars,omitempty"`

	// Pool is how many first-stage candidates this reranker scores when the
	// search sets no RerankPool (0 = all the search retrieved).
	Pool int `json:"pool,omitempty"`

	// Transport overrides the HTTP transport used for outbound reranker
	// requests (for example, to attach an SSRF-vetting dialer for
	// request-supplied base URLs). Not serialized.
	Transport http.RoundTripper `json:"-"`

	// autoCodeChars is set when neither the cut nor another model than the
	// built-in default was chosen: mostly-code candidates are then cut to
	// DefaultEIFCodeRerankChars.
	autoCodeChars bool
}

// DefaultRerankerConfig returns a default config using Ollama with bge-reranker.
func DefaultRerankerConfig() RerankerConfig {
	return RerankerConfig{
		Provider: RerankerOllama,
		Model:    "bge-reranker-v2-m3",
		BaseURL:  DefaultOllamaHost,
		TopN:     0,
	}
}

// ── Cross-Encoder Reranker ─────────────────────────────────────

// CrossEncoderReranker implements Reranker using a cross-encoder or
// dedicated reranking API.
type CrossEncoderReranker struct {
	config RerankerConfig
	client *http.Client
}

// NewReranker creates a Reranker from the given config.
func NewReranker(cfg RerankerConfig) *CrossEncoderReranker {
	if cfg.Provider == RerankerBitLLM {
		cfg.Provider = RerankerEIF
	}
	if cfg.BaseURL == "" {
		switch cfg.Provider {
		case RerankerOllama:
			if host := os.Getenv("OLLAMA_HOST"); host != "" {
				cfg.BaseURL = host
			} else {
				cfg.BaseURL = DefaultOllamaHost
			}
		case RerankerLlamacpp:
			cfg.BaseURL = DefaultLlamaCPPHost
		case RerankerJina:
			cfg.BaseURL = "https://api.jina.ai"
		case RerankerCohere:
			cfg.BaseURL = "https://api.cohere.com"
		case RerankerVoyage:
			cfg.BaseURL = "https://api.voyageai.com"
		}
	}
	if cfg.APIKey == "" {
		switch cfg.Provider {
		case RerankerOllama:
			cfg.APIKey = os.Getenv(OllamaAPIKeyEnv)
		case RerankerJina:
			cfg.APIKey = os.Getenv("JINA_API_KEY")
		case RerankerCohere:
			cfg.APIKey = os.Getenv("COHERE_API_KEY")
			if cfg.APIKey == "" {
				cfg.APIKey = os.Getenv("CO_API_KEY")
			}
		case RerankerVoyage:
			cfg.APIKey = os.Getenv("VOYAGE_API_KEY")
		}
	}

	return &CrossEncoderReranker{
		config: cfg,
		client: &http.Client{
			Timeout:   60 * time.Second,
			Transport: cfg.Transport,
			// A reranker URL may come from a request: never follow it to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// PublicRerankError describes a reranker failure for an API client: the
// status of the server's answer or a short generic cause, never the server's
// own error text (which can hold paths, hosts or whatever a URL answered).
// The full error is for the log.
func PublicRerankError(err error) string {
	var he *rerankHTTPError
	if errors.As(err, &he) {
		return fmt.Sprintf("the reranker server answered HTTP %d", he.Status)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return "the reranker server could not be reached"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "the reranker did not answer in time"
	}
	return err.Error()
}

// Rerank implements the Reranker interface.
func (r *CrossEncoderReranker) Rerank(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, error) {
	out, _, err := r.RerankWithReport(ctx, query, results, topN)
	return out, err
}

// RerankWithReport is Rerank that also says how many candidates the reranker
// could not score (see RerankReport). rerankStage uses it to warn.
func (r *CrossEncoderReranker) RerankWithReport(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, RerankReport, error) {
	if len(results) == 0 {
		return results, RerankReport{}, nil
	}

	if topN <= 0 {
		if r.config.TopN > 0 {
			topN = r.config.TopN
		} else {
			topN = len(results)
		}
	}

	var (
		out []SearchResult
		rep RerankReport
		err error
	)
	switch r.config.Provider {
	case RerankerOllama:
		err = errOllamaNoRerank
	case RerankerLlamacpp:
		out, rep, err = r.rerankLlamacpp(ctx, query, results, topN)
	case RerankerJina:
		out, err = r.rerankJina(ctx, query, results, topN)
	case RerankerCohere:
		out, err = r.rerankCohere(ctx, query, results, topN)
	case RerankerVoyage:
		out, err = r.rerankVoyage(ctx, query, results, topN)
	case RerankerEIF:
		out, err = r.rerankEIF(ctx, query, results, topN)
	default:
		err = fmt.Errorf("unsupported reranker provider: %s", r.config.Provider)
	}
	if err != nil {
		return nil, RerankReport{}, err
	}
	return out, rep, nil
}

// docText is the text of a candidate as the reranker scores it for query: cut to n
// characters when n is not 0, after the name of the document and with the dates
// that the query asks for in words. The results keep their full text.
func docText(query string, res SearchResult, n int) string {
	text := res.Text
	if n > 0 {
		text = truncateRunes(text, n)
	}
	return embedText(true, itemSource(res.Metadata), store.SpellDates(query, text))
}

// truncateRunes returns at most n runes of s.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

// errOllamaNoRerank explains why the Ollama reranker is not used.
var errOllamaNoRerank = errors.New("ollama has no rerank API; set rerank_provider to \"eif\" (in-process GGUF cross-encoder) or \"llamacpp\" with rerank_url pointing at a llama-server --reranking")

// ── In-process cross-encoder (bitllm.c) ────────────────────────

func (r *CrossEncoderReranker) rerankEIF(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, error) {
	if eifRank == nil {
		return nil, fmt.Errorf("eif reranker: this gleann build has no in-process engine (build with -tags eif), or use --rerank-url (or rerank_url) with a llama-server --reranking")
	}
	code := mostlyCode(results)
	cut := r.config.MaxDocChars
	if code && r.config.autoCodeChars {
		cut = DefaultEIFCodeRerankChars
	}
	docs := make([]string, len(results))
	for i, res := range results {
		docs[i] = docText(query, res, cut)
	}
	scores, err := eifRank(ctx, r.config.Model, query, docs)
	if err != nil {
		return nil, fmt.Errorf("eif reranker: %w", err)
	}
	if len(scores) != len(results) {
		return nil, fmt.Errorf("eif reranker: got %d scores for %d documents", len(scores), len(results))
	}
	byScore := make([]int, len(results)) // places in results, the best score first
	for i := range byScore {
		byScore[i] = i
	}
	sort.SliceStable(byScore, func(a, b int) bool { return scores[byScore[a]] > scores[byScore[b]] })
	order := byScore
	if code {
		order = blendFirstStage(byScore, 1)
	}
	reranked := make([]SearchResult, len(results))
	for place, i := range order {
		reranked[place] = results[i]
		// After blending, the scores still fall along the list.
		reranked[place].Score = scores[byScore[place]]
	}
	if topN > 0 && len(reranked) > topN {
		reranked = reranked[:topN]
	}
	return reranked, nil
}

// blendFirstStage orders source code by the reranker and the first stage
// together: reciprocal rank fusion, the first stage with firstWeight against 1 for
// the reranker. byScore holds places in the first-stage order, the best reranker
// score first. The built-in rerankers learned from questions and prose; on code
// their order alone is not always better than the first stage, both together are
// (docs/retrieval-experiments.md).
func blendFirstStage(byScore []int, firstWeight float64) []int {
	const k = 10
	fused := make([]float64, len(byScore))
	for place, i := range byScore {
		fused[i] = 1/float64(k+place) + firstWeight/float64(k+i)
	}
	order := slices.Clone(byScore)
	sort.SliceStable(order, func(a, b int) bool { return fused[order[a]] > fused[order[b]] })
	return order
}

// ── Jina Reranker API ──────────────────────────────────────────

type jinaRerankRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	TopN      int      `json:"top_n,omitempty"`
	Documents []string `json:"documents"` // plain strings: accepted by Jina and by llama-server
}

type jinaRerankResponse struct {
	Results []jinaResult `json:"results"`
}

type jinaResult struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
}

// rerankHTTPError is a non-200 answer of a /v1/rerank server.
type rerankHTTPError struct {
	Provider string
	Status   int
	Body     string
}

func (e *rerankHTTPError) Error() string {
	return fmt.Sprintf("%s error %d: %s", e.Provider, e.Status, e.Body)
}

// postJinaRerank sends one /v1/rerank request (Jina's API, also spoken by
// llama-server --reranking) and returns the scores it answers with.
func (r *CrossEncoderReranker) postJinaRerank(ctx context.Context, query string, docs []string, topN int) ([]jinaResult, error) {
	reqBody := jinaRerankRequest{
		Model:     r.config.Model,
		Query:     query,
		TopN:      topN,
		Documents: docs,
	}

	body, _ := json.Marshal(reqBody)
	url := strings.TrimRight(r.config.BaseURL, "/") + "/v1/rerank"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// Self-hosted servers (llama-server --reranking) need no key.
	if r.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.config.APIKey)
	}

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jina request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			errBody = []byte("(body unreadable)")
		}
		return nil, &rerankHTTPError{Provider: "jina", Status: resp.StatusCode, Body: string(errBody)}
	}

	var jinaResp jinaRerankResponse
	if err := json.NewDecoder(resp.Body).Decode(&jinaResp); err != nil {
		return nil, fmt.Errorf("decode jina response: %w", err)
	}
	return jinaResp.Results, nil
}

func (r *CrossEncoderReranker) rerankJina(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, error) {
	docs := make([]string, len(results))
	for i, res := range results {
		docs[i] = docText(query, res, r.config.MaxDocChars)
	}
	scored, err := r.postJinaRerank(ctx, query, docs, topN)
	if err != nil {
		return nil, err
	}
	return applyJinaScores(results, scored, topN), nil
}

// applyJinaScores returns the scored candidates, best first, cut to topN.
func applyJinaScores(results []SearchResult, scored []jinaResult, topN int) []SearchResult {
	reranked := make([]SearchResult, 0, len(scored))
	for _, jr := range scored {
		if jr.Index >= 0 && jr.Index < len(results) {
			res := results[jr.Index]
			res.Score = float32(jr.RelevanceScore)
			reranked = append(reranked, res)
		}
	}

	sort.Slice(reranked, func(i, j int) bool {
		return reranked[i].Score > reranked[j].Score
	})

	// Not every server honours top_n (llama-server returns every document).
	if topN > 0 && len(reranked) > topN {
		reranked = reranked[:topN]
	}
	return reranked
}

// ── Cohere Reranker API ────────────────────────────────────────

type cohereRerankRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	TopN      int      `json:"top_n,omitempty"`
	Documents []string `json:"documents"`
}

type cohereRerankResponse struct {
	Results []cohereResult `json:"results"`
}

type cohereResult struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
}

func (r *CrossEncoderReranker) rerankCohere(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, error) {
	docs := make([]string, len(results))
	for i, res := range results {
		docs[i] = docText(query, res, r.config.MaxDocChars)
	}

	reqBody := cohereRerankRequest{
		Model:     r.config.Model,
		Query:     query,
		TopN:      topN,
		Documents: docs,
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal cohere request: %w", err)
	}
	url := strings.TrimRight(r.config.BaseURL, "/") + "/v2/rerank"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.config.APIKey)

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cohere request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			errBody = []byte("(body unreadable)")
		}
		return nil, &rerankHTTPError{Provider: "cohere", Status: resp.StatusCode, Body: string(errBody)}
	}

	var cohereResp cohereRerankResponse
	if err := json.NewDecoder(resp.Body).Decode(&cohereResp); err != nil {
		return nil, fmt.Errorf("decode cohere response: %w", err)
	}

	reranked := make([]SearchResult, 0, len(cohereResp.Results))
	for _, cr := range cohereResp.Results {
		if cr.Index >= 0 && cr.Index < len(results) {
			res := results[cr.Index]
			res.Score = float32(cr.RelevanceScore)
			reranked = append(reranked, res)
		}
	}

	sort.Slice(reranked, func(i, j int) bool {
		return reranked[i].Score > reranked[j].Score
	})
	if topN > 0 && len(reranked) > topN {
		reranked = reranked[:topN]
	}

	return reranked, nil
}

// ── Voyage AI Reranker API ─────────────────────────────────────

type voyageRerankRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	TopK      int      `json:"top_k,omitempty"`
	Documents []string `json:"documents"`
}

type voyageRerankResponse struct {
	Data []voyageResult `json:"data"`
}

type voyageResult struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
}

func (r *CrossEncoderReranker) rerankVoyage(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, error) {
	docs := make([]string, len(results))
	for i, res := range results {
		docs[i] = docText(query, res, r.config.MaxDocChars)
	}

	reqBody := voyageRerankRequest{
		Model:     r.config.Model,
		Query:     query,
		TopK:      topN,
		Documents: docs,
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal voyage request: %w", err)
	}
	url := strings.TrimRight(r.config.BaseURL, "/") + "/v1/rerank"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.config.APIKey)

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("voyage request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if readErr != nil {
			errBody = []byte("(body unreadable)")
		}
		return nil, &rerankHTTPError{Provider: "voyage", Status: resp.StatusCode, Body: string(errBody)}
	}

	var voyageResp voyageRerankResponse
	if err := json.NewDecoder(resp.Body).Decode(&voyageResp); err != nil {
		return nil, fmt.Errorf("decode voyage response: %w", err)
	}

	reranked := make([]SearchResult, 0, len(voyageResp.Data))
	for _, vr := range voyageResp.Data {
		if vr.Index >= 0 && vr.Index < len(results) {
			res := results[vr.Index]
			res.Score = float32(vr.RelevanceScore)
			reranked = append(reranked, res)
		}
	}

	sort.Slice(reranked, func(i, j int) bool {
		return reranked[i].Score > reranked[j].Score
	})
	if topN > 0 && len(reranked) > topN {
		reranked = reranked[:topN]
	}

	return reranked, nil
}

// PreferredPool is the candidate count the reranker scores by default
// (RerankerConfig.Pool; 0 = all).
func (r *CrossEncoderReranker) PreferredPool() int { return r.config.Pool }

// mostlyCode reports whether at least half of the results come from source
// code files (by extension).
func mostlyCode(results []SearchResult) bool {
	if len(results) == 0 {
		return false
	}
	code := 0
	for _, r := range results {
		src, _ := r.Metadata["source"].(string)
		if src == "" {
			src, _ = r.Metadata["file"].(string)
		}
		if _, ok := languageByExt[strings.ToLower(filepath.Ext(src))]; ok {
			code++
		}
	}
	return 2*code >= len(results)
}
