package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/internal/auth"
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
	// QueryBiasedWindow selects a query-density centered window instead of
	// prefix truncation when cutting long candidates.
	QueryBiasedWindow bool `json:"query_biased_window,omitempty"`
}

// normURL is a base URL as compared: no trailing slash, scheme and host in
// lower case.
func normURL(v string) string {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	if u, err := url.Parse(v); err == nil && u.Host != "" {
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		return u.String()
	}
	return v
}

// apply puts the request's values over cfg's reranker config. admin says
// whether the caller holds the admin scope (the server on a loopback address
// with auth off counts as admin). It returns an error (a 400) for a value that
// cannot work or that the caller may not set.
//
// A base_url that differs from the configured rerank_url makes the server send
// passage text to a host the caller names, so only an admin may do that. Then
// the llamacpp engine is forced and no API key is attached: a key saved or
// taken from the environment is for the configured service, not for a URL
// from a request.
func (q *rerankerRequest) apply(cfg *gleann.Config, admin bool) error {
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
	if q.QueryBiasedWindow {
		rc.QueryBiasedWindow = true
	}
	v := normURL(q.BaseURL)
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("reranker_config.base_url must be an http(s) URL, got %q", q.BaseURL)
	}
	if rc.BaseURL != "" && normURL(rc.BaseURL) == v {
		return nil // the configured server: nothing to override
	}
	if !admin {
		return errors.New("reranker_config.base_url must be the configured rerank_url unless the token has admin scope")
	}
	rc.BaseURL = v
	rc.Provider = gleann.RerankerLlamacpp
	rc.APIKey = ""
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

// callerIsAdmin reports whether the request carries the admin scope (set by
// the security middleware; an unknown scope is not admin).
func callerIsAdmin(r *http.Request) bool {
	return a2a.ScopeFromContext(r.Context()) == string(auth.ScopeAdmin)
}
