package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tevfik/gleann/pkg/configpath"
)

// DefaultPluginTimeout is the default HTTP timeout for plugin requests in seconds.
const DefaultPluginTimeout = 120

// Well-known capability names. Plugins declare these in their /info.capabilities
// list and in their entry in ~/.gleann/plugins.json. The core dispatch
// (FindByCapability) is keyed on the exact string match.
const (
	CapDocumentExtraction = "document-extraction"
	CapAudioTranscription = "audio-transcription"
	CapVisionExtraction   = "vision-extraction"
)

// Plugin defines a registered Gleann plugin
type Plugin struct {
	Name         string   `json:"name"`
	URL          string   `json:"url"`
	Command      []string `json:"command"` // Command to run if the plugin is not running
	Capabilities []string `json:"capabilities"`
	Extensions   []string `json:"extensions"`
	Timeout      int      `json:"timeout,omitempty"` // HTTP timeout in seconds (0 = DefaultPluginTimeout)

	// Version of the plugin binary/package as reported by its own install
	// step (e.g. "0.2.0"). Empty for plugins built before schema v2.
	Version string `json:"version,omitempty"`

	// SchemaVersion of the plugin HTTP protocol this entry was built
	// against. The manager refuses to call schema versions newer than
	// MaxSupportedSchemaVersion to avoid silent JSON-shape mismatches.
	SchemaVersion int `json:"schema_version,omitempty"`

	// Priority orders multiple plugins that claim the same capability+ext.
	// Higher wins. Zero (default) preserves legacy first-match behaviour.
	Priority int `json:"priority,omitempty"`

	// Token is a bearer token gleann sends as "Authorization: Bearer <token>"
	// to a plugin that is registered by URL and protected by its own token
	// (e.g. gleann-plugin-sound --token). For plugins gleann launches itself
	// a random per-process token is generated and passed in GLEANN_PLUGIN_TOKEN
	// instead; if Token is set it is used as that token, so it stays stable.
	Token string `json:"token,omitempty"`
}

// MaxSupportedSchemaVersion is the highest plugin protocol version this
// build of Gleann knows how to parse.
const MaxSupportedSchemaVersion = 2

// PluginRegistry holds the currently discovered plugins
type PluginRegistry struct {
	Plugins []Plugin `json:"plugins"`
}

// PluginManager manages auto-started plugins, handling lifecycle and timeouts.
type PluginManager struct {
	Registry   *PluginRegistry
	activeCmds map[string]*exec.Cmd
	logFiles   map[string]*os.File
	// exited holds, per spawned command, a channel closed once cmd.Wait
	// returns. Every started process is reaped by a dedicated goroutine so
	// plugins that exit on their own never linger as zombies.
	exited map[*exec.Cmd]chan struct{}
	// declared remembers each plugin's /health timeout: a plugin busy with a
	// long conversion may be too slow to answer the next health probe.
	declared map[string]int
	// startFailed remembers when starting a plugin last failed (it exited,
	// never became healthy, or could not be spawned), so that the next files
	// of the same build, sync or watch batch fall back at once instead of each
	// waiting the whole start timeout. Guarded by mu; see startFailCooldown.
	startFailed map[string]startFailure
	mu          sync.Mutex
	// closed is set by Close and makes a request retry refuse to restart a
	// plugin that was stopped on purpose. Guarded by mu; a regular
	// EnsurePluginRunning that has to start a plugin clears it.
	closed bool

	// tokens holds the bearer token of each plugin process this manager
	// launched, by plugin name. Separate lock: it is read while mu is held.
	tokMu  sync.Mutex
	tokens map[string]string

	// cfgStart is the plugin_start_timeout config value in nanoseconds (0 =
	// unset); see StartTimeout.
	cfgStart atomic.Int64
}

// defaultPluginStopGrace leaves a plugin time to finish an in-flight document
// conversion after SIGINT; the old 2s cut large conversions short.
const defaultPluginStopGrace = 10 * time.Second

// pluginStopGrace is how long a plugin gets to exit after SIGINT before it
// is killed, and how long we then wait for the kill to be reaped. It is a
// variable so tests can shorten it; GLEANN_PLUGIN_STOP_GRACE overrides it.
var pluginStopGrace = defaultPluginStopGrace

// pluginStopGraceValue returns the configured grace period: a positive Go
// duration in GLEANN_PLUGIN_STOP_GRACE (for example "30s" or "500ms"),
// otherwise pluginStopGrace. Invalid and non-positive values are ignored.
func pluginStopGraceValue() time.Duration {
	if v := os.Getenv("GLEANN_PLUGIN_STOP_GRACE"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return pluginStopGrace
}

// pluginStartedHook, when non-nil, is called after a plugin process has been
// spawned with the channel that is closed once it is reaped. Test-only.
var pluginStartedHook func(cmd *exec.Cmd, exited <-chan struct{})

// gleannConfigDir returns the gleann config/data directory, honouring
// GLEANN_CONFIG_DIR.
func gleannConfigDir() (string, error) {
	if dir, err := configpath.GetConfigDir(); err == nil && dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("user home dir: %w", err)
	}
	return filepath.Join(home, ".gleann"), nil
}

// LoadPlugins reads the plugin registry from <configDir>/plugins.json
// (Kept for compatibility, but NewPluginManager is preferred for lifecycle management)
func LoadPlugins() (*PluginRegistry, error) {
	cfgDir, err := gleannConfigDir()
	if err != nil {
		return nil, err
	}

	pluginFile := filepath.Join(cfgDir, "plugins.json")
	data, err := os.ReadFile(pluginFile)
	if err != nil {
		if os.IsNotExist(err) {
			return &PluginRegistry{}, nil // No plugins registered yet
		}
		return nil, fmt.Errorf("read plugins file: %w", err)
	}

	var registry PluginRegistry
	if err := json.Unmarshal(data, &registry); err != nil {
		return nil, fmt.Errorf("parse plugins file: %w", err)
	}
	if registry.Plugins == nil {
		registry.Plugins = make([]Plugin, 0)
	}

	return &registry, nil
}

// NewPluginManager loads the registry and returns a new manager instance.
func NewPluginManager() (*PluginManager, error) {
	reg, err := LoadPlugins()
	if err != nil {
		return nil, err
	}
	return &PluginManager{
		Registry:   reg,
		activeCmds: make(map[string]*exec.Cmd),
		logFiles:   make(map[string]*os.File),
	}, nil
}

// startFailCooldown is how long a failed plugin start is remembered. A caller
// that deliberately retries (an upload, a request that lost its plugin) skips
// it. A variable so tests can shorten it.
var startFailCooldown = 60 * time.Second

type startFailure struct {
	at  time.Time
	err error
}

// noteStartFailureLocked records a failed start of p and returns err.
func (m *PluginManager) noteStartFailureLocked(p *Plugin, err error) error {
	if m.startFailed == nil {
		m.startFailed = map[string]startFailure{}
	}
	m.startFailed[p.Name] = startFailure{at: time.Now(), err: err}
	return err
}

// Close gracefully stops any plugins that were spawned by this manager.
// Every process is sent SIGINT, all of them get the same grace period to
// exit, then the stragglers are killed and reaped. Waiting for the whole set
// at once keeps shutdown bounded when several plugins are running.
func (m *PluginManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true

	procs := make([]pluginProcess, 0, len(m.activeCmds))
	for _, cmd := range m.activeCmds {
		if cmd == nil || cmd.Process == nil {
			continue
		}
		procs = append(procs, pluginProcess{proc: cmd.Process, exited: m.exited[cmd]})
	}
	stopPlugins(procs, pluginStopGraceValue())

	for _, f := range m.logFiles {
		if f != nil {
			f.Close()
		}
	}
	m.activeCmds = make(map[string]*exec.Cmd)
	m.logFiles = make(map[string]*os.File)
	m.exited = make(map[*exec.Cmd]chan struct{})
	m.tokMu.Lock()
	m.tokens = nil
	m.tokMu.Unlock()
}

// pluginProcess is a spawned plugin and the channel its reaper goroutine
// closes once cmd.Wait has returned. exited is nil for a process this manager
// did not spawn; such a process has no reaper to wait for.
type pluginProcess struct {
	proc   *os.Process
	exited <-chan struct{}
}

// stopPlugins shuts processes down as one batch: SIGINT to every live process
// first, one shared grace period for all of them to exit, then SIGKILL and one
// shared period to reap. A process without a reaper is killed outright, and a
// SIGINT that cannot be delivered (notably on Windows) skips the graceful
// wait. A nil or already-exited process is ignored.
func stopPlugins(procs []pluginProcess, grace time.Duration) {
	graceful := make([]pluginProcess, 0, len(procs))
	var survivors []pluginProcess
	for _, p := range procs {
		if p.proc == nil {
			continue
		}
		if p.exited == nil {
			// Not started by EnsurePluginRunning (no reaper goroutine):
			// nothing to wait on, just make sure it is gone.
			_ = p.proc.Kill()
			continue
		}
		select {
		case <-p.exited: // already exited and reaped
			continue
		default:
		}
		if err := p.proc.Signal(os.Interrupt); err != nil {
			// Windows does not support os.Interrupt; a process that just
			// exited fails here too. Either way there is no graceful window.
			survivors = append(survivors, p)
			continue
		}
		graceful = append(graceful, p)
	}

	deadline := time.Now().Add(grace)
	for _, p := range graceful {
		if !waitExited(p.exited, deadline) {
			survivors = append(survivors, p)
		}
	}
	killDeadline := time.Now().Add(grace)
	for _, p := range survivors {
		_ = p.proc.Kill()
	}
	for _, p := range survivors {
		waitExited(p.exited, killDeadline)
	}
}

// waitExited reports whether done was closed before deadline. A process with
// no reaper channel cannot be waited for, so it counts as gone.
func waitExited(done <-chan struct{}, deadline time.Time) bool {
	if done == nil {
		return true
	}
	select {
	case <-done:
		return true
	case <-time.After(time.Until(deadline)):
		return false
	}
}

// stopPluginLocked stops (if still running) and forgets the process tracked
// for name, and closes its log file. Caller must hold m.mu.
func (m *PluginManager) stopPluginLocked(name string) {
	if cmd := m.activeCmds[name]; cmd != nil {
		if cmd.Process != nil {
			stopPlugins([]pluginProcess{{proc: cmd.Process, exited: m.exited[cmd]}}, pluginStopGraceValue())
		}
		delete(m.exited, cmd)
	}
	delete(m.activeCmds, name)
	if f := m.logFiles[name]; f != nil {
		f.Close()
	}
	delete(m.logFiles, name)
	m.forgetToken(name)
}

// deprecatedMediaExts lists media extensions (audio) not handled by document extraction plugins.
// Plugins targeting audio are deprecated in favor of CapAudioTranscription or --multimodal-model.
var deprecatedMediaExts = map[string]bool{
	".mp3": true, ".wav": true, ".flac": true, ".ogg": true,
	".m4a": true, ".aac": true, ".wma": true, ".opus": true,
}

// FindByCapability returns the highest-priority plugin advertising `cap`
// that also supports `ext` (when `ext` is non-empty). Ties are broken by
// registration order so the legacy first-match behaviour is preserved for
// plugins that don't set Priority. SchemaVersion is respected: plugins
// declaring a version newer than MaxSupportedSchemaVersion are skipped.
func (m *PluginManager) FindByCapability(cap, ext string) *Plugin {
	if m == nil || m.Registry == nil {
		return nil
	}
	ext = strings.ToLower(ext)
	var best *Plugin
	bestPrio := -1 << 30
	for i := range m.Registry.Plugins {
		p := &m.Registry.Plugins[i]
		if p.SchemaVersion > MaxSupportedSchemaVersion {
			continue
		}
		hasCap := false
		for _, c := range p.Capabilities {
			if c == cap {
				hasCap = true
				break
			}
		}
		if !hasCap {
			continue
		}
		if ext != "" && len(p.Extensions) > 0 {
			matched := false
			for _, e := range p.Extensions {
				if strings.ToLower(e) == ext {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if p.Priority > bestPrio {
			best = p
			bestPrio = p.Priority
		}
	}
	return best
}

// PluginInfo mirrors the JSON returned by a plugin's GET /info endpoint.
type PluginInfo struct {
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	SchemaVersion int      `json:"schema_version"`
	Capabilities  []string `json:"capabilities"`
	Extensions    []string `json:"extensions"`
}

// ResolveMultimodalPluginEnv populates the GLEANN_AUDIO_PLUGIN_URL and
// GLEANN_VISION_PLUGIN_URL environment variables from the plugin registry
// if the user has not already set them. This is what makes plugin
// installation "just work" with `gleann build` — once gleann-plugin-sound
// or gleann-plugin-vision is registered, no extra config is needed.
//
// Existing env values always win (so users can still override or set
// "off" to disable). Returns the URLs that were chosen (empty if none).
func (m *PluginManager) ResolveMultimodalPluginEnv() (audioURL, visionURL string) {
	if m == nil || m.Registry == nil {
		return "", ""
	}
	audioURL = os.Getenv("GLEANN_AUDIO_PLUGIN_URL")
	if audioURL == "" {
		if p := m.FindByCapability(CapAudioTranscription, ""); p != nil && p.URL != "" {
			audioURL = p.URL
			_ = os.Setenv("GLEANN_AUDIO_PLUGIN_URL", audioURL)
			m.exportEnvToken(p)
		}
	}
	visionURL = os.Getenv("GLEANN_VISION_PLUGIN_URL")
	if visionURL == "" {
		if p := m.FindByCapability(CapVisionExtraction, ""); p != nil && p.URL != "" {
			visionURL = p.URL
			_ = os.Setenv("GLEANN_VISION_PLUGIN_URL", visionURL)
			m.exportEnvToken(p)
		}
	}
	if os.Getenv("GLEANN_DOCLING_VLM") == "" {
		doclingModel := filepath.Join(configpath.ModelsDir(), "granite-docling", "granite_docling_bitnet_dense.eifm")
		if _, err := os.Stat(doclingModel); err == nil {
			_ = os.Setenv("GLEANN_DOCLING_VLM", "1")
		}
	}
	return audioURL, visionURL
}

// FetchPluginInfo issues a GET /info to the plugin and returns the parsed
// metadata. Used by the TUI and `gleann doctor` to report the live version
// and schema_version of a running plugin (vs the registry snapshot).
func (m *PluginManager) FetchPluginInfo(p *Plugin) (*PluginInfo, error) {
	if p == nil || p.URL == "" {
		return nil, fmt.Errorf("plugin has no URL")
	}
	url := strings.TrimRight(p.URL, "/") + "/info"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	m.AuthorizeRequest(req, p)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("plugin /info returned %d", resp.StatusCode)
	}
	var info PluginInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("decode /info: %w", err)
	}
	return &info, nil
}

// PluginHealth is a tiny subset of the plugin /health response that the
// core needs. Plugins are free to add extra fields.
type PluginHealth struct {
	Status string `json:"status"`
	// Ready is false when the plugin runs but cannot convert (yet). A plugin
	// that does not send the field is ready.
	Ready         bool   `json:"ready"`
	SchemaVersion int    `json:"schema_version"`
	Version       string `json:"version"`
	// Timeout is the longest request the plugin says it may need, in seconds.
	Timeout int `json:"timeout,omitempty"`
}

// PingPlugin issues a GET /health with a short timeout and returns the
// parsed response. Used by the TUI to render "● Running" vs "● Installed". A
// plugin that runs but cannot be used (another status than 200, or "ready":
// false) gives a response with Ready false, one that does not answer an error.
func (m *PluginManager) PingPlugin(p *Plugin) (*PluginHealth, error) {
	if p == nil || p.URL == "" {
		return nil, fmt.Errorf("plugin has no URL")
	}
	h, state, err := probePlugin(context.Background(), p, 500*time.Millisecond)
	if state == pluginUp || state == pluginNotReady {
		return h, nil
	}
	return nil, err
}

// The states PluginState reports.
const (
	PluginReady    = "ready"
	PluginNotReady = "not_ready" // it runs, but does not work (yet)
	PluginStopped  = "stopped"   // gleann starts it when it needs it
)

// UnknownPluginDescription describes a plugin the catalog does not know.
const UnknownPluginDescription = "Registered in plugins.json; not in the plugin catalog."

// PluginState asks a registered plugin for its health, without starting it. The
// version is the one the running plugin reports, else the one it was
// registered with.
func PluginState(p *Plugin) (state, version string) {
	h, err := (&PluginManager{}).PingPlugin(p)
	var ue *url.Error
	switch {
	case errors.As(err, &ue) && ue.Timeout():
		return PluginNotReady, p.Version // it runs, and does not answer in time
	case err != nil || h == nil:
		return PluginStopped, p.Version
	case h.Version != "":
		version = h.Version
	default:
		version = p.Version
	}
	if !h.Ready {
		return PluginNotReady, version
	}
	return PluginReady, version
}

// requestTimeout returns the HTTP timeout in seconds for one /convert call. The
// registry value is written at install time and goes stale: a plugin that
// gained OCR still carries the old 120 s, which kills every multi-page scan. The
// plugin's own /health timeout wins when it is larger.
func (m *PluginManager) requestTimeout(p *Plugin) int {
	timeout := DefaultPluginTimeout
	if p.Timeout > 0 {
		timeout = p.Timeout
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h, err := m.PingPlugin(p); err == nil {
		if m.declared == nil {
			m.declared = map[string]int{}
		}
		m.declared[p.Name] = h.Timeout
	}
	if d := m.declared[p.Name]; d > timeout {
		timeout = d
	}
	return timeout
}

// FindDocumentExtractor returns the highest-priority plugin capable of extracting the given extension.
// A file without an extension (Makefile, LICENSE, a binary) has none: to
// FindByCapability "" means any extension.
func (m *PluginManager) FindDocumentExtractor(ext string) *Plugin {
	if ext == "" || deprecatedMediaExts[strings.ToLower(ext)] {
		return nil
	}
	p := m.FindByCapability(CapDocumentExtraction, ext)
	if p != nil && strings.EqualFold(ext, ".csv") && p.Name == "gleann-plugin-docs" {
		// It hands the lines back as text. The built-in reader makes a table of
		// them, whose passages begin with the names of the columns.
		return nil
	}
	return p
}

// EnsurePluginRunning pings the plugin's /health and starts it via exec.Cmd if down.
func (m *PluginManager) EnsurePluginRunning(p *Plugin) error {
	return m.ensurePluginRunning(context.Background(), p, false)
}

// EnsurePluginRunningContext is EnsurePluginRunning that stops waiting for the
// plugin to become healthy when ctx ends (a plugin that was being started is
// stopped again, and the failed wait is not remembered as a failed start). The
// returned error then wraps ctx.Err().
func (m *PluginManager) EnsurePluginRunningContext(ctx context.Context, p *Plugin) error {
	return m.ensurePluginRunning(ctx, p, false)
}

// ForgetStartFailureOlderThan drops the remembered start failure of the named
// plugin when it is at least minAge old, and reports whether none is left. A
// caller that acts on a person's request (the settings screen) uses it: a
// person retrying after a few seconds gets a fresh start, but a screen that
// polls every second cannot start a broken plugin on every poll.
func (m *PluginManager) ForgetStartFailureOlderThan(name string, minAge time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.startFailed[name]; ok {
		if time.Since(f.at) < minAge {
			return false
		}
		delete(m.startFailed, name)
	}
	return true
}

// ensurePluginRunning is EnsurePluginRunning; with retry set (a request retry
// after the plugin went away) it refuses to start a plugin once Close ran, so
// a plugin that was shut down on purpose is never brought back.
func (m *PluginManager) ensurePluginRunning(ctx context.Context, p *Plugin, retry bool) error {
	_, state, _ := probePlugin(ctx, p, 500*time.Millisecond)
	if state == pluginUp {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// A caller that queued on the mutex while another start ran may have given
	// up meanwhile: it must not start a process nobody waits for.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("waiting to start plugin %s: %w", p.Name, err)
	}

	// Double check under lock
	_, state, err := probePlugin(ctx, p, 2*time.Second)
	if state == pluginUp {
		delete(m.startFailed, p.Name)
		return nil
	}

	if f, ok := m.startFailed[p.Name]; ok {
		if retry || time.Since(f.at) >= startFailCooldown {
			delete(m.startFailed, p.Name)
		} else {
			return pluginUnavailable(p, "failed to start a moment ago and is not started again yet",
				fmt.Errorf("plugin %s failed to start %s ago, not trying again for now: %w", p.Name, time.Since(f.at).Round(time.Second), f.err))
		}
	}

	if retry && m.closed {
		return pluginUnavailable(p, "is not restarted: the plugin manager is closed",
			fmt.Errorf("plugin manager is closed, not restarting plugin %s", p.Name))
	}
	m.closed = false

	// If the plugin process was started by us and is still running, do not kill it
	// just because it's temporarily busy processing an extraction under heavy CPU load.
	if existing := m.activeCmds[p.Name]; existing != nil && existing.Process != nil {
		// A process that already exited but is not yet reaped is a zombie and
		// still answers Signal(0): the reaper's channel tells it apart.
		reaped := false
		if ch := m.exited[existing]; ch != nil {
			select {
			case <-ch:
				reaped = true
			default:
			}
		}
		if !reaped {
			if err := existing.Process.Signal(syscall.Signal(0)); err == nil {
				// Process is alive and running
				return nil
			}
		}
	}

	if state == pluginSlow {
		// Something listens there and takes its time: starting a copy would
		// only fail on the port.
		if _, state, err = probePlugin(ctx, p, pluginSlowProbe); state == pluginSlow {
			return m.noteStartFailureLocked(p, pluginUnavailable(p, "does not answer /health",
				fmt.Errorf("plugin %s accepts connections but did not answer /health within %s: %w", p.Name, pluginSlowProbe, err)))
		}
		if state == pluginUp {
			return nil
		}
	}
	if state == pluginNotReady {
		return m.awaitReadyLocked(ctx, p, err)
	}

	if len(p.Command) == 0 {
		return pluginUnavailable(p, "is not running and has no auto-start command",
			fmt.Errorf("plugin %s is down and has no auto-start command defined", p.Name))
	}

	if m.activeCmds == nil {
		m.activeCmds = make(map[string]*exec.Cmd)
	}
	if m.logFiles == nil {
		m.logFiles = make(map[string]*os.File)
	}
	if m.exited == nil {
		m.exited = make(map[*exec.Cmd]chan struct{})
	}

	// A previous instance (crashed, or never became healthy) may still be
	// tracked: stop it and close its log file before starting a new one.
	m.stopPluginLocked(p.Name)

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("starting plugin %s: %w", p.Name, err)
	}
	cmd := exec.Command(p.Command[0], p.Command[1:]...)
	token, err := m.launchToken(p)
	if err != nil {
		return pluginUnavailable(p, "could not be started", fmt.Errorf("failed to auto-start plugin %s: %w", p.Name, err))
	}
	cmd.Env = append(os.Environ(), PluginTokenEnv+"="+token)

	cfgDir, _ := gleannConfigDir()
	logDir := filepath.Join(cfgDir, "logs")
	os.MkdirAll(logDir, 0755)
	var logFile *os.File
	if ValidateName(p.Name) == nil {
		if f, lerr := os.OpenFile(filepath.Join(logDir, p.Name+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); lerr == nil {
			logFile = f
			cmd.Stdout = logFile
			cmd.Stderr = logFile
		}
	}

	dieWithParent(cmd)
	if OnPluginStart != nil {
		OnPluginStart()
	}
	if pluginsStopping.Load() {
		m.forgetToken(p.Name)
		if logFile != nil {
			logFile.Close()
		}
		return pluginUnavailable(p, "is not started: gleann is stopping", errors.New("gleann is stopping"))
	}
	if err := cmd.Start(); err != nil {
		m.forgetToken(p.Name)
		if logFile != nil {
			logFile.Close()
		}
		return m.noteStartFailureLocked(p, pluginUnavailable(p, "could not be started", fmt.Errorf("failed to auto-start plugin %s: %w", p.Name, err)))
	}

	// Reap the process whenever it exits so it never becomes a zombie.
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	m.activeCmds[p.Name] = cmd
	m.exited[cmd] = done
	trackPlugin(pluginProcess{proc: cmd.Process, exited: done})
	m.exportEnvToken(p)
	if pluginStartedHook != nil {
		pluginStartedHook(cmd, done)
	}
	if logFile != nil {
		m.logFiles[p.Name] = logFile
	}

	// Poll until healthy (or the process exits early).
	startTimeout := m.StartTimeout()
	timeout := time.Now().Add(startTimeout)
	for time.Now().Before(timeout) {
		select {
		case <-ctx.Done():
			// The caller gave up (a request that timed out or was dropped):
			// stop what this wait started. That is not a failed start, so it
			// is not remembered as one.
			m.stopPluginLocked(p.Name)
			return fmt.Errorf("waiting for plugin %s to start: %w", p.Name, ctx.Err())
		case <-done:
			m.stopPluginLocked(p.Name)
			return m.noteStartFailureLocked(p, pluginUnavailable(p, "exited during startup",
				fmt.Errorf("plugin %s exited during startup. Check logs at %s", p.Name, filepath.Join(logDir, p.Name+".log"))))
		case <-time.After(500 * time.Millisecond):
		}
		if _, state, _ := probePlugin(ctx, p, 2*time.Second); state == pluginUp {
			return nil
		}
	}

	// Never became healthy: kill it and stop tracking it.
	m.stopPluginLocked(p.Name)
	return m.noteStartFailureLocked(p, pluginUnavailable(p, "did not become healthy after "+startTimeout.String(),
		fmt.Errorf("plugin %s did not become healthy after %s. Check logs at %s", p.Name, startTimeout, filepath.Join(logDir, p.Name+".log"))))
}

// PluginNode represents a graph node returned by a structured plugin.
type PluginNode struct {
	Type string         `json:"_type"` // "Document" or "Section"
	Data map[string]any `json:"-"`     // all other fields
}

// PluginEdge represents a graph edge returned by a structured plugin.
type PluginEdge struct {
	Type string `json:"_type"` // "HAS_SECTION", "HAS_SUBSECTION"
	From string `json:"from"`
	To   string `json:"to"`
}

// PluginResult holds the graph-ready response from a structured plugin.
type PluginResult struct {
	Nodes    []PluginNode `json:"nodes"`
	Edges    []PluginEdge `json:"edges"`
	Markdown string       `json:"markdown,omitempty"` // Raw markdown, when the plugin sends no nodes
	// PageMarks says that the plugin wrote the "--- Page N ---" lines itself, in
	// front of the text of each page. Otherwise such a line is document text. A
	// plugin that does not send the field is trusted for PDF only.
	PageMarks bool `json:"page_marks,omitempty"`
}

// ProcessStructured sends a file to a plugin's /convert endpoint and returns
// graph-ready nodes and edges, following the same pattern as the AST code indexer.
//
// A plugin that cannot be reached gives an error matching ErrPluginUnavailable;
// one that answered with an error gives a *PluginStatusError.
func (m *PluginManager) ProcessStructured(plugin *Plugin, filePath string) (*PluginResult, error) {
	return m.ProcessStructuredOpts(plugin, filePath, ProcessOptions{})
}

// ProcessOptions tunes ProcessStructuredOpts.
type ProcessOptions struct {
	// Context ends the call early: the wait for the plugin to start, the
	// request to it and the wait after a restart. Nil means no limit beyond
	// the plugin's own timeouts.
	Context context.Context
	// RetryStart makes a plugin that did not start or become healthy get one
	// more start attempt (another wait of up to the start timeout) before the
	// call fails. For a caller that has one explicit file and no other way to
	// retry; a bulk read leaves it off so that a plugin that is down does not
	// double the wait for every file.
	RetryStart bool
	// WaitBusy makes the call wait for a plugin that has too much to do (429) and
	// send the file again, for at most the plugin's timeout. For a bulk read: it
	// sends more files at once than a plugin takes on a computer with many cores,
	// and would read the refused ones with less than the plugin gets out of them.
	WaitBusy bool
}

// ProcessStructuredOpts is ProcessStructured with options.
func (m *PluginManager) ProcessStructuredOpts(plugin *Plugin, filePath string, opts ProcessOptions) (*PluginResult, error) {
	raw, err := m.processRawOpts(plugin, filePath, opts)
	if err != nil {
		return nil, err
	}

	if errMsg := pluginErrorField(raw["error"]); errMsg != "" {
		return nil, &PluginStatusError{Plugin: plugin.Name, StatusCode: http.StatusOK, Message: errMsg, logic: true}
	}
	// An empty document has empty lists; an answer without any of the fields is
	// not one, and must not pass for a file without text.
	_, hasNodes := raw["nodes"]
	_, hasMarkdown := raw["markdown"]
	if !hasNodes && !hasMarkdown {
		return nil, &PluginStatusError{Plugin: plugin.Name, StatusCode: http.StatusOK,
			Message: `the plugin's answer has neither "nodes" nor "markdown"`, logic: true}
	}

	result := &PluginResult{PageMarks: strings.EqualFold(filepath.Ext(filePath), ".pdf")}
	if v, ok := raw["page_marks"].(bool); ok {
		result.PageMarks = v
	}

	// Capture raw markdown if present (a plugin without nodes).
	if md, ok := raw["markdown"].(string); ok {
		result.Markdown = md
	}

	// Parse nodes
	if rawNodes, ok := raw["nodes"].([]any); ok {
		for _, rn := range rawNodes {
			nodeMap, ok := rn.(map[string]any)
			if !ok {
				continue
			}
			nodeType, _ := nodeMap["_type"].(string)
			if nodeType == "" {
				continue
			}
			node := PluginNode{
				Type: nodeType,
				Data: nodeMap,
			}
			result.Nodes = append(result.Nodes, node)
		}
	}

	// Parse edges
	if rawEdges, ok := raw["edges"].([]any); ok {
		for _, re := range rawEdges {
			edgeMap, ok := re.(map[string]any)
			if !ok {
				continue
			}
			edgeType, _ := edgeMap["_type"].(string)
			from, _ := edgeMap["from"].(string)
			to, _ := edgeMap["to"].(string)
			if edgeType == "" || from == "" || to == "" {
				continue
			}
			result.Edges = append(result.Edges, PluginEdge{
				Type: edgeType,
				From: from,
				To:   to,
			})
		}
	}

	return result, nil
}

func (m *PluginManager) processRawOpts(plugin *Plugin, filePath string, opts ProcessOptions) (map[string]any, error) {
	callCtx := opts.Context
	if callCtx == nil {
		callCtx = context.Background()
	}
	if err := m.ensurePluginRunning(callCtx, plugin, false); err != nil {
		if opts.RetryStart && errors.Is(err, ErrPluginUnavailable) {
			// One more start attempt, through the same restart path a plugin
			// that went away mid-request takes.
			ctx, cancel := context.WithTimeout(callCtx, m.StartTimeout())
			err = m.waitPluginHealthy(callCtx, ctx, plugin)
			cancel()
		}
		if err != nil {
			return nil, fmt.Errorf("ensure plugin %s running: %w", plugin.Name, err)
		}
	}

	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file for plugin: %w", err)
	}
	defer file.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		return nil, fmt.Errorf("create form file: %w", err)
	}
	if _, err := io.Copy(part, file); err != nil {
		return nil, fmt.Errorf("copy file to form: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close multipart writer: %w", err)
	}

	endpoint := plugin.URL
	if !strings.HasSuffix(endpoint, "/") {
		endpoint += "/"
	}
	endpoint += "convert"

	req, err := http.NewRequestWithContext(callCtx, "POST", endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("new http request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-Gleann-Page-Marks", "1")
	m.AuthorizeRequest(req, plugin)

	client := &http.Client{Timeout: time.Duration(m.requestTimeout(plugin)) * time.Second, CheckRedirect: noRedirect}
	send := m.doRestartRetry
	if opts.WaitBusy {
		send = m.sendWhenFree
	}
	resp, err := send(client, req, plugin)
	if err != nil {
		if errors.Is(err, ErrPluginUnavailable) {
			return nil, fmt.Errorf("plugin request failed: %w", err)
		}
		if errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("plugin request failed: %w", err)
		}
		return nil, fmt.Errorf("plugin request failed: %w", pluginUnavailable(plugin, "did not answer: "+TransportReason(err), err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPluginErrorBody))
		if readErr != nil {
			return nil, &PluginStatusError{Plugin: plugin.Name, StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"),
				Message: fmt.Sprintf("body unreadable: %v", readErr), body: fmt.Sprintf("(body unreadable: %v)", readErr)}
		}
		return nil, &PluginStatusError{Plugin: plugin.Name, StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"),
			Message: pluginMessage(string(respBody)), body: string(respBody)}
	}

	// Read the whole answer first: a read error is the connection failing (the
	// plugin went away), while a complete body that does not parse, a
	// truncated document included, is the plugin answering wrongly.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPluginResponseBody))
	if err != nil {
		return nil, fmt.Errorf("read plugin response: %w", pluginUnavailable(plugin, "dropped the connection: "+TransportReason(err), err))
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("decode plugin response: %w", &PluginStatusError{Plugin: plugin.Name, StatusCode: http.StatusOK,
			Message: "the plugin's answer could not be parsed", logic: true, cause: err})
	}

	return result, nil
}

// pluginRetryPollInterval is how often doRestartRetry probes /health while it
// waits for a plugin that went away. Variable so tests can shorten it.
var pluginRetryPollInterval = 250 * time.Millisecond

// pluginWentAway reports whether err from an HTTP round trip means the plugin
// process vanished: connection refused or reset, or EOF before a response. An
// answered HTTP status, a cancelled context, a timeout and dial failures to a
// host that never answered (DNS, unreachable network) are not.
func pluginWentAway(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	// On Windows syscall.ECONNREFUSED and syscall.ECONNRESET are invented
	// values, and the Winsock errors the network stack returns are plain
	// syscall.Errno numbers that errors.Is does not map to them.
	if runtime.GOOS == "windows" {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			switch errno {
			case 10061, 10054, 10053: // WSAECONNREFUSED, WSAECONNRESET, WSAECONNABORTED
				return true
			}
		}
	}
	return false
}

// doRestartRetry sends req and, when the plugin process went away before it
// answered, waits (bounded by the start timeout) until the plugin's /health
// answers again, letting EnsurePluginRunning restart it, and sends the request
// once more. A second failure is returned as is. Requests whose body cannot be
// replayed are never retried.
//
// The plugin may already have processed the first request (the connection can
// reset after /convert finished), so it can run twice. That is acceptable for
// the one endpoint sent through here: /convert only converts the uploaded file
// and stores nothing on the plugin side. Do not route a non-idempotent plugin
// call through this function.
func (m *PluginManager) doRestartRetry(client *http.Client, req *http.Request, p *Plugin) (*http.Response, error) {
	resp, err := client.Do(req)
	if err == nil || !pluginWentAway(err) || (req.Body != nil && req.Body != http.NoBody && req.GetBody == nil) {
		return resp, err
	}
	limit := m.StartTimeout()
	elsewhere := m.startedElsewhere(p)
	if elsewhere {
		limit += pluginRecoverWait
	}
	ctx, cancel := context.WithTimeout(req.Context(), limit)
	defer cancel()
	// A plugin this manager did not start (the document reader under systemd) is given pluginRecoverWait to come
	// back by itself before the manager starts a copy of its own.
	back := false
	if elsewhere {
		wctx, wcancel := context.WithTimeout(ctx, pluginRecoverWait)
		back = m.pollPluginHealth(wctx, p) == nil
		wcancel()
		if !back && ctx.Err() != nil {
			return nil, fmt.Errorf("plugin went away (%w) and did not come back: %w", err,
				pluginUnavailable(p, "did not become healthy in time",
					fmt.Errorf("waiting for plugin %s health: %w", p.Name, ctx.Err())))
		}
	}
	if !back {
		if werr := m.waitPluginHealthy(req.Context(), ctx, p); werr != nil {
			return nil, fmt.Errorf("plugin went away (%w) and did not come back: %w", err, werr)
		}
	}
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		body, berr := req.GetBody()
		if berr != nil {
			return nil, fmt.Errorf("replaying plugin request body: %w", berr)
		}
		retry.Body = body
	}
	// Re-authorize in case restarting the plugin rotated GLEANN_PLUGIN_TOKEN.
	m.AuthorizeRequest(retry, p)
	return client.Do(retry)
}

// firstBusyWait is how long sendWhenFree waits the first time.
const firstBusyWait = 100 * time.Millisecond

// sendWhenFree is doRestartRetry that sends the request again while the plugin
// answers that it is busy. The waits grow up to what the plugin asks for in
// Retry-After, which is at least a second: many files take much less. After
// client.Timeout of waiting the refusal is returned.
func (m *PluginManager) sendWhenFree(client *http.Client, req *http.Request, p *Plugin) (*http.Response, error) {
	ctx, wait, waited := req.Context(), firstBusyWait, time.Duration(0)
	for {
		resp, err := m.doRestartRetry(client, req, p)
		if err != nil || resp.StatusCode != http.StatusTooManyRequests || waited >= client.Timeout || req.GetBody == nil {
			return resp, err
		}
		asked, aerr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
		if aerr != nil {
			asked = 1
		}
		pause := min(wait, time.Duration(min(max(asked, 1), 60))*time.Second)
		pause += rand.N(pause / 4) // the refused files do not all come back at once
		body, err := req.GetBody()
		if err != nil {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxPluginErrorBody))
		resp.Body.Close()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pause):
		}
		waited += pause
		wait *= 2
		req = req.Clone(ctx)
		req.Body = body
	}
}

// pluginRecoverWait is how long a request whose plugin went away first waits for
// the plugin to come back by itself when this manager did not start it (see
// startedElsewhere): a plugin kept running by a service manager, such as a
// document reader under systemd, is restarted there within a few seconds. Only
// then does the retry start a copy of its own, which would otherwise take the
// service's port and run without the service's environment and limits.
// Variable for tests.
var pluginRecoverWait = 20 * time.Second

// startedElsewhere reports whether p has an auto-start command but this manager
// did not start the process that served it (it found the plugin already
// running), and the manager is not closed.
func (m *PluginManager) startedElsewhere(p *Plugin) bool {
	if len(p.Command) == 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.activeCmds[p.Name] == nil
}

// waitPluginHealthy restarts the plugin when it is down (EnsurePluginRunning)
// and then polls its /health until it answers 200 or ctx ends. The start
// itself is bounded by the start timeout and by callCtx (the caller's context),
// not by ctx: ctx ends at the start timeout, and a start that reaches it must
// still be reported as a plugin that did not become healthy.
func (m *PluginManager) waitPluginHealthy(callCtx, ctx context.Context, p *Plugin) error {
	if err := m.ensurePluginRunning(callCtx, p, true); err != nil {
		return fmt.Errorf("restarting plugin %s: %w", p.Name, err)
	}
	return m.pollPluginHealth(ctx, p)
}

// pollPluginHealth polls p's /health until it answers 200 or ctx ends.
func (m *PluginManager) pollPluginHealth(ctx context.Context, p *Plugin) error {
	t := time.NewTicker(pluginRetryPollInterval)
	defer t.Stop()
	for {
		if _, state, _ := probePlugin(ctx, p, 500*time.Millisecond); state == pluginUp {
			return nil
		}
		select {
		case <-ctx.Done():
			return pluginUnavailable(p, "did not become healthy in time",
				fmt.Errorf("waiting for plugin %s health: %w", p.Name, ctx.Err()))
		case <-t.C:
		}
	}
}

// GetInstalledPluginVersions returns a map of registered plugin names and their versions.
func GetInstalledPluginVersions() map[string]string {
	reg, err := LoadPlugins()
	if err != nil || reg == nil || len(reg.Plugins) == 0 {
		return nil
	}
	versions := make(map[string]string, len(reg.Plugins))
	for _, p := range reg.Plugins {
		if p.Name != "" {
			v := p.Version
			if v == "" {
				v = "v1-legacy"
			}
			versions[p.Name] = v
		}
	}
	return versions
}
