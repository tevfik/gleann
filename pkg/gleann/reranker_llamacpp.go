package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/textcut"
)

// RerankReport says how a reranker call went when it did not score every
// candidate. Skipped candidates keep their first-stage order and follow the
// scored ones.
type RerankReport struct {
	Total   int    // candidates sent
	Skipped int    // candidates the reranker could not score
	Cause   string // short, safe to show a client (no server text)
	Detail  string // what the server said; for the log only
}

const (
	// llamaCtxMargin is the number of tokens kept free for the special tokens
	// and the template a cross-encoder adds around a query and document pair
	// (bge-reranker adds about 4; template-based rerankers add tens).
	llamaCtxMargin = 32

	// llamaDefaultLimit is the pair length assumed when the server says
	// nothing: llama-server's default physical batch size, which is what
	// bounds a rerank request.
	llamaDefaultLimit = 512

	llamaPropsTTL     = 5 * time.Minute
	llamaPropsFailTTL = 30 * time.Second

	// The one-by-one fallback runs this many requests at once and stops
	// after llamaFallbackBudget, well inside the 30 s search deadline.
	llamaFallbackParallel = 4
	llamaFallbackBudget   = 8 * time.Second
	llamaTokenizeParallel = 4
)

// llamaServerInfo is what is known about one llama-server.
type llamaServerInfo struct {
	nCtx    int       // context per slot from /props, 0 = unknown
	limit   int       // pair length the server was seen to refuse above, 0 = unknown
	fetched time.Time // when /props was read
	ok      bool      // /props answered
}

var (
	llamaInfoMu sync.Mutex
	llamaInfo   = map[string]*llamaServerInfo{}
)

func llamaKey(baseURL string) string { return strings.TrimRight(baseURL, "/") }

// rerankLlamacpp scores the candidates with a llama-server --reranking.
//
// A cross-encoder reads the query and one document together, and the server
// refuses a pair longer than its physical batch size (512 tokens by default)
// or its context; one refused document fails the whole request. So documents
// are first cut to what the server takes: its context from /props, token
// counts from its own /tokenize, and, once it has refused something, the
// limit it names. If the server refuses a batch for being too large, the cut
// is tightened to that limit and the batch is sent once more; if it still
// refuses, the documents are sent in small parallel groups for a bounded
// time and the refused ones are reported as skipped. Any other error (bad
// key, wrong URL, server down or loading) is returned at once.
func (r *CrossEncoderReranker) rerankLlamacpp(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, RerankReport, error) {
	base := make([]string, len(results))
	for i, res := range results {
		base[i] = docText(query, res, r.config.MaxDocChars)
	}
	limit := r.pairLimit(ctx)
	docs := r.fitDocs(ctx, query, base, limit)

	scored, err := r.postJinaRerank(ctx, query, docs, topN)
	if err == nil {
		return applyJinaScores(results, scored, topN), RerankReport{Total: len(results)}, nil
	}
	var he *rerankHTTPError
	if !errors.As(err, &he) || !tooLarge(he) {
		return nil, RerankReport{}, err
	}

	// Too large: the refusal usually names the limit. Cut to it and try once more.
	n := limitFromRefusal(he.Body)
	if n <= 0 {
		n = llamaDefaultLimit
	}
	if n < limit {
		r.learnLimit(n)
		docs = r.fitDocs(ctx, query, base, n)
		scored, err = r.postJinaRerank(ctx, query, docs, topN)
		if err == nil {
			return applyJinaScores(results, scored, topN), RerankReport{Total: len(results)}, nil
		}
		if !errors.As(err, &he) || !tooLarge(he) {
			return nil, RerankReport{}, err
		}
	}
	return r.rerankOneByOne(ctx, query, results, docs, topN, he)
}

// rerankOneByOne scores the documents in small parallel groups, within a
// time budget, and reports those the server refused or that ran out of time.
func (r *CrossEncoderReranker) rerankOneByOne(ctx context.Context, query string, results []SearchResult, docs []string, topN int, first *rerankHTTPError) ([]SearchResult, RerankReport, error) {
	fctx, cancel := context.WithTimeout(ctx, llamaFallbackBudget)
	defer cancel()
	scores := make([]float64, len(docs))
	state := make([]int, len(docs)) // 0 not done, 1 scored, 2 refused
	var fatal error
	var mu sync.Mutex
	sem := make(chan struct{}, llamaFallbackParallel)
	var wg sync.WaitGroup
	for i := range docs {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			if fctx.Err() != nil {
				return
			}
			one, err := r.postJinaRerank(fctx, query, []string{docs[i]}, 1)
			mu.Lock()
			defer mu.Unlock()
			var e *rerankHTTPError
			switch {
			case err == nil && len(one) > 0:
				scores[i], state[i] = one[0].RelevanceScore, 1
			case errors.As(err, &e) && tooLarge(e):
				state[i] = 2
			case fctx.Err() != nil:
				// out of time: stays not done
			case err != nil && fatal == nil:
				fatal = err // the server went away or answers something else
			}
		}(i)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, RerankReport{}, ctx.Err()
	}
	if fatal != nil {
		return nil, RerankReport{}, fatal
	}

	rep := RerankReport{Total: len(results), Cause: "a candidate was too long for the reranker server", Detail: shortDetail(first)}
	var ok []jinaResult
	var skipped []SearchResult
	for i := range docs {
		if state[i] == 1 {
			ok = append(ok, jinaResult{Index: i, RelevanceScore: scores[i]})
		} else {
			rep.Skipped++
			skipped = append(skipped, results[i])
		}
	}
	if len(ok) == 0 {
		return nil, RerankReport{}, first
	}
	reranked := applyJinaScores(results, ok, 0)
	for i := range reranked {
		reranked[i].Reranked = true
	}
	// Skipped candidates keep first-stage order after the scored ones; their
	// first-stage scores are on another scale, so put them below the lowest
	// reranker score.
	floor := reranked[len(reranked)-1].Score
	for i := range skipped {
		skipped[i].Score = floor - 1 - float32(i)*1e-3
	}
	reranked = append(reranked, skipped...)
	if topN > 0 && len(reranked) > topN {
		reranked = reranked[:topN]
	}
	return reranked, rep, nil
}

func shortDetail(he *rerankHTTPError) string {
	msg := strings.Join(strings.Fields(he.Error()), " ")
	msg = textcut.Clip(msg, 200)
	return msg
}

// tooLarge reports whether a refusal is about the input size: llama-server
// answers 400, 413 or 500 with "input (N tokens) is too large to process" or
// "larger than the max context size".
func tooLarge(he *rerankHTTPError) bool {
	switch he.Status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusInternalServerError:
	default:
		return false
	}
	b := strings.ToLower(he.Body)
	return strings.Contains(b, "too large") || strings.Contains(b, "larger than") ||
		strings.Contains(b, "exceeds") || strings.Contains(b, "too long") || strings.Contains(b, "batch size")
}

var batchSizeRe = regexp.MustCompile(`(?i)(?:batch size|max(?:imum)? (?:context )?size|n_ctx)[^0-9]{0,24}(\d{2,7})`)

// limitFromRefusal reads the server's limit out of a "too large" refusal
// ("... (current batch size: 512)"); 0 when it names none.
func limitFromRefusal(body string) int {
	if m := batchSizeRe.FindStringSubmatch(body); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}

func (r *CrossEncoderReranker) info() *llamaServerInfo {
	llamaInfoMu.Lock()
	defer llamaInfoMu.Unlock()
	k := llamaKey(r.config.BaseURL)
	in := llamaInfo[k]
	if in == nil {
		in = &llamaServerInfo{}
		llamaInfo[k] = in
	}
	return in
}

func (r *CrossEncoderReranker) learnLimit(n int) {
	in := r.info()
	llamaInfoMu.Lock()
	in.limit = n
	llamaInfoMu.Unlock()
}

// pairLimit is how many tokens a query and document pair may have on this
// server: the limit it was seen to refuse above, else its context from
// /props, else llamaDefaultLimit. /props is cached for a few minutes (30
// seconds when it failed), across requests.
func (r *CrossEncoderReranker) pairLimit(ctx context.Context) int {
	in := r.info()
	llamaInfoMu.Lock()
	limit, nCtx := in.limit, in.nCtx
	ttl := llamaPropsFailTTL
	if in.ok {
		ttl = llamaPropsTTL
	}
	fresh := !in.fetched.IsZero() && time.Since(in.fetched) < ttl
	llamaInfoMu.Unlock()
	if !fresh {
		nCtx = r.fetchProps(ctx)
	}
	switch {
	case limit > 0 && nCtx > 0:
		return min(limit, nCtx)
	case limit > 0:
		return limit
	case nCtx > 0:
		return nCtx
	}
	return llamaDefaultLimit
}

// fetchProps reads the context size per slot from /props (no lock is held
// during the request).
func (r *CrossEncoderReranker) fetchProps(ctx context.Context) int {
	n, ok := 0, false
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, llamaKey(r.config.BaseURL)+"/props", nil); err == nil {
		if r.config.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+r.config.APIKey)
		}
		if resp, err := r.client.Do(req); err == nil {
			if resp.StatusCode == http.StatusOK {
				var props struct {
					Default struct {
						NCtx int `json:"n_ctx"`
					} `json:"default_generation_settings"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&props) == nil {
					n, ok = props.Default.NCtx, true
				}
			}
			resp.Body.Close()
		}
	}
	in := r.info()
	llamaInfoMu.Lock()
	in.nCtx, in.ok, in.fetched = n, ok, time.Now()
	in.limit = 0 // the server may have been restarted with other sizes: learn again
	llamaInfoMu.Unlock()
	return n
}

// serverTokens counts the tokens of text with the server's tokenizer; ok is
// false when the server cannot say.
func (r *CrossEncoderReranker) serverTokens(ctx context.Context, text string) (int, bool) {
	body, _ := json.Marshal(map[string]any{"content": text, "add_special": false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, llamaKey(r.config.BaseURL)+"/tokenize", bytes.NewReader(body))
	if err != nil {
		return 0, false
	}
	req.Header.Set("Content-Type", "application/json")
	if r.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.config.APIKey)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, false
	}
	var out struct {
		Tokens []json.RawMessage `json:"tokens"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out) != nil || out.Tokens == nil {
		return 0, false
	}
	return len(out.Tokens), true
}

// fitDocs cuts the documents that, with the query, would not fit limit
// tokens; the others are returned as they are. Documents are counted a few at
// a time.
func (r *CrossEncoderReranker) fitDocs(ctx context.Context, query string, docs []string, limit int) []string {
	budget := limit - llamaCtxMargin
	if q, ok := r.serverTokens(ctx, query); ok {
		budget -= q
	} else {
		budget -= len(query) / 2
	}
	if budget < 16 {
		return docs // a query that fills the context: nothing sensible to cut
	}
	out := make([]string, len(docs))
	sem := make(chan struct{}, llamaTokenizeParallel)
	var wg sync.WaitGroup
	for i, d := range docs {
		if len(d) <= budget { // a token is at least one byte: it fits
			out[i] = d
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, d string) {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = r.fitDoc(ctx, d, budget)
		}(i, d)
	}
	wg.Wait()
	return out
}

// fitDoc cuts doc to at most budget tokens. The server's count scales the
// cut, which is checked again (a few rounds are enough, tokens are about
// evenly sized). Without a tokenizer it assumes two characters per token.
func (r *CrossEncoderReranker) fitDoc(ctx context.Context, doc string, budget int) string {
	for round := 0; round < 4; round++ {
		n, ok := r.serverTokens(ctx, doc)
		if !ok {
			return truncateRunes(doc, 2*budget)
		}
		if n <= budget {
			return doc
		}
		keep := int(float64(len([]rune(doc))) * float64(budget) / float64(n) * 0.95)
		doc = truncateRunes(doc, max(keep, 1))
	}
	return doc
}
