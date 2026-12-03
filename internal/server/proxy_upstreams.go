package server

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A pass-through request may name another LLM server with X-Gleann-Upstream: <base URL>, for example when several
// machines each serve a model. The allowlist (proxy_upstreams, or GLEANN_PROXY_UPSTREAMS) is the whole boundary:
// the header is matched on its canonical form (gleann.CanonicalUpstream) by string equality, never by prefix, and
// the request goes to the allowlist's own string, never to the raw header. The configured LLM server is always
// allowed and keeps its API key; no other server gets a key or any Authorization header. Redirects are never
// followed. The server a request uses is recorded when it is admitted, so its stop goes to the same one.

const upstreamHeader = "X-Gleann-Upstream"

// resolvedUpstream is the LLM server one pass-through request goes to.
type resolvedUpstream struct {
	base string // base URL without /v1
	key  string // API key; only the configured server has one
	echo string // canonical value for the X-Gleann-Upstream response header; "" when the request named no upstream
	alt  bool   // an allowlisted server other than the configured one
	err  error  // the configured server has no endpoint (a request that names an allowlisted server does not need one)
}

// upstreamError is a refused X-Gleann-Upstream header with the status to answer.
type upstreamError struct {
	status int
	msg    string
}

func (e *upstreamError) Error() string { return e.msg }

// upstreamHeaderValue returns the trimmed X-Gleann-Upstream value; present is false when the header is absent or
// blank. More than one header line is an error.
func upstreamHeaderValue(r *http.Request) (value string, present bool, err error) {
	vals := r.Header.Values(upstreamHeader)
	switch len(vals) {
	case 0:
		return "", false, nil
	case 1:
		v := strings.TrimSpace(vals[0])
		return v, v != "", nil
	}
	return "", true, &upstreamError{http.StatusBadRequest, "invalid " + upstreamHeader + ": send the header once"}
}

// resolveUpstream picks the LLM server for r from its X-Gleann-Upstream header. Every pass-through route that
// sends something to an LLM server must use it.
//
//   - no header, or a blank one: the configured server (up.err is set when it has no endpoint);
//   - the configured server's canonical URL: the configured server, with its key, even when proxy_upstreams is empty;
//   - a URL on the allowlist: that server, without a key;
//   - a malformed header, or more than one: 400; any other URL: 403.
func (s *Server) resolveUpstream(r *http.Request) (resolvedUpstream, error) {
	raw, present, err := upstreamHeaderValue(r)
	if err != nil {
		return resolvedUpstream{}, err
	}
	base, key, cerr := s.passthroughUpstream()
	if !present {
		return resolvedUpstream{base: base, key: key, err: cerr}, nil
	}
	canon, err := gleann.CanonicalUpstream(raw)
	if err != nil {
		return resolvedUpstream{}, &upstreamError{http.StatusBadRequest, "invalid " + upstreamHeader + ": " + err.Error()}
	}
	// The configured server is matched on its own canonical form; one whose URL carries a path has none, so a
	// header cannot name it (its bare origin must then be on the allowlist, and gets no key).
	if cerr == nil {
		if cc, err := gleann.CanonicalUpstream(base); err == nil && cc == canon {
			return resolvedUpstream{base: base, key: key, echo: canon}, nil
		}
	}
	for _, a := range s.allowedUpstreams() {
		if a == canon {
			return resolvedUpstream{base: a, echo: canon, alt: true}, nil
		}
	}
	return resolvedUpstream{}, &upstreamError{http.StatusForbidden,
		upstreamHeader + " " + canon + " is not an allowed upstream (proxy_upstreams)"}
}

// allowedUpstreams returns the canonical allowlist (GLEANN_PROXY_UPSTREAMS replaces proxy_upstreams). It is built
// for every request from the running config, so edits apply at once and entries that never passed the save-time
// check are dropped here; each distinct refused entry is logged once.
func (s *Server) allowedUpstreams() []string {
	allowed, refused := gleann.ProxyUpstreams(os.Getenv("GLEANN_PROXY_UPSTREAMS"), s.cfg().ProxyUpstreams)
	for _, w := range upstreamWarnings(refused) {
		s.warnUpstreamOnce(w)
	}
	return allowed
}

// upstreamWarnings lists one warning per refused proxy_upstreams entry (never the raw value).
func upstreamWarnings(refused map[string]error) []string {
	var out []string
	for name, err := range refused {
		out = append(out, fmt.Sprintf("proxy_upstreams: %s skipped: %v", name, err))
	}
	sort.Strings(out)
	return out
}

// proxyUpstreamWarnings lists the warnings for the start-up log.
func (s *Server) proxyUpstreamWarnings() []string {
	_, refused := gleann.ProxyUpstreams(os.Getenv("GLEANN_PROXY_UPSTREAMS"), s.cfg().ProxyUpstreams)
	return upstreamWarnings(refused)
}

func (s *Server) warnUpstreamOnce(msg string) {
	s.upstreamWarnMu.Lock()
	seen := s.upstreamWarned[msg]
	if !seen {
		if s.upstreamWarned == nil {
			s.upstreamWarned = map[string]bool{}
		}
		s.upstreamWarned[msg] = true
	}
	s.upstreamWarnMu.Unlock()
	if !seen {
		log.Printf("WARNING: %s", msg)
	}
}

// refuseUpstreamHeaderInDefaultMode answers 400 when a request that only pass-through mode can honour names an
// upstream; the default proxy would answer from the wrong model. It reports whether it answered.
func refuseUpstreamHeaderInDefaultMode(w http.ResponseWriter, r *http.Request) bool {
	for _, v := range r.Header.Values(upstreamHeader) {
		if strings.TrimSpace(v) != "" {
			writeError(w, http.StatusBadRequest, upstreamHeader+" works in proxy_mode passthrough only")
			return true
		}
	}
	return false
}

// refuseAlternateAddress reports addresses that are never a legitimate LLM server for a host name on the
// allowlist: link-local (cloud metadata services), unspecified, 0.0.0.0/8 and multicast, also when an IPv4 address
// of those kinds is embedded in an IPv6 one (IPv4-mapped, IPv4-compatible, NAT64 64:ff9b::/96, SIIT
// ::ffff:0:0:0/96, 6to4 2002::/16; the local-use NAT64 prefix 64:ff9b:1::/48 is refused whole). Loopback and
// private ranges stay allowed.
func refuseAlternateAddress(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return refuseAddr(a.Unmap())
}

func refuseAddr(a netip.Addr) bool {
	if a.Is4() {
		return a.As4()[0] == 0 || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsMulticast()
	}
	if a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() {
		return true
	}
	b := a.As16()
	v4 := func(x []byte) bool { return refuseAddr(netip.AddrFrom4([4]byte{x[0], x[1], x[2], x[3]})) }
	zeros := func(x []byte) bool {
		for _, c := range x {
			if c != 0 {
				return false
			}
		}
		return true
	}
	switch {
	case b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && b[4] == 0 && b[5] == 0 && zeros(b[6:12]):
		return v4(b[12:]) // 64:ff9b::/96
	case b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && b[4] == 0 && b[5] == 1:
		return true // 64:ff9b:1::/48
	case zeros(b[:12]) && a != netip.IPv6Loopback():
		return v4(b[12:]) // ::a.b.c.d (IPv4-compatible)
	case zeros(b[:8]) && b[8] == 0xff && b[9] == 0xff && b[10] == 0 && b[11] == 0:
		return v4(b[12:]) // ::ffff:0:a.b.c.d (SIIT)
	case b[0] == 0x20 && b[1] == 0x02:
		return v4(b[2:6]) // 6to4
	}
	return false
}

// alternateDialContext resolves a host name when it dials, refuses addresses refuseAlternateAddress names and
// dials the vetted address, so a name that changes its answer cannot reach them. An IP literal (which the
// operator wrote on the allowlist) is dialled as it is.
func alternateDialContext(lookup func(ctx context.Context, host string) ([]net.IPAddr, error)) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if net.ParseIP(host) != nil {
			return dialer.DialContext(ctx, network, addr)
		}
		ips, err := lookup(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no addresses for host %q", host)
		}
		for _, ip := range ips {
			if refuseAlternateAddress(ip.IP) {
				return nil, fmt.Errorf("refusing to connect to %q: resolves to address %s", host, ip.IP)
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

// upstreamTransport is the transport for servers other than the configured one: no environment proxy (a proxy
// would hide the address the dial guard sees), a vetting dialer, and no overall or response timeout because
// answers stream. Like http.Transport.RoundTrip it never follows redirects.
type upstreamTransport struct {
	mu     sync.Mutex
	rt     *http.Transport
	lookup func(ctx context.Context, host string) ([]net.IPAddr, error) // nil: the system resolver
}

func (t *upstreamTransport) get() *http.Transport {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rt == nil {
		lookup := t.lookup
		if lookup == nil {
			lookup = net.DefaultResolver.LookupIPAddr
		}
		t.rt = &http.Transport{
			Proxy:                 nil,
			DialContext:           alternateDialContext(lookup),
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	return t.rt
}

func (t *upstreamTransport) closeIdle() {
	t.mu.Lock()
	rt := t.rt
	t.mu.Unlock()
	if rt != nil {
		rt.CloseIdleConnections()
	}
}

// unreachableMessage is what a client is told when the LLM server cannot be reached. For another server than the
// configured one the cause (internal addresses and ports) goes to the log only.
func unreachableMessage(up resolvedUpstream, err error) string {
	if up.alt {
		log.Printf("proxy: upstream %s unreachable: %v", up.echo, err)
		return "LLM server unreachable"
	}
	return fmt.Sprintf("LLM server unreachable: %v", err)
}
