// Package server — webhook URL validation (SSRF defense).
//
// Webhooks are user-registered POST targets fired by background events.
// Without validation, an attacker with API access could register
// `http://169.254.169.254/...` (AWS metadata) or any internal-network
// URL and use gleann as an SSRF proxy.
//
// validateWebhookURL enforces:
//   - scheme must be http or https
//   - hostname must resolve to a non-loopback, non-link-local,
//     non-private address (unless GLEANN_WEBHOOK_ALLOW_PRIVATE=1)
//
// The DNS resolution check is best-effort; webhooks that resolve only
// at fire time are still subject to host-level egress controls.
package server

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

// errInvalidWebhookURL is returned for malformed or disallowed targets.
var errInvalidWebhookURL = errors.New("invalid webhook URL")

// webhookLookupIP is a seam for offline tests.
var webhookLookupIP = net.LookupIP

// validateWebhookURL parses and validates a user-supplied webhook URL.
// Returns nil for safe URLs, a descriptive error otherwise.
func validateWebhookURL(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return fmt.Errorf("%w: empty url", errInvalidWebhookURL)
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: %v", errInvalidWebhookURL, err)
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		// ok
	default:
		return fmt.Errorf("%w: scheme %q not allowed (use http or https)", errInvalidWebhookURL, u.Scheme)
	}

	if u.Host == "" {
		return fmt.Errorf("%w: missing host", errInvalidWebhookURL)
	}

	// Opt-out for trusted internal deployments.
	if os.Getenv("GLEANN_WEBHOOK_ALLOW_PRIVATE") == "1" {
		return nil
	}

	host := u.Hostname()
	// Resolve and reject if any resolved IP is in a restricted range.
	ips, err := webhookLookupIP(host)
	if err != nil {
		// Unresolvable hosts are rejected to be safe; operators that need
		// late-binding targets can set GLEANN_WEBHOOK_ALLOW_PRIVATE=1.
		return fmt.Errorf("%w: cannot resolve host %q: %v", errInvalidWebhookURL, host, err)
	}
	for _, ip := range ips {
		if isRestrictedIP(ip) {
			return fmt.Errorf("%w: host %q resolves to restricted address %s (set GLEANN_WEBHOOK_ALLOW_PRIVATE=1 to override)", errInvalidWebhookURL, host, ip)
		}
	}
	return nil
}

// isRestrictedIP returns true for loopback, link-local, private, CGNAT
// (100.64.0.0/10), 0.0.0.0/8, unspecified, multicast, or IPv6-embedded IPv4
// transition addresses — i.e. anything that should not be reachable from a
// public webhook target.
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

func isRestrictedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	if refuseAddr(a) || a.IsLoopback() || a.IsPrivate() {
		return true
	}
	if a.Is4() && cgnatPrefix.Contains(a) {
		return true
	}
	// Also reject CGNAT / private / loopback embedded inside IPv6 transition ranges.
	if a.Is6() {
		b := a.As16()
		checkV4 := func(x []byte) bool {
			v4 := netip.AddrFrom4([4]byte{x[0], x[1], x[2], x[3]})
			return refuseAddr(v4) || v4.IsLoopback() || v4.IsPrivate() || cgnatPrefix.Contains(v4)
		}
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
			return checkV4(b[12:]) // 64:ff9b::/96
		case zeros(b[:12]) && a != netip.IPv6Loopback():
			return checkV4(b[12:]) // ::a.b.c.d
		case zeros(b[:8]) && b[8] == 0xff && b[9] == 0xff && b[10] == 0 && b[11] == 0:
			return checkV4(b[12:]) // ::ffff:0:a.b.c.d
		case b[0] == 0x20 && b[1] == 0x02:
			return checkV4(b[2:6]) // 6to4
		}
	}
	return false
}
