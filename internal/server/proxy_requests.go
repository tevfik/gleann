package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/auth"
)

// Request ids in pass-through mode. A client may name a request with X-Request-Id (and a conversation with
// X-Conversation-Id); both go to the upstream LLM server, and the upstream's X-Request-Id comes back. The proxy
// tracks its pass-through requests by id: a second request with an id that is still in flight is refused (409),
// and POST /stop?id=<id> stops one request: the work the proxy still does for it (search, building the context)
// is cancelled, or the upstream is asked to stop it. A client that closes its connection while the request runs
// upstream also gets the upstream stopped (best effort).

// requestIDPattern is what an X-Request-Id may look like.
var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// errRequestStopped is the cancellation cause of a request stopped through POST /stop (a closed client connection
// has another cause, so it never counts as a stop).
var errRequestStopped = errors.New("request stopped")

// statusRequestStopped answers a request that was stopped before it reached the upstream.
const statusRequestStopped = 499

// Defaults for retrying a stop the upstream answered with 404 (the request was not admitted yet): about two
// seconds in total.
const (
	defaultStopRetries   = 4
	defaultStopRetryWait = 500 * time.Millisecond
)

// passthroughRequest is one pass-through request in flight.
type passthroughRequest struct {
	indexNames []string
	cancel     context.CancelCauseFunc
	// upstream is the LLM server the request was admitted for. Its stop (POST /stop?id=, or a client that goes
	// away) goes there, whatever the configuration says by then.
	upstream resolvedUpstream

	mu        sync.Mutex
	forwarded bool // the request went on to the upstream; only the upstream can stop it now
	stopped   bool // POST /stop cancelled the proxy's own work
	stopSent  bool // POST /stop already asked the upstream to stop it
}

// markStopSent records that an explicit stop went to the upstream.
func (p *passthroughRequest) markStopSent() {
	p.mu.Lock()
	p.stopSent = true
	p.mu.Unlock()
}

// goneUpstream reports whether the request ran upstream and was not stopped explicitly (a client that went away
// then leaves a generation to stop).
func (p *passthroughRequest) goneUpstream() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.forwarded && !p.stopSent
}

// markForwarded records that the request goes to the upstream. It is false when a stop got there first.
func (p *passthroughRequest) markForwarded() bool {
	if p == nil {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return false
	}
	p.forwarded = true
	return true
}

// abort ends the proxy's request for this id whatever phase it is in: the context the search and the upstream call
// run on is cancelled, so the client's reply ends with the stopped status (or, when the answer is already
// streaming, simply ends).
func (p *passthroughRequest) abort() {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	p.cancel(errRequestStopped)
}

// stop cancels the proxy's own work for the request and reports whether it did. A request already sent to the
// upstream is left to the upstream, so the client still receives its final bytes.
func (p *passthroughRequest) stop() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.forwarded {
		return false
	}
	p.stopped = true
	p.cancel(errRequestStopped)
	return true
}

// inflightRequests holds the pass-through requests that carry an id. The zero value is ready to use.
type inflightRequests struct {
	mu sync.Mutex
	m  map[string]*passthroughRequest
}

// add registers p under id; it is false when the id is already in flight.
func (f *inflightRequests) add(id string, p *passthroughRequest) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, dup := f.m[id]; dup {
		return false
	}
	if f.m == nil {
		f.m = map[string]*passthroughRequest{}
	}
	f.m[id] = p
	return true
}

func (f *inflightRequests) get(id string) *passthroughRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m[id]
}

// remove drops id when it still belongs to p.
func (f *inflightRequests) remove(id string, p *passthroughRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m[id] == p {
		delete(f.m, id)
	}
}

// requestIDFromHeader returns the X-Request-Id of r ("" when absent) or an error when it is malformed.
func requestIDFromHeader(r *http.Request) (string, error) {
	vals := r.Header.Values("X-Request-Id")
	if len(vals) == 0 {
		return "", nil
	}
	if len(vals) > 1 || !requestIDPattern.MatchString(vals[0]) {
		return "", fmt.Errorf("X-Request-Id must match %s", requestIDPattern)
	}
	return vals[0], nil
}

// stopRetryPolicy returns how often and how a stop the upstream does not know yet is retried.
func (s *Server) stopRetryPolicy() (int, func(context.Context) bool) {
	n, wait := s.stopRetryAttempts, s.stopRetryWait
	if n <= 0 {
		n = defaultStopRetries
	}
	if wait == nil {
		wait = func(ctx context.Context) bool {
			t := time.NewTimer(defaultStopRetryWait)
			defer t.Stop()
			select {
			case <-t.C:
				return true
			case <-ctx.Done():
				return false
			}
		}
	}
	return n, wait
}

// handleProxyStop is POST /stop (pass-through mode only).
//
// With an id (?id= or X-Request-Id):
//   - the request is still searching or building its context in the proxy: that work is cancelled and the answer is
//     200 {"stopped":"<id>"}; nothing goes to the upstream, which never saw the request;
//   - otherwise the upstream's POST /stop?id=<id> is called. An upstream that cannot be reached answers 502; a 404
//     for an id the proxy still tracks (the upstream has not admitted it yet, retried a few times over about two
//     seconds first) answers 200 {"stopped":"<id>"}; any other answer, an id unknown to both included, is copied
//     (status and body, as application/json).
//
// Without an id the request is forwarded unchanged (raw query and body) to the upstream's /stop. The upstream is
// the one the request was admitted for; an unknown id, or no id, uses the stop's own X-Gleann-Upstream header (see
// resolveUpstream), else the configured server.
func (s *Server) handleProxyStop(w http.ResponseWriter, r *http.Request) {
	if !s.proxyPassthrough() {
		writeError(w, http.StatusNotFound, "POST /stop is available in proxy_mode passthrough only")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id != "" && !requestIDPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "id must match "+requestIDPattern.String())
		return
	}
	if id == "" {
		var err error
		if id, err = requestIDFromHeader(r); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	// A request in flight is stopped on the server it runs on; the stop's own X-Gleann-Upstream header is not
	// read then. Any other stop (an unknown id, or no id) chooses its server like a chat request.
	var entry *passthroughRequest
	if id != "" {
		entry = s.inflight.get(id)
	}
	var up resolvedUpstream
	if entry != nil {
		up = entry.upstream
	} else {
		var uerr error
		if up, uerr = s.resolveUpstream(r); uerr != nil {
			writeUpstreamError(w, uerr)
			return
		}
	}
	if up.err != nil {
		writeError(w, http.StatusServiceUnavailable, up.err.Error())
		return
	}
	if up.echo != "" {
		w.Header().Set(upstreamHeader, up.echo)
	}
	if id == "" {
		if scope, ok := auth.ScopeFromContext(r.Context()); ok && scope != auth.ScopeAdmin {
			writeError(w, http.StatusForbidden, "POST /stop without request id requires an admin token")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxPassthroughBody+1))
		if err != nil || len(body) > maxPassthroughBody {
			writeError(w, http.StatusBadRequest, "request body unreadable or too large")
			return
		}
		if len(body) == 0 {
			body = nil
		}
		path := "/stop"
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		s.forwardPassthrough(w, r, up, path, body)
		return
	}

	var names []string
	if entry != nil {
		names = entry.indexNames
	} else if h := strings.TrimSpace(r.Header.Get("X-Gleann-Index")); h != "" {
		names = parseIndexFromModel("gleann/" + h)
	}
	if err := s.checkProxyModelAccess(r, names); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if entry != nil && entry.stop() {
		writeJSON(w, http.StatusOK, map[string]string{"stopped": id})
		return
	}

	attempts, wait := s.stopRetryPolicy()
	resp, err := s.sendUpstreamStop(r.Context(), r, up, id, attempts, wait,
		func() bool { return entry != nil && s.inflight.get(id) == entry })
	var bad *badTargetError
	if errors.As(err, &bad) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			writeError(w, http.StatusBadGateway, unreachableMessage(up, err))
		}
		return
	}
	defer resp.Body.Close()
	tracked := entry != nil && s.inflight.get(id) == entry
	if entry != nil {
		// The upstream has been asked (whatever it answered): the proxy's own request for this id ends too, so a
		// stop that is reported never leaves the chat running, and a later client disconnect does not stop it again.
		entry.markStopSent()
		entry.abort()
	}
	if resp.StatusCode == http.StatusNotFound && tracked {
		writeJSON(w, http.StatusOK, map[string]string{"stopped": id})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// sendUpstreamStop calls the upstream's POST /stop?id=<id>. An answer of 404 is retried up to attempts times, with
// wait between the tries, while retry() says the request may still be admitted. The caller closes the response.
func (s *Server) sendUpstreamStop(ctx context.Context, r *http.Request, up resolvedUpstream, id string, attempts int,
	wait func(context.Context) bool, retry func() bool) (*http.Response, error) {
	path := "/stop?id=" + url.QueryEscape(id)
	for i := 0; ; i++ {
		resp, err := s.passthroughRoundTrip(ctx, r, up, path, nil, id)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusNotFound || i >= attempts || !retry() {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if !wait(ctx) {
			return nil, ctx.Err()
		}
	}
}

// stopRequestLater asks the upstream to stop id after the client went away, best effort and without waiting: the
// upstream would otherwise keep generating for nobody. A 404 (the request is not admitted yet) is retried briefly.
// Headers needed after ServeHTTP returns are snapshotted before spawning the goroutine.
func (s *Server) stopRequestLater(r *http.Request, up resolvedUpstream, id string) {
	hdr := make(http.Header, 3)
	for _, k := range []string{"Accept", "X-Request-Id", "X-Conversation-Id"} {
		if v := r.Header.Get(k); v != "" {
			hdr.Set(k, v)
		}
	}
	snapshot := &http.Request{Header: hdr}
	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		attempts, wait := s.stopRetryPolicy()
		resp, err := s.sendUpstreamStop(ctx, snapshot, up, id, attempts, wait, func() bool { return true })
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
	}
	if s.runStopLater != nil {
		s.runStopLater(run)
		return
	}
	s.goBackground(run)
}
