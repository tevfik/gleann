package server

import (
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/tevfik/gleann/pkg/gleann"
)

// rerankerRequest is the reranker_config object of a search body. Both
// fields override the saved reranker settings for this request only.
type rerankerRequest struct {
	// BaseURL is a /v1/rerank server (llama-server --reranking). It selects
	// the llamacpp engine when the saved engine is auto.
	BaseURL string `json:"base_url,omitempty"`
	// MaxDocChars cuts each candidate to this many characters before the
	// reranker reads it: 0 = the saved or built-in default, -1 = no cut.
	MaxDocChars int `json:"max_doc_chars,omitempty"`
}

// apply puts the request's values over cfg's reranker config. It returns an
// error (a 400) for a value that cannot work.
func (q *rerankerRequest) apply(cfg *gleann.Config) error {
	if q == nil {
		return nil
	}
	rc := &cfg.SearchConfig.RerankerConfig
	if q.MaxDocChars < -1 {
		return fmt.Errorf("reranker_config.max_doc_chars must be -1 (no cut), 0 (default) or a number of characters, got %d", q.MaxDocChars)
	}
	if q.MaxDocChars != 0 {
		rc.MaxDocChars = q.MaxDocChars
	}
	if v := strings.TrimRight(strings.TrimSpace(q.BaseURL), "/"); v != "" {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("reranker_config.base_url must be an http(s) URL, got %q", q.BaseURL)
		}
		rc.BaseURL = v
		switch rc.Provider {
		case gleann.RerankerLlamacpp, gleann.RerankerJina, gleann.RerankerCohere, gleann.RerankerVoyage:
		default:
			// A URL names a server: eif, ollama and auto would ignore it.
			rc.Provider = gleann.RerankerLlamacpp
		}
	}
	return nil
}

// rerankNotes collects the reranker warnings of one request (see
// gleann.WithRerankWarnings). A multi-index search can report from several
// goroutines.
type rerankNotes struct {
	mu   sync.Mutex
	list []string
}

func (n *rerankNotes) add(msg string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	msg = "rerank: " + msg
	for _, m := range n.list {
		if m == msg {
			return
		}
	}
	n.list = append(n.list, msg)
}

func (n *rerankNotes) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.list...)
}
