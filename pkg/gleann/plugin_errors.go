package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

// ErrPluginUnavailable is matched (errors.Is) by every failure to reach a
// plugin: it did not start, did not become healthy, its call timed out, or the
// connection failed. A plugin that answered with an error status is a
// *PluginStatusError instead.
var ErrPluginUnavailable = errors.New("plugin unavailable")

// PluginUnavailableError says which plugin could not be reached and why.
type PluginUnavailableError struct {
	// Plugin is the registered name of the plugin.
	Plugin string
	// Reason is a short sentence fragment safe to show to a client, for
	// example "did not become healthy after 30s". It never names a local path.
	Reason string
	// Err is the underlying error (may be nil). Error returns its text when set.
	Err error
}

func (e *PluginUnavailableError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return "plugin " + e.Plugin + " " + e.Reason
}

// Unwrap exposes the underlying error to errors.Is and errors.As.
func (e *PluginUnavailableError) Unwrap() error { return e.Err }

// Is reports a match with ErrPluginUnavailable.
func (e *PluginUnavailableError) Is(target error) bool { return target == ErrPluginUnavailable }

// Describe returns "plugin <name> <reason>", the form shown to API clients.
func (e *PluginUnavailableError) Describe() string {
	return "plugin " + e.Plugin + " " + e.Reason
}

func pluginUnavailable(p *Plugin, reason string, err error) error {
	name := ""
	if p != nil {
		name = p.Name
	}
	return &PluginUnavailableError{Plugin: name, Reason: reason, Err: err}
}

// NewPluginUnavailableError returns a *PluginUnavailableError, for a caller
// outside this package that found a plugin-like service unreachable.
func NewPluginUnavailableError(plugin, reason string, err error) error {
	return &PluginUnavailableError{Plugin: plugin, Reason: reason, Err: err}
}

// IsTransportError reports whether err is a failure to talk to a server
// (connection refused or reset, EOF mid-answer, timeout), as opposed to a
// server that answered.
func IsTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if pluginWentAway(err) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne)
}

// maxPluginResponseBody bounds how much of a plugin's successful answer is read.
const maxPluginResponseBody = 512 << 20

// maxPluginErrorBody bounds how much of a plugin's error answer is read.
const maxPluginErrorBody = 64 << 10

// TransportReason shortens an HTTP client error to its cause (without the URL).
func TransportReason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		err = ue.Err
	}
	return err.Error()
}

// PluginStatusError is a plugin that answered with an error: an HTTP status
// other than 200, or a 200 body that carries an "error" field.
type PluginStatusError struct {
	Plugin string
	// StatusCode is the HTTP status the plugin answered with (200 for an
	// error reported in the body).
	StatusCode int
	// Message is the plugin's own message (the "error", "detail" or "message"
	// field of a JSON body, else the trimmed body), capped in length.
	Message string
	// RetryAfter is the plugin's Retry-After header, if any.
	RetryAfter string

	body  string // raw body, for Error
	logic bool   // an error reported in a 200 body
	cause error  // what made the answer unusable, if any
}

// NewPluginStatusError returns the error for a plugin that answered with an
// HTTP status other than 200, for a caller outside this package.
func NewPluginStatusError(plugin string, status int, body string) error {
	return &PluginStatusError{Plugin: plugin, StatusCode: status, Message: pluginMessage(body), body: body}
}

// Unwrap exposes the cause of an unusable answer.
func (e *PluginStatusError) Unwrap() error { return e.cause }

func (e *PluginStatusError) Error() string {
	if e.logic {
		return "plugin logic error: " + e.Message
	}
	return fmt.Sprintf("plugin returned status %d: %s", e.StatusCode, e.body)
}

const maxPluginMessage = 500

// pluginMessage extracts the human-readable message of a plugin error body.
func pluginMessage(body string) string {
	body = strings.TrimSpace(body)
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) == nil {
		for _, k := range []string{"error", "detail", "message"} {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				body = strings.TrimSpace(s)
				break
			}
		}
	}
	if len(body) > maxPluginMessage {
		body = strings.ToValidUTF8(body[:maxPluginMessage], "") + "..."
	}
	return body
}

// DefaultPluginStartTimeout is how long gleann waits for an auto-started
// plugin to become healthy when nothing configures it.
const DefaultPluginStartTimeout = 30 * time.Second

// PluginStartTimeoutEnv names the environment variable that sets the start
// timeout (a Go duration such as "4m"). It beats the plugin_start_timeout
// config key.
const PluginStartTimeoutEnv = "GLEANN_PLUGIN_START_TIMEOUT"

// pluginStartTimeout is the start timeout when neither the environment nor the
// configuration sets one. A variable so tests can shorten it.
var pluginStartTimeout = DefaultPluginStartTimeout

// MaxPluginStartTimeout is the longest start timeout in effect: a longer value
// is used as this one (the request deadlines are sized for it).
const MaxPluginStartTimeout = 30 * time.Minute

// clampStartTimeout limits d to MaxPluginStartTimeout.
func clampStartTimeout(d time.Duration) time.Duration {
	return min(d, MaxPluginStartTimeout)
}

// ParsePluginStartTimeout parses a start timeout: a positive Go duration. A
// value above MaxPluginStartTimeout parses, and is clamped where it is used.
func ParsePluginStartTimeout(s string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("plugin start timeout %q is not a duration such as 30s or 4m", s)
	}
	if d <= 0 {
		return 0, fmt.Errorf("plugin start timeout must be positive, got %q", s)
	}
	return d, nil
}

// ResolvePluginStartTimeout returns the start timeout in effect:
// GLEANN_PLUGIN_START_TIMEOUT, else cfg (the plugin_start_timeout config
// value), else the default (30s). An invalid, zero or negative value is
// ignored, so the next source applies.
func ResolvePluginStartTimeout(cfg string) time.Duration {
	if d, err := ParsePluginStartTimeout(os.Getenv(PluginStartTimeoutEnv)); err == nil {
		return clampStartTimeout(d)
	}
	if d, err := ParsePluginStartTimeout(cfg); err == nil {
		return clampStartTimeout(d)
	}
	return pluginStartTimeout
}

// SetStartTimeout sets the plugin_start_timeout config value this manager
// uses (the environment variable still wins). An empty or invalid value
// clears it.
func (m *PluginManager) SetStartTimeout(cfg string) {
	d, err := ParsePluginStartTimeout(cfg)
	if err != nil {
		d = 0
	}
	m.cfgStart.Store(int64(d))
}

// StartTimeout is how long this manager waits for a plugin it starts to
// become healthy.
func (m *PluginManager) StartTimeout() time.Duration {
	if d, err := ParsePluginStartTimeout(os.Getenv(PluginStartTimeoutEnv)); err == nil {
		return clampStartTimeout(d)
	}
	if d := time.Duration(m.cfgStart.Load()); d > 0 {
		return clampStartTimeout(d)
	}
	return pluginStartTimeout
}

// pluginErrorField returns the message of an "error" field: a text, or an
// object such as {"message": "..."}. "" when it reports no error.
func pluginErrorField(v any) string {
	switch e := v.(type) {
	case nil, bool:
		if e == true {
			return "the plugin reported an error"
		}
		return ""
	case string:
		return strings.TrimSpace(e)
	case map[string]any:
		for _, k := range []string{"message", "detail", "error", "type"} {
			if s, ok := e[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	b, _ := json.Marshal(v)
	return pluginMessage(string(b))
}
