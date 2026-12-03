package gleann

import (
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// MaxProxyUpstreams is the most entries proxy_upstreams may hold.
const MaxProxyUpstreams = 64

// CanonicalUpstream returns the canonical form of an LLM server's base URL, "scheme://host[:port]", or the reason it
// is refused. The form is what pass-through requests are matched on (X-Gleann-Upstream against proxy_upstreams),
// so it is strict: only http and https; no user name or password, query, fragment or path other than "/" and
// "/v1" (both dropped); the scheme and host lower-cased; a trailing dot on a host name dropped; the default port
// (80, 443) dropped and other ports without leading zeros; an IPv6 literal compressed and bracketed. A host name
// must be ASCII (use the xn-- form of an internationalised name), and a host that looks like a number must be a
// plain dotted quad (127.1, 0x7f.0.0.1 and 2130706433 are refused). Reasons never repeat the value.
func CanonicalUpstream(raw string) (string, error) {
	raw = strings.Trim(raw, " ")
	if raw == "" {
		return "", fmt.Errorf("empty URL")
	}
	for i := 0; i < len(raw); i++ {
		if b := raw[i]; b < 0x20 || b == 0x7f || b == ' ' {
			return "", fmt.Errorf("control characters and spaces are not allowed")
		}
	}
	for _, c := range `\@?#` {
		if strings.ContainsRune(raw, c) {
			return "", fmt.Errorf("a user name, query, fragment or backslash is not allowed (expected scheme://host[:port])")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("not a valid URL (expected scheme://host[:port])")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("the scheme must be http or https (expected scheme://host[:port])")
	}
	if u.Opaque != "" || u.Host == "" {
		return "", fmt.Errorf("a host is required (expected scheme://host[:port])")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("a user name, query or fragment is not allowed")
	}
	p := strings.TrimSuffix(u.Path, "/")
	p = strings.TrimSuffix(p, "/v1")
	if p != "" || (u.RawPath != "" && u.RawPath != u.Path) {
		return "", fmt.Errorf("a path is not allowed, only the server's base URL (optionally ending in /v1)")
	}

	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", fmt.Errorf("a host is required")
	}
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 {
			return "", fmt.Errorf("a host name must be ASCII (use the punycode, xn--, form)")
		}
	}
	if strings.ContainsRune(host, '%') {
		return "", fmt.Errorf("an IPv6 zone or escaped host is not allowed")
	}
	if strings.ContainsRune(host, ':') {
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" || !addr.Is6() {
			return "", fmt.Errorf("not a valid IPv6 address")
		}
		host = "[" + addr.String() + "]"
	} else {
		host = strings.TrimSuffix(host, ".")
		if host == "" || len(host) > 253 {
			return "", fmt.Errorf("not a valid host name")
		}
		for _, label := range strings.Split(host, ".") {
			if label == "" || len(label) > 63 {
				return "", fmt.Errorf("not a valid host name")
			}
			for i := 0; i < len(label); i++ {
				b := label[i]
				if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
					return "", fmt.Errorf("not a valid host name")
				}
			}
		}
		if numericLooking(host[strings.LastIndexByte(host, '.')+1:]) {
			addr, err := netip.ParseAddr(host)
			if err != nil || !addr.Is4() {
				return "", fmt.Errorf("an IPv4 address must be a plain dotted quad (a.b.c.d)")
			}
			host = addr.String()
		}
	}

	port := u.Port()
	if port != "" {
		for i := 0; i < len(port); i++ {
			if port[i] < '0' || port[i] > '9' {
				return "", fmt.Errorf("the port must be a number from 1 to 65535")
			}
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("the port must be a number from 1 to 65535")
		}
		if (scheme == "http" && n == 80) || (scheme == "https" && n == 443) {
			port = ""
		} else {
			port = strconv.Itoa(n)
		}
	}
	out := scheme + "://" + host
	if port != "" {
		out += ":" + port
	}
	return out, nil
}

// numericLooking reports whether a host's last label is all digits or a 0x-prefixed hex number, which some
// resolvers read as part of an IPv4 address.
func numericLooking(label string) bool {
	if label == "" {
		return false
	}
	if len(label) > 2 && (label[:2] == "0x" || label[:2] == "0X") {
		for i := 2; i < len(label); i++ {
			c := label[i]
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
		return true
	}
	if label == "0x" || label == "0X" {
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}

// RedactUpstream describes a configured entry for messages and logs: only scheme://host[:port] (what the entry
// names), never a user name, password, path, query or fragment, or a placeholder when it does not parse. The value
// is never echoed raw.
func RedactUpstream(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme == "" || len(u.Host) > 255 {
		return "(unparseable value)"
	}
	return strings.ToLower(u.Scheme) + "://" + u.Host
}

// SplitProxyUpstreams turns "a, b" into [a b], dropping empty entries.
func SplitProxyUpstreams(s string) []string {
	return SplitProxyResponseHeaders(s)
}

// NormalizeProxyUpstreams validates a proxy_upstreams list for saving: every entry is made canonical (see
// CanonicalUpstream) and duplicates are dropped. The first bad entry fails the whole list, named without its
// password; so does a list longer than MaxProxyUpstreams.
func NormalizeProxyUpstreams(list []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range list {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		c, err := CanonicalUpstream(raw)
		if err != nil {
			return nil, fmt.Errorf("proxy_upstreams entry %s: %w", RedactUpstream(raw), err)
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if len(out) > MaxProxyUpstreams {
		return nil, fmt.Errorf("proxy_upstreams holds %d servers; at most %d are allowed", len(out), MaxProxyUpstreams)
	}
	return out, nil
}

// ProxyUpstreams returns the alternate LLM servers pass-through requests may name: GLEANN_PROXY_UPSTREAMS
// (comma-separated) when it names any, else proxy_upstreams, in canonical form without duplicates. An entry that
// is refused (or beyond MaxProxyUpstreams) is skipped and returned in refused, keyed by the redacted value, with
// the reason, so callers can warn about it. It is used for every request, because POST /api/config, a hand-edited
// file and the environment do not pass the check made when the setting is saved.
func ProxyUpstreams(env string, cfg []string) (allowed []string, refused map[string]error) {
	list := cfg
	if e := SplitProxyUpstreams(env); len(e) > 0 {
		list = e
	}
	seen := map[string]bool{}
	for _, raw := range list {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		c, err := CanonicalUpstream(raw)
		if err == nil && !seen[c] && len(allowed) >= MaxProxyUpstreams {
			err = fmt.Errorf("more than %d entries", MaxProxyUpstreams)
		}
		if err != nil {
			if refused == nil {
				refused = map[string]error{}
			}
			refused[RedactUpstream(raw)] = err
			continue
		}
		if !seen[c] {
			seen[c] = true
			allowed = append(allowed, c)
		}
	}
	return allowed, refused
}
