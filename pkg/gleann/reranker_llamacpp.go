package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// RerankReport says how a reranker call went when it did not score every
// candidate. Skipped candidates keep their first-stage order and follow the
// scored ones.
type RerankReport struct {
	Total   int    // candidates sent
	Skipped int    // candidates the reranker could not score
	Cause   string // what the server said about the first skipped one
}

// llamaCtxMargin is the number of tokens kept free for the special tokens a
// cross-encoder adds around a query and document pair.
const llamaCtxMargin = 8

// rerankLlamacpp scores the candidates with a llama-server --reranking.
//
// A cross-encoder reads the query and one document together, and the server
// refuses a pair longer than its context (512 tokens for mMiniLM, for
// example); one refused document fails the whole request. So documents are
// first cut to what the server's context holds (token counts come from the
// server's own /tokenize, its context size from /props; a server without
// them gets a conservative character cut). If the server still refuses, the
// documents are sent one at a time, and those it refuses are reported as
// skipped instead of dropping the whole rerank.
func (r *CrossEncoderReranker) rerankLlamacpp(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, RerankReport, error) {
	docs := make([]string, len(results))
	for i, res := range results {
		docs[i] = r.docText(res.Text)
	}
	docs = r.fitToServerContext(ctx, query, docs)

	scored, err := r.postJinaRerank(ctx, query, docs, topN)
	if err == nil {
		return applyJinaScores(results, scored, topN), RerankReport{Total: len(results)}, nil
	}
	var he *rerankHTTPError
	if !errors.As(err, &he) {
		return nil, RerankReport{}, err
	}

	// The server refused the batch: find out which documents it can score.
	rep := RerankReport{Total: len(results)}
	var ok []jinaResult
	var skipped []SearchResult
	for i, d := range docs {
		one, err := r.postJinaRerank(ctx, query, []string{d}, 1)
		if err != nil || len(one) == 0 {
			if ctx.Err() != nil {
				return nil, RerankReport{}, ctx.Err()
			}
			var e *rerankHTTPError
			if err != nil && !errors.As(err, &e) {
				return nil, RerankReport{}, err // the server went away
			}
			if rep.Skipped == 0 {
				rep.Cause = shortCause(err, he)
			}
			rep.Skipped++
			skipped = append(skipped, results[i])
			continue
		}
		ok = append(ok, jinaResult{Index: i, RelevanceScore: one[0].RelevanceScore})
	}
	if len(ok) == 0 {
		return nil, RerankReport{}, err
	}
	reranked := applyJinaScores(results, ok, 0)
	for i := range reranked {
		reranked[i].Reranked = true
	}
	reranked = append(reranked, skipped...)
	if topN > 0 && len(reranked) > topN {
		reranked = reranked[:topN]
	}
	return reranked, rep, nil
}

// shortCause is the server's refusal, cut to one line.
func shortCause(err error, fallback *rerankHTTPError) string {
	msg := fallback.Error()
	if err != nil {
		msg = err.Error()
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
}

// serverCtx returns the server's context size per slot, 0 when it does not
// say. It is read once and kept.
func (r *CrossEncoderReranker) serverCtx(ctx context.Context) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctxKnown {
		return r.nCtx
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(r.config.BaseURL, "/")+"/props", nil)
	if err != nil {
		return 0
	}
	if r.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.config.APIKey)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return 0 // not remembered: the server may just be starting
	}
	defer resp.Body.Close()
	r.ctxKnown = true
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var props struct {
		Default struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&props) == nil {
		r.nCtx = props.Default.NCtx
	}
	return r.nCtx
}

// serverTokens counts the tokens of text with the server's tokenizer; ok is
// false when the server cannot say.
func (r *CrossEncoderReranker) serverTokens(ctx context.Context, text string) (int, bool) {
	body, _ := json.Marshal(map[string]any{"content": text, "add_special": false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(r.config.BaseURL, "/")+"/tokenize", bytes.NewReader(body))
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

// fitToServerContext cuts the documents that, with the query, would not fit
// the server's context. Documents that fit are returned as they are.
func (r *CrossEncoderReranker) fitToServerContext(ctx context.Context, query string, docs []string) []string {
	nCtx := r.serverCtx(ctx)
	if nCtx <= 0 {
		return docs
	}
	budget := nCtx - llamaCtxMargin
	if q, ok := r.serverTokens(ctx, query); ok {
		budget -= q
	} else {
		budget -= len(query) // one token per byte at most
	}
	if budget < 16 {
		return docs // a query that fills the context: nothing sensible to cut
	}
	out := make([]string, len(docs))
	for i, d := range docs {
		out[i] = r.fitDoc(ctx, d, budget)
	}
	return out
}

// fitDoc cuts doc to at most budget tokens. A token is at least one byte, so
// a short document needs no count; otherwise the count scales the cut, which
// is checked again (a few rounds are enough, tokens are about evenly sized).
func (r *CrossEncoderReranker) fitDoc(ctx context.Context, doc string, budget int) string {
	if len(doc) <= budget {
		return doc
	}
	for round := 0; round < 4; round++ {
		n, ok := r.serverTokens(ctx, doc)
		if !ok {
			// No tokenizer to ask: assume two characters per token.
			return truncateRunes(doc, 2*budget)
		}
		if n <= budget {
			return doc
		}
		runes := len([]rune(doc))
		keep := int(float64(runes) * float64(budget) / float64(n) * 0.95)
		if keep < 1 {
			keep = 1
		}
		doc = truncateRunes(doc, keep)
	}
	return doc
}
