package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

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
	v := normURL(q.BaseURL)
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("reranker_config.base_url must be an http(s) URL, got %q", q.BaseURL)
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("reranker_config.base_url must not include credentials, query string, or fragment")
	}
	if rc.BaseURL != "" && normURL(rc.BaseURL) == v {
		return nil // the configured server: nothing to override
	}
	if !admin {
		return errors.New("reranker_config.base_url must be the configured rerank_url unless the token has admin scope")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && refuseAlternateAddress(ip) {
		return fmt.Errorf("reranker_config.base_url refuses restricted address %s", ip)
	}
	rc.BaseURL = v
	rc.Provider = gleann.RerankerLlamacpp
	rc.APIKey = ""
	rc.Transport = rerankGuardedTransport
	return nil
}

// rerankGuardedTransport vets resolved destination IPs for request-supplied
// reranker_config.base_url targets, blocking link-local / cloud metadata /
// 0.0.0.0/8 / multicast / IPv6-transition metadata while permitting loopback
// for local rerankers (llama-server, TEI, Ollama).
var rerankGuardedTransport = &http.Transport{
	Proxy: nil,
	DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip, perr := netip.ParseAddr(host); perr == nil {
			if refuseAddr(ip.Unmap()) {
				return nil, fmt.Errorf("refusing to connect to restricted address %s", ip)
			}
			return (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no addresses for host %q", host)
		}
		for _, ip := range ips {
			if refuseAlternateAddress(ip.IP) {
				return nil, fmt.Errorf("refusing to connect to %q: resolves to restricted address %s", host, ip.IP)
			}
		}
		var lastErr error
		d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		for _, ip := range ips {
			conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	},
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
