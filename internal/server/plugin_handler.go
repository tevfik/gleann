package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/pkg/gleann"
)

// pluginEntry is one plugin as GET /api/plugins reports it.
type pluginEntry struct {
	gleann.PluginMeta
	Status string `json:"status"` // "not_installed" or "installed"
	// InCatalog is false for a plugin that is only registered in
	// plugins.json: it can be configured and removed, not installed or updated.
	InCatalog bool `json:"in_catalog"`
	// State is what an installed plugin answers now: "ready", "not_ready" or
	// "stopped" (gleann starts a stopped plugin when it needs it).
	State string `json:"state,omitempty"`
	// InstalledVersion is the version the running plugin reports, else the one
	// it was registered with.
	InstalledVersion string `json:"installed_version,omitempty"`
}

// handleListPlugins returns the plugin catalog and current install status,
// followed by the registered plugins that the catalog does not know.
// GET /api/plugins
func (s *Server) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	reg, err := gleann.LoadPlugins()
	if err != nil {
		reg = &gleann.PluginRegistry{}
	}
	installed := make(map[string]*gleann.Plugin, len(reg.Plugins))
	for i := range reg.Plugins {
		installed[reg.Plugins[i].Name] = &reg.Plugins[i]
	}

	entries := []pluginEntry{}
	for _, meta := range gleann.FetchPluginCatalog() {
		e := pluginEntry{PluginMeta: meta, Status: "not_installed", InCatalog: true}
		if installed[meta.Name] != nil {
			e.Status = "installed"
		}
		entries = append(entries, e)
	}
	known := len(entries)
	for i := range reg.Plugins {
		p := &reg.Plugins[i]
		if p.Name == "" || slices.ContainsFunc(entries[:known], func(e pluginEntry) bool { return e.Name == p.Name }) {
			continue
		}
		// Whether it has a settings form is not known before it is asked;
		// the settings request answers 501 when it has none.
		entries = append(entries, pluginEntry{Status: "installed", PluginMeta: gleann.PluginMeta{
			Name: p.Name, Extensions: p.Extensions, HasSettings: true,
			Description: "Registered in plugins.json; not in the plugin catalog.",
		}})
	}

	// The health requests are short, but one that hangs must not add up.
	var wg sync.WaitGroup
	for i := range entries {
		p := installed[entries[i].Name]
		if p == nil {
			continue
		}
		wg.Add(1)
		go func(e *pluginEntry) {
			defer wg.Done()
			e.State, e.InstalledVersion = pluginState(p)
		}(&entries[i])
	}
	wg.Wait()

	writeJSON(w, http.StatusOK, map[string]any{"plugins": entries})
}

// pluginState asks a registered plugin for its health, without starting it.
func pluginState(p *gleann.Plugin) (state, version string) {
	h, err := (&gleann.PluginManager{}).PingPlugin(p)
	var ue *url.Error
	switch {
	case errors.As(err, &ue) && ue.Timeout():
		return "not_ready", p.Version // it runs, and does not answer in time
	case err != nil || h == nil:
		return "stopped", p.Version
	case h.Version != "":
		version = h.Version
	default:
		version = p.Version
	}
	if !h.Ready {
		return "not_ready", version
	}
	return "ready", version
}

// catalogPlugin returns the catalog entry called name, or nil.
func catalogPlugin(name string) *gleann.PluginMeta {
	catalog := gleann.FetchPluginCatalog()
	for i := range catalog {
		if catalog[i].Name == name {
			return &catalog[i]
		}
	}
	return nil
}

// submitPluginTask runs work in the background and shows its progress lines on
// the task; work returns the line to end with.
func (s *Server) submitPluginTask(work func(progress chan<- string) (string, error)) string {
	return s.bgManager.Submit(background.TaskTypeCustom, func(progress func(pct float64, msg string)) error {
		lines := make(chan string, 100)
		var result string
		var err error
		go func() {
			defer close(lines)
			result, err = work(lines)
		}()
		for msg := range lines {
			progress(0.5, msg) // approximate progress
		}
		if err != nil {
			return err
		}
		progress(1.0, "Completed: "+result)
		return nil
	})
}

// updatablePlugin returns the catalog entry of the installed plugin the request
// names, or answers the request and returns nil.
func (s *Server) updatablePlugin(w http.ResponseWriter, r *http.Request) *gleann.PluginMeta {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid plugin name: "+err.Error())
		return nil
	}
	meta := catalogPlugin(name)
	if meta == nil {
		writeError(w, http.StatusNotFound, "plugin not found in catalog")
		return nil
	}
	if installed, err := gleann.PluginInstalled(name); err != nil {
		writeInternalError(w, http.StatusInternalServerError, "could not read the plugin registry", err)
		return nil
	} else if !installed {
		writeError(w, http.StatusNotFound, fmt.Sprintf("plugin %q is not installed", name))
		return nil
	}
	return meta
}

// handleCheckPluginUpdate compares an installed plugin with its latest release.
// GET /api/plugins/{name}/update
func (s *Server) handleCheckPluginUpdate(w http.ResponseWriter, r *http.Request) {
	// It asks GitHub: not for a request that a page of another origin caused.
	if s.refuseForeignBrowserRequest(w, r) {
		return
	}
	meta := s.updatablePlugin(w, r)
	if meta == nil {
		return
	}
	res, _, err := gleann.CheckPluginUpdate(r.Context(), *meta)
	if err != nil {
		writeInternalError(w, http.StatusBadGateway, "could not look up the latest release", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"installed": res.Installed, "latest": res.Latest, "newer": res.Newer})
}

// handleUpdatePlugin updates an installed plugin from its latest release in the
// background, as `gleann plugin update <name>` does.
// POST /api/plugins/{name}/update
func (s *Server) handleUpdatePlugin(w http.ResponseWriter, r *http.Request) {
	meta := s.updatablePlugin(w, r)
	if meta == nil {
		return
	}
	taskID := s.submitPluginTask(func(progress chan<- string) (string, error) {
		res, err := gleann.UpdatePlugin(s.lifetime(), *meta, false, progress)
		if err != nil {
			return "", err
		}
		if !res.Newer {
			return fmt.Sprintf("%s is up to date (%s)", meta.Name, res.Installed), nil
		}
		// Stop the copy this server started: the next use starts the new one.
		s.closePluginManager()
		return fmt.Sprintf("%s updated to %s", meta.Name, res.Latest), nil
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id": taskID,
		"message": "update started in background",
	})
}

// handleInstallPlugin spawns a background task to install a plugin.
// POST /api/plugins/{name}/install
func (s *Server) handleInstallPlugin(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid plugin name: "+err.Error())
		return
	}

	meta := catalogPlugin(name)
	if meta == nil {
		writeError(w, http.StatusNotFound, "plugin not found in catalog")
		return
	}

	taskID := s.submitPluginTask(func(progress chan<- string) (string, error) {
		return gleann.InstallPlugin(*meta, progress)
	})

	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id": taskID,
		"message": "installation started in background",
	})
}

// handleUninstallPlugin uninstalls a plugin.
// DELETE /api/plugins/{name}
func (s *Server) handleUninstallPlugin(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid plugin name: "+err.Error())
		return
	}

	installed, err := gleann.PluginInstalled(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !installed {
		writeError(w, http.StatusNotFound, fmt.Sprintf("plugin %q is not installed", name))
		return
	}

	// Stop any running plugin manager processes before uninstalling binaries.
	s.closePluginManager()

	result, err := gleann.UninstallPlugin(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}

// pluginRetryMinAge is how old a remembered plugin start failure must be before
// the settings and models screens start the plugin again.
const pluginRetryMinAge = 5 * time.Second

// pluginStart is a start of one plugin that requests share.
type pluginStart struct {
	done chan struct{}
	err  error
}

// ensurePluginStarted makes sure the plugin runs, for a request on ctx. The
// start itself does not belong to the request: it runs on the server's
// lifetime, bounded by the start timeout, and requests for the same plugin
// join it. A request that ends (the route's deadline is shorter than a slow
// plugin's start) only stops waiting, so the start is never killed and begun
// again by the next request; a start that fails or times out is recorded by
// the manager like any other. A request that is already gone does not begin a
// start.
func (s *Server) ensurePluginStarted(ctx context.Context, mgr *gleann.PluginManager, plugin *gleann.Plugin, minAge time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.startsMu.Lock()
	st := s.starts[plugin.Name]
	if st == nil {
		st = &pluginStart{done: make(chan struct{})}
		if s.starts == nil {
			s.starts = map[string]*pluginStart{}
		}
		s.starts[plugin.Name] = st
		if s.startsCancel == nil {
			s.startsCtx, s.startsCancel = context.WithCancel(s.lifetime())
		}
		startCtx := s.startsCtx
		s.startsWG.Add(1)
		go func(p gleann.Plugin) {
			defer s.startsWG.Done()
			mgr.ForgetStartFailureOlderThan(p.Name, minAge)
			st.err = mgr.EnsurePluginRunningContext(startCtx, &p)
			s.startsMu.Lock()
			delete(s.starts, p.Name)
			s.startsMu.Unlock()
			close(st.done)
		}(*plugin)
	}
	s.startsMu.Unlock()
	select {
	case <-st.done:
		return st.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pluginManager returns the manager used to reach (and, when needed, start)
// registered plugins for settings requests.
func (s *Server) pluginManager() (*gleann.PluginManager, error) {
	s.pluginMu.Lock()
	defer s.pluginMu.Unlock()
	if s.pluginMgr == nil {
		m, err := gleann.NewPluginManager()
		if err != nil {
			return nil, err
		}
		s.pluginMgr = m
	}
	s.pluginMgr.SetStartTimeout(s.cfg().PluginStartTimeout)
	return s.pluginMgr, nil
}

// closePluginManager stops plugins this server had to start.
func (s *Server) closePluginManager() {
	// Starts that requests began (ensurePluginStarted) end first: they use the
	// manager and must not outlive it.
	s.startsMu.Lock()
	cancel := s.startsCancel
	s.startsCancel = nil
	s.startsMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.startsWG.Wait()
	s.pluginMu.Lock()
	m := s.pluginMgr
	s.pluginMgr = nil
	s.pluginMu.Unlock()
	if m != nil {
		m.Close()
	}
}

// handlePluginSettings proxies a plugin's own settings form so the web UI can
// render and save it without knowing anything about the plugin:
//
//	GET /api/plugins/{name}/settings  -> the plugin's GET /settings (fields + values)
//	PUT /api/plugins/{name}/settings  -> the plugin's PUT /settings ({"values":{...}})
//
// The plugin is started first when it is registered but not running. Only the
// /settings path of the registered plugin URL is ever contacted.
func (s *Server) handlePluginSettings(w http.ResponseWriter, r *http.Request) {
	s.proxyPlugin(w, r, "/settings", "this plugin has no web-editable settings")
}

// handlePluginModels proxies a plugin's model catalog the same way:
//
//	GET  /api/plugins/{name}/models -> the plugin's GET /models (models + download state)
//	POST /api/plugins/{name}/models -> the plugin's POST /models ({"id":...}: start a download)
func (s *Server) handlePluginModels(w http.ResponseWriter, r *http.Request) {
	s.proxyPlugin(w, r, "/models", "this plugin offers no model downloads")
}

// proxyPlugin forwards r to path on the named registered plugin; missing is
// the 501 message for a plugin without that path.
func (s *Server) proxyPlugin(w http.ResponseWriter, r *http.Request, path, missing string) {
	// A GET starts the plugin process when it is not running, and a browser
	// sends a GET for any page without preflight: refuse one that a page of
	// another origin caused (the unsafe methods pass the CSRF guard already).
	if r.Method == http.MethodGet && s.refuseForeignBrowserRequest(w, r) {
		return
	}
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid plugin name: "+err.Error())
		return
	}
	reg, err := gleann.LoadPlugins()
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "could not read the plugin registry", err)
		return
	}
	var plugin *gleann.Plugin
	for i := range reg.Plugins {
		if reg.Plugins[i].Name == name {
			plugin = &reg.Plugins[i]
			break
		}
	}
	if plugin == nil || plugin.URL == "" {
		writeError(w, http.StatusNotFound, "plugin is not installed")
		return
	}

	mgr, err := s.pluginManager()
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "could not start the plugin manager", err)
		return
	}
	// A person opened this screen: an earlier failed start (a minute of
	// memory kept for bulk reads) must not make it answer 502 for that long.
	// But the screen polls (the model catalog every second while a download
	// runs), so only a failure that is a few seconds old is forgotten: a
	// broken plugin is started at most once per interval, not once per poll.
	minAge := s.pluginRetryMinAge
	if minAge <= 0 {
		minAge = pluginRetryMinAge
	}
	if err := s.ensurePluginStarted(r.Context(), mgr, plugin, minAge); err != nil {
		if r.Context().Err() != nil {
			// The request ended while the plugin was still starting (the
			// start goes on without it). The deadline middleware answers 504
			// at the same moment; answer the same, so that the two writes
			// can never disagree (a 502 racing the 504).
			writeError(w, http.StatusGatewayTimeout, "the plugin is still starting; try again shortly")
			return
		}
		msg := "plugin is not running and could not be started"
		var un *gleann.PluginUnavailableError
		if errors.As(err, &un) {
			msg = un.Describe() // path-free by contract
		}
		writeInternalError(w, http.StatusBadGateway, msg, err)
		return
	}

	var body io.Reader
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		body = http.MaxBytesReader(w, r.Body, 1<<20)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, strings.TrimRight(plugin.URL, "/")+path, body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	mgr.AuthorizeRequest(req, plugin)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		writeInternalError(w, http.StatusBadGateway, "plugin request failed", err)
		return
	}
	defer resp.Body.Close()
	// A 404 on GET (or on /settings) means a plugin without the path; a 404
	// on POST /models is the plugin's own "unknown model" and is passed on.
	if resp.StatusCode == http.StatusNotFound && (r.Method == http.MethodGet || path == "/settings") {
		writeError(w, http.StatusNotImplemented, missing)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 4<<20))
}
