package gleann

import (
	"fmt"
	"net/http"
	"net/textproto"
	"strings"
)

// proxyAlwaysCopiedHeaders are the upstream response headers pass-through mode always returns to the client.
var proxyAlwaysCopiedHeaders = []string{"Content-Type", "Cache-Control", "X-Request-Id"}

// ProxyAlwaysCopiedHeaders returns the response headers pass-through mode always copies from the upstream.
func ProxyAlwaysCopiedHeaders() []string {
	return append([]string(nil), proxyAlwaysCopiedHeaders...)
}

// CheckProxyResponseHeader reports why name cannot be listed in proxy_response_headers: it is not a valid header
// name, or it is one of the headers the proxy must never relay (hop-by-hop headers, Set-Cookie, Content-Length,
// Access-Control-*, X-Gleann-*, WWW-Authenticate and the redirecting Location, Content-Location and Refresh).
func CheckProxyResponseHeader(name string) error {
	n := strings.TrimSpace(name)
	if n == "" || !validHeaderToken(n) {
		return fmt.Errorf("%q is not a valid HTTP header name", name)
	}
	c := http.CanonicalHeaderKey(n)
	switch c {
	case "Connection", "Keep-Alive", "Transfer-Encoding", "Upgrade", "Te", "Trailer", "Proxy-Connection":
		return fmt.Errorf("%s is a hop-by-hop header and cannot be copied", c)
	case "Set-Cookie", "Set-Cookie2":
		return fmt.Errorf("%s cannot be copied from the upstream", c)
	case "Content-Length":
		return fmt.Errorf("Content-Length cannot be copied (the proxy streams the body)")
	case "Www-Authenticate":
		return fmt.Errorf("WWW-Authenticate cannot be copied from the upstream")
	case "Location", "Content-Location", "Refresh":
		return fmt.Errorf("%s could redirect a browser client and cannot be copied from the upstream", c)
	}
	if strings.HasPrefix(c, "Proxy-") {
		return fmt.Errorf("%s is a hop-by-hop header and cannot be copied", c)
	}
	if strings.HasPrefix(c, "X-Gleann-") {
		return fmt.Errorf("%s is one of gleann's own response headers and cannot be copied", c)
	}
	if strings.HasPrefix(c, "Access-Control-") {
		return fmt.Errorf("%s is set by the server's CORS handling and cannot be copied", c)
	}
	return nil
}

func validHeaderToken(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", b) >= 0:
		default:
			return false
		}
	}
	return true
}

// SplitProxyResponseHeaders turns "a, b" into [a b], dropping empty entries.
func SplitProxyResponseHeaders(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ProxyResponseHeaders returns the extra upstream response headers pass-through mode copies, in canonical form
// without duplicates and without the always-copied ones: GLEANN_PROXY_RESPONSE_HEADERS (comma-separated) when it
// names any header, else proxy_response_headers. A refused entry (see CheckProxyResponseHeader) is skipped and
// returned in refused with the reason, so callers can warn about it.
func ProxyResponseHeaders(env string, cfg []string) (names []string, refused map[string]error) {
	list := cfg
	if e := SplitProxyResponseHeaders(env); len(e) > 0 {
		list = e
	}
	seen := map[string]bool{}
	for _, h := range proxyAlwaysCopiedHeaders {
		seen[textproto.CanonicalMIMEHeaderKey(h)] = true
	}
	for _, raw := range list {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if err := CheckProxyResponseHeader(raw); err != nil {
			if refused == nil {
				refused = map[string]error{}
			}
			refused[raw] = err
			continue
		}
		c := http.CanonicalHeaderKey(raw)
		if !seen[c] {
			seen[c] = true
			names = append(names, c)
		}
	}
	return names, refused
}
