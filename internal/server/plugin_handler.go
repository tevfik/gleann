package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/pkg/gleann"
)

// handleListPlugins returns the plugin catalog and current install status.
// GET /api/plugins
func (s *Server) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	catalog := gleann.FetchPluginCatalog()

	installedPlugins, err := gleann.LoadPlugins()
	if err != nil {
		installedPlugins = &gleann.PluginRegistry{}
	}

	type pluginResponse struct {
		gleann.PluginMeta
		Status string `json:"status"` // "not_installed" or "installed"
	}

	var response []pluginResponse
	for _, meta := range catalog {
		status := "not_installed"
		for _, installed := range installedPlugins.Plugins {
			if installed.Name == meta.Name {
				status = "installed"
				break
			}
		}

		response = append(response, pluginResponse{
			PluginMeta: meta,
			Status:     status,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"plugins": response})
}

// handleInstallPlugin spawns a background task to install a plugin.
// POST /api/plugins/{name}/install
func (s *Server) handleInstallPlugin(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid plugin name: "+err.Error())
		return
	}

	catalog := gleann.FetchPluginCatalog()
	var meta *gleann.PluginMeta
	for i, c := range catalog {
		if c.Name == name {
			meta = &catalog[i]
			break
		}
	}

	if meta == nil {
		writeError(w, http.StatusNotFound, "plugin not found in catalog")
		return
	}

	taskID := s.bgManager.Submit(
		background.TaskTypeCustom,
		func(progress func(pct float64, msg string)) error {
			progressCh := make(chan string, 100)

			var installErr error
			var result string

			go func() {
				defer close(progressCh)
				result, installErr = gleann.InstallPlugin(*meta, progressCh)
			}()

			for msg := range progressCh {
				progress(0.5, msg) // approximate progress
			}

			if installErr != nil {
				return installErr
			}

			progress(1.0, fmt.Sprintf("Completed: %s", result))
			return nil
		},
	)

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
