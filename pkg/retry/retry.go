// Package retry provides exponential-backoff retry for transient errors.
//
//	err := retry.Do(ctx, retry.DefaultPolicy(), func() error {
//	    return callFlakeyService()
//	})
package retry

import (
	"context"
	"errors"
	"math/rand"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/netutil"
)

// Policy defines retry behaviour.
type Policy struct {
	// MaxAttempts is the total number of attempts (1 = no retry).
	MaxAttempts int
	// Base is the initial delay before the second attempt.
	Base time.Duration
	// MaxDelay caps each individual sleep.
	MaxDelay time.Duration
	// JitterFrac adds random jitter ∈ [0, JitterFrac*delay].
	JitterFrac float64
	// GiveUp, when set, is asked about every failed attempt; true stops the
	// retries at once and returns that error. Interactive callers use it to
	// not wait on a server that is plainly not there (see IsUnreachable).
	GiveUp func(error) bool
}

// InteractivePolicy returns a policy for a call a person is waiting for (a
// search query): one quick retry for a hiccup, and no retry at all when the
// server is unreachable (IsUnreachable). Builds keep DefaultPolicy.
func InteractivePolicy() Policy {
	return Policy{
		MaxAttempts: 2,
		Base:        150 * time.Millisecond,
		MaxDelay:    150 * time.Millisecond,
		GiveUp:      IsUnreachable,
	}
}

// DefaultPolicy returns a sensible policy for LLM / embedding API calls:
// 3 attempts with exponential back-off starting at 1 s, capping at 30 s.
func DefaultPolicy() Policy {
	return Policy{
		MaxAttempts: 3,
		Base:        1 * time.Second,
		MaxDelay:    30 * time.Second,
		JitterFrac:  0.25,
	}
}

// AggressivePolicy returns a policy for batch embedding where failures are
// more likely due to GPU memory pressure (5 attempts, longer back-off).
func AggressivePolicy() Policy {
	return Policy{
		MaxAttempts: 5,
		Base:        2 * time.Second,
		MaxDelay:    60 * time.Second,
		JitterFrac:  0.3,
	}
}

// Do calls fn up to p.MaxAttempts times, sleeping between attempts.
// It stops immediately if:
//   - fn returns nil (success)
//   - fn returns a non-retryable error (see IsRetryable)
//   - ctx is cancelled
func Do(ctx context.Context, p Policy, fn func() error) error {
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < p.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		lastErr = fn()
		if lastErr == nil {
			return nil
		}
		if !IsRetryable(lastErr) || (p.GiveUp != nil && p.GiveUp(lastErr)) {
			return lastErr
		}
		if attempt == p.MaxAttempts-1 {
			break // don't sleep after final attempt
		}

		delay := p.Base * (1 << uint(attempt)) // 1s, 2s, 4s, …
		if delay > p.MaxDelay {
			delay = p.MaxDelay
		}
		if p.JitterFrac > 0 {
			jitter := time.Duration(float64(delay) * p.JitterFrac * rand.Float64())
			delay += jitter
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return lastErr
}

// IsRetryable reports whether err is worth retrying.
// Returns false for context cancellation, bad-request style errors, etc.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	// Context cancellation/deadline is not retryable — the caller gave up.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true // allow retry if deadline is from the server, not from the request
	}

	// Network-level transient errors. A refused connection (provider
	// restarting) is matched by errno, so Windows' wording counts too.
	if netutil.IsConnectionRefused(err) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return true
		}
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return true
		}
		// connection refused / reset — provider restarting.
		inner := strings.ToLower(urlErr.Error())
		if strings.Contains(inner, "connection refused") ||
			strings.Contains(inner, "connection reset") ||
			eofRE.MatchString(inner) ||
			strings.Contains(inner, "broken pipe") {
			return true
		}
	}

	// An HTTP status decides on its own: the text around it holds an address
	// and a response body, where "500" may be part of a port and "timeout"
	// part of an explanation of a 400.
	if code, ok := httpStatus(err); ok {
		return transientStatus(code)
	}

	msg := strings.ToLower(err.Error())
	for _, token := range []string{
		"service unavailable", "bad gateway", "internal server error",
		"too many requests", "rate limit",
		"connection refused", "connection reset",
		"broken pipe", "timeout", "deadline exceeded",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return eofRE.MatchString(msg)
}

// IsUnreachable reports whether err means the server cannot be reached at all
// and waiting will not change that within a query's patience: a refused
// connection (nothing listens), no route to the host or network, or a host
// name that does not resolve. A timeout is not unreachable (the server may
// just be slow) and neither is an HTTP error status.
func IsUnreachable(err error) bool {
	if err == nil {
		return false
	}
	if netutil.IsConnectionRefused(err) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return !dnsErr.IsTimeout
	}
	return netutil.IsHostUnreachable(err) || strings.Contains(strings.ToLower(err.Error()), "no such host")
}

// statusRE finds the HTTP status our providers put in an error: "returned
// 503: ...", but not the count in "returned 384 vectors for 400 texts".
var statusRE = regexp.MustCompile(`returned (\d{3})(?:$|[^\w\s]|\s+[^\w\s]|\s+[A-Z])`)

// eofRE matches EOF as a word of its own in a lower-cased message.
var eofRE = regexp.MustCompile(`\beof\b`)

// httpStatus returns the HTTP status err's text reports, if it has one.
func httpStatus(err error) (int, bool) {
	m := statusRE.FindStringSubmatch(err.Error())
	if m == nil {
		return 0, false
	}
	code, _ := strconv.Atoi(m[1])
	return code, true
}

// transientStatus reports whether a request refused with code may succeed later.
func transientStatus(code int) bool {
	return code >= 500 || code == 429 || code == 408
}

// IsAvailabilityFailure reports whether err says the server is down or too
// slow, as opposed to refusing one request: unreachable (IsUnreachable), a
// timeout or deadline, a connection that was cut, or an HTTP 5xx, 429 or 408.
// A 400, 401, 403 or 404, and errors that carry no sign of either, are not:
// one bad query must not mark a working embedding server as down.
//
// Any context.DeadlineExceeded counts, so a caller whose own context ended
// must check ctx.Err() first and treat that as no verdict; only a deadline the
// caller set on the call itself (a per-query timeout) is a failure of the server.
func IsAvailabilityFailure(err error) bool {
	if err == nil {
		return false
	}
	if IsUnreachable(err) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	// An HTTP status, when the error has one, decides on its own (a port
	// number or a body must not).
	if code, ok := httpStatus(err); ok {
		return transientStatus(code)
	}
	msg := strings.ToLower(err.Error())
	for _, token := range []string{"connection reset", "broken pipe", "unexpected eof", "timeout", "deadline exceeded", "server closed idle connection"} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return strings.HasSuffix(msg, ": eof") || msg == "eof"
}
