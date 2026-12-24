// Package server — request-level timeout middleware.
//
// Injects a context deadline per request based on the path.
// This ensures the server stops work and returns 504 when a slow LLM
// or embedding provider hangs indefinitely.
//
// Defaults (overridable via env vars):
//
//	GLEANN_TIMEOUT_ASK_S    — seconds for /*/ask endpoints    (default 300 = 5 min)
//	GLEANN_TIMEOUT_SEARCH_S — seconds for /*/search endpoints (default 30)
//	GLEANN_TIMEOUT_BUILD_S  — seconds for /*/build endpoints and the others that build an index (upload,
//	                          index-path, update)                (default 600 = 10 min)
//	GLEANN_TIMEOUT_DEFAULT_S — seconds for all other paths    (default 60)
package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// timeoutConfig holds the resolved timeout durations.
type timeoutConfig struct {
	ask    time.Duration
	search time.Duration
	build  time.Duration
	dflt   time.Duration
}

// globalTimeouts is read once at startup.
var globalTimeouts = newTimeoutConfig()

func newTimeoutConfig() timeoutConfig {
	tc := timeoutConfig{
		ask:    5 * time.Minute,
		search: 30 * time.Second,
		build:  10 * time.Minute,
		dflt:   60 * time.Second,
	}
	if v := envSeconds("GLEANN_TIMEOUT_ASK_S"); v > 0 {
		tc.ask = time.Duration(v) * time.Second
	}
	if v := envSeconds("GLEANN_TIMEOUT_SEARCH_S"); v > 0 {
		tc.search = time.Duration(v) * time.Second
	}
	if v := envSeconds("GLEANN_TIMEOUT_BUILD_S"); v > 0 {
		tc.build = time.Duration(v) * time.Second
	}
	if v := envSeconds("GLEANN_TIMEOUT_DEFAULT_S"); v > 0 {
		tc.dflt = time.Duration(v) * time.Second
	}
	return tc
}

// httpWriteTimeout is the net/http write timeout for the listener. A handler that
// builds an index writes its response only when the build is done, so the write
// timeout must outlast the build limit: max(30 min, build limit + 5 min). An
// upload may also wait for its document plugin to start, up to three times
// (see uploadStartBudget), on top of the build limit; startBudget is that wait.
func (tc timeoutConfig) httpWriteTimeout(startBudget time.Duration) time.Duration {
	const floor = 30 * time.Minute
	if d := tc.build + startBudget + 5*time.Minute; d > floor {
		return d
	}
	return floor
}

// uploadStartBudget is the time an upload may spend waiting for a document
// plugin to start, on top of the build limit: the start timeout three times
// (the first wait, the upload's one retry, and the wait of a restart after the
// plugin died mid-request), capped so that a mistyped huge value cannot switch
// the deadline off.
func uploadStartBudget(start time.Duration) time.Duration {
	const maxStart = 30 * time.Minute
	if start > maxStart {
		start = maxStart
	}
	return 3 * start
}

func envSeconds(key string) int {
	v := os.Getenv(key)
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// pickTimeout returns the appropriate timeout for the request path.
func pickTimeout(path string) time.Duration {
	switch {
	case strings.HasSuffix(path, "/ask") || strings.Contains(path, "/chat/completions") || path == "/a2a/v1/message:send":
		return globalTimeouts.ask
	case strings.HasSuffix(path, "/search") || path == "/api/search":
		return globalTimeouts.search
	case strings.HasSuffix(path, "/build") || strings.HasSuffix(path, "/upload") ||
		strings.HasSuffix(path, "/index-path") || strings.HasSuffix(path, "/update") ||
		path == "/mcp":
		// These build or rebuild an index synchronously, like /build (an upload of a long PDF takes minutes).
		// Individual MCP tools are additionally bounded by timeoutConfig.mcpTool via ToolLimiter.
		return globalTimeouts.build
	default:
		return globalTimeouts.dflt
	}
}

// mcpTool returns the per-tool deadline for an embedded HTTP MCP tool call,
// matching the corresponding REST route limit. extra is the plugin start budget
// added for tools that may start a document plugin.
func (tc timeoutConfig) mcpTool(toolName string, extra time.Duration) time.Duration {
	switch toolName {
	case "gleann_index_file", "gleann_sync":
		return tc.build + extra
	case "gleann_ask", "gleann_batch_ask":
		return tc.ask
	case "gleann_search", "gleann_search_ids", "gleann_search_multi", "gleann_retrieve":
		return tc.search
	default:
		return tc.dflt
	}
}

// timeoutMiddleware wraps next with a per-request context deadline.
// SSE streaming endpoints (/ask?stream=true) are excluded — their read
// loop is controlled by the client disconnect signal instead.
func timeoutMiddleware(next http.Handler) http.Handler {
	return timeoutMiddlewareFor(nil)(next)
}

// timeoutMiddlewareFor is timeoutMiddleware with extra: how much longer than
// pickTimeout a request on this path may run (nil = none). The upload route
// uses it for the time its document plugin may take to start.
func timeoutMiddlewareFor(extra func(path string) time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return timeoutHandler(next, extra)
	}
}

// isStreamingRequest reports whether the request targets a route that streams
// SSE / long-lived responses controlled by client disconnect. Arbitrary routes
// (such as /build, /search, /upload) cannot bypass timeouts with ?stream=true.
func isStreamingRequest(r *http.Request) bool {
	p := r.URL.Path
	if p == "/mcp" {
		// Only long-lived GET SSE streams on /mcp bypass timeoutHandler;
		// POST /mcp tool calls carry Accept: application/json, text/event-stream
		// and must be bounded by the build limit (and per-tool ToolLimiter).
		return r.Method == http.MethodGet
	}
	isStreamRoute := strings.HasSuffix(p, "/ask") ||
		strings.Contains(p, "/chat/completions") ||
		strings.HasPrefix(p, "/api/tasks/")
	if !isStreamRoute {
		return false
	}
	return r.URL.Query().Get("stream") == "true" ||
		strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

func timeoutHandler(next http.Handler, extra func(path string) time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip timeout for known SSE/streaming endpoints; client disconnect handles those.
		if isStreamingRequest(r) {
			next.ServeHTTP(w, r)
			return
		}

		d := pickTimeout(r.URL.Path)
		if extra != nil {
			d += extra(r.URL.Path)
		}
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()

		// The handler writes into a buffered header map and is serialized with
		// the middleware by tw.mu, so a late handler write can never interleave
		// with the 504 (same approach as http.TimeoutHandler).
		tw := &timeoutWriter{w: w, h: make(http.Header)}
		done := make(chan struct{})
		// broken: the handler gave up on a response that has begun. Read only
		// after done.
		broken := false

		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					if rec != http.ErrAbortHandler {
						log.Printf("panic serving %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
					}
					if tw.timeout() {
						writeError(w, http.StatusInternalServerError, "internal server error")
					} else {
						broken = true
					}
				}
				close(done)
			}()
			next.ServeHTTP(tw, r.WithContext(ctx))
		}()

		select {
		case <-done:
			// Normal completion; nothing to do.
		case <-ctx.Done():
			if extra != nil && extra(r.URL.Path) > 0 {
				// An upload ends its build when the deadline passes and tells
				// the client what became of it (an index left behind or not):
				// let it answer first. It returns as soon as the build is
				// cancelled and cleaned up, which the 504 waits for anyway
				// (the response is only sent when the handler returns).
				<-done
			}
			if tw.timeout() {
				writeError(w, http.StatusGatewayTimeout,
					"request timed out — try a shorter query or increase GLEANN_TIMEOUT_*_S")
			}
			<-done // wait for handler goroutine to finish
		}
		if broken && !tw.expired() {
			// End the connection, so that half an answer does not look whole.
			panic(http.ErrAbortHandler)
		}
	})
}

// timeoutWriter isolates the handler's response from the real writer. Once
// the deadline has produced a 504, further handler writes are dropped.
type timeoutWriter struct {
	w           http.ResponseWriter
	h           http.Header
	mu          sync.Mutex
	wroteHeader bool
	timedOut    bool
	// claimed is set by claim: the handler has committed to its response.
	claimed bool
}

// claim lets the handler take the response before it is written: it reports
// false when the deadline has already answered, and otherwise keeps the
// middleware from answering 504 (a handler that committed work the client
// should hear about, like a created index, then writes its own answer).
func (tw *timeoutWriter) claim() bool {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut {
		return false
	}
	tw.claimed = true
	return true
}

func (tw *timeoutWriter) Header() http.Header { return tw.h }

// Unwrap lets http.ResponseController reach the real writer (write deadline).
func (tw *timeoutWriter) Unwrap() http.ResponseWriter { return tw.w }

// timeout marks the request as timed out. It reports true when nothing has
// been sent yet, i.e. the caller may write the 504.
func (tw *timeoutWriter) timeout() bool {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.wroteHeader || tw.claimed || tw.timedOut {
		return false
	}
	tw.timedOut = true
	return true
}

// expired reports whether the middleware has answered instead of the handler.
func (tw *timeoutWriter) expired() bool {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	return tw.timedOut
}

func (tw *timeoutWriter) WriteHeader(code int) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut || tw.wroteHeader {
		return
	}
	tw.wroteHeader = true
	dst := tw.w.Header()
	for k, v := range tw.h {
		dst[k] = v
	}
	tw.w.WriteHeader(code)
}

func (tw *timeoutWriter) Write(b []byte) (int, error) {
	tw.mu.Lock()
	if tw.timedOut {
		tw.mu.Unlock()
		return 0, http.ErrHandlerTimeout
	}
	if !tw.wroteHeader {
		tw.wroteHeader = true
		dst := tw.w.Header()
		for k, v := range tw.h {
			dst[k] = v
		}
		tw.w.WriteHeader(http.StatusOK)
	}
	defer tw.mu.Unlock()
	return tw.w.Write(b)
}

// Flush propagates the Flusher interface for SSE (though streaming skips the timeout).
func (tw *timeoutWriter) Flush() {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut {
		return
	}
	if !tw.wroteHeader {
		tw.wroteHeader = true
		dst := tw.w.Header()
		for k, v := range tw.h {
			dst[k] = v
		}
		tw.w.WriteHeader(http.StatusOK)
	}
	if f, ok := tw.w.(http.Flusher); ok {
		f.Flush()
	}
}

// claimResponse reports whether the response of this request may still be
// written by the handler: it takes the response away from the deadline
// middleware, which then does not answer 504 for it. A writer that cannot be
// claimed (no middleware) is claimable while ctx lives.
func claimResponse(ctx context.Context, w http.ResponseWriter) bool {
	if ctx.Err() != nil {
		return false
	}
	for {
		if c, ok := w.(interface{ claim() bool }); ok {
			return c.claim()
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return true
		}
		w = u.Unwrap()
	}
}
