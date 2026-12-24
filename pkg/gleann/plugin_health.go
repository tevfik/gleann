package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// pluginState is what a GET /health says about a plugin.
type pluginState int

const (
	pluginDown     pluginState = iota // nothing listens at the address
	pluginSlow                        // connected, but no answer in time
	pluginNotReady                    // answers that it cannot convert (yet)
	pluginUp
)

// pluginSlowProbe is how long a plugin that accepts connections gets to answer
// /health before it counts as hung. A second copy could not take its port, so
// a slow one is waited for and never started again. Variable for tests.
var pluginSlowProbe = 15 * time.Second

// NoPluginRedirect is noRedirect for plugin clients of other packages.
func NoPluginRedirect(req *http.Request, via []*http.Request) error { return noRedirect(req, via) }

// noRedirect keeps a client from following redirects: a plugin answers itself,
// and a redirected upload would hand the document to another server.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// probePlugin asks p for its health. One rule holds everywhere: a plugin can be
// used when it answers 200 and does not say "ready": false.
func probePlugin(ctx context.Context, p *Plugin, timeout time.Duration) (*PluginHealth, pluginState, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.URL, "/")+"/health", nil)
	if err != nil {
		return nil, pluginDown, err
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: noRedirect}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		var ne net.Error
		var oe *net.OpError
		if errors.As(err, &ne) && ne.Timeout() && !(errors.As(err, &oe) && oe.Op == "dial") {
			return nil, pluginSlow, err
		}
		return nil, pluginDown, err
	}
	defer resp.Body.Close()
	h := PluginHealth{Ready: true}
	// Best effort: an older plugin answers "OK" or another shape.
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&h)
	if h.Status == "" {
		h.Status = "ok"
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return &h, pluginUp, nil // an old plugin without /health, but it runs
	default:
		h.Ready = false
		if h.Status == "ok" {
			h.Status = "unavailable"
		}
		return &h, pluginNotReady, fmt.Errorf("plugin /health returned %d", resp.StatusCode)
	}
	if !h.Ready {
		return &h, pluginNotReady, fmt.Errorf("plugin is not ready (status %q)", h.Status)
	}
	return &h, pluginUp, nil
}

// awaitReadyLocked waits up to the start timeout for a running plugin that
// says it is not ready, for example while it loads its models. A plugin that
// stays so is remembered like a failed start: the next files do not wait for
// it again. Caller must hold m.mu.
func (m *PluginManager) awaitReadyLocked(ctx context.Context, p *Plugin, last error) error {
	limit := m.StartTimeout()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for plugin %s to be ready: %w", p.Name, ctx.Err())
		case <-time.After(pluginRetryPollInterval):
		}
		_, state, err := probePlugin(ctx, p, 2*time.Second)
		switch state {
		case pluginUp:
			delete(m.startFailed, p.Name)
			return nil
		case pluginNotReady:
			last = err
		}
	}
	return m.noteStartFailureLocked(p, pluginUnavailable(p, "is running but not ready",
		fmt.Errorf("plugin %s is running but was not ready after %s: %w", p.Name, limit, last)))
}
