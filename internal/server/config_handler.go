package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/tevfik/gleann/internal/cfgfile"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
)

// handleGetConfig returns the server configuration with secrets redacted
// (see gleann.Config.Redacted).
// SetRuntimeOverrides records config keys that were rewritten at start-up and
// must not be persisted unless the user changes them explicitly.
func (s *Server) SetRuntimeOverrides(keys []string) {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	s.overridesMu.Lock()
	s.runtimeOverrides = m
	s.overridesMu.Unlock()
}

// handleGetConfig returns the effective config plus, under
// "runtime_overrides", the persisted value of every key that differs because
// of start-up resolution (so a UI can show "effective X, saved Y").
func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	raw, err := json.Marshal(s.cfg().Redacted())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	s.overridesMu.RLock()
	n := len(s.runtimeOverrides)
	s.overridesMu.RUnlock()
	if n > 0 {
		disk := readPersistedConfigMap()
		ov := map[string]any{}
		s.overridesMu.RLock()
		for k := range s.runtimeOverrides {
			ov[k] = disk[k]
		}
		s.overridesMu.RUnlock()
		for k := range ov {
			if isSecretKey(k) {
				ov[k] = gleann.RedactedSecret
			}
		}
		out["runtime_overrides"] = ov
	}
	writeJSON(w, http.StatusOK, out)
}

func isSecretKey(k string) bool {
	return k == "openai_api_key" || k == "ollama_api_key" || k == "embedding_api_key"
}

// readPersistedConfigMap returns ~/.gleann/config.json as a raw map (empty on
// any error).
func readPersistedConfigMap() map[string]any {
	m := map[string]any{}
	if p, err := serverConfigPath(); err == nil {
		if data, err := fsretry.ReadFile(p); err == nil {
			_ = json.Unmarshal(data, &m)
		}
	}
	return m
}

// withoutRuntimeOverrides returns cfg with every overridden key that the
// client left at its runtime value reset to the persisted value, so a UI Save
// cannot write the embedded-server URL or a fallback model to disk.
// Keys the client actually changed are kept (and returned in changed).
func (s *Server) withoutRuntimeOverrides(cfg, runtime gleann.Config) (out gleann.Config, changed []string) {
	s.overridesMu.RLock()
	defer s.overridesMu.RUnlock()
	if len(s.runtimeOverrides) == 0 {
		return cfg, nil
	}
	cm, rm, disk := configToMap(cfg), configToMap(runtime), readPersistedConfigMap()
	for k := range s.runtimeOverrides {
		if reflect.DeepEqual(cm[k], rm[k]) {
			if v, ok := disk[k]; ok {
				cm[k] = v
			} else {
				delete(cm, k)
			}
		} else {
			changed = append(changed, k)
		}
	}
	raw, _ := json.Marshal(cm)
	var res gleann.Config
	if err := json.Unmarshal(raw, &res); err != nil {
		return cfg, nil
	}
	res.EmbedderResolver = cfg.EmbedderResolver
	res.EmbeddedEmbedding = cfg.EmbeddedEmbedding
	return res, changed
}

func configToMap(c gleann.Config) map[string]any {
	raw, _ := json.Marshal(c)
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return m
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || !json.Valid(body) {
		writeError(w, http.StatusBadRequest, "invalid config JSON")
		return
	}

	// Serialise concurrent updates so the merge below always sees the config
	// it is replacing.
	configUpdateMu.Lock()
	defer configUpdateMu.Unlock()

	// The body is applied on top of the running config: a field it leaves
	// out keeps its value. It used to be decoded into a zero Config, so a
	// partial update reset everything else, the HNSW settings included (a
	// zero HNSWConfig builds without the neighbour heuristic). The running
	// config is copied through JSON so that decoding never writes into maps
	// or slices it shares.
	prev := s.cfg()
	base, err := json.Marshal(prev)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encoding the current config: "+err.Error())
		return
	}
	var newConfig gleann.Config
	if err := json.Unmarshal(base, &newConfig); err != nil {
		writeError(w, http.StatusInternalServerError, "copying the current config: "+err.Error())
		return
	}
	if err := json.Unmarshal(body, &newConfig); err != nil {
		writeError(w, http.StatusBadRequest, "invalid config JSON")
		return
	}
	if changed := changedHTTPProtected(prev, newConfig); len(changed) > 0 {
		writeError(w, http.StatusForbidden, httpProtectedMessage(changed))
		return
	}
	// proxy_upstreams is checked like a settings save, and stored in canonical form, when this update changes it.
	if !slices.Equal(prev.ProxyUpstreams, newConfig.ProxyUpstreams) {
		norm, err := gleann.NormalizeProxyUpstreams(newConfig.ProxyUpstreams)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		newConfig.ProxyUpstreams = norm
	}
	if v := newConfig.PluginStartTimeout; v != "" && v != prev.PluginStartTimeout {
		if _, err := gleann.ParsePluginStartTimeout(v); err != nil {
			writeError(w, http.StatusBadRequest, "plugin_start_timeout: "+err.Error())
			return
		}
	}
	if v := newConfig.AudioLanguage; v != "" && v != prev.AudioLanguage {
		norm, err := gleann.ParseAudioLanguage(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "audio_language: "+err.Error())
			return
		}
		newConfig.AudioLanguage = norm
	}
	if v := newConfig.EmbeddingQueryTimeout; v != "" && v != prev.EmbeddingQueryTimeout {
		if _, err := gleann.ParseEmbeddingQueryTimeout(v); err != nil {
			writeError(w, http.StatusBadRequest, "embedding_query_timeout: "+err.Error())
			return
		}
	}
	if newConfig.MultimodalModel != "" && newConfig.MultimodalModel != prev.MultimodalModel {
		caps := multimodal.DetectCapabilities(newConfig.OllamaHost, newConfig.MultimodalModel)
		if !caps.Vision {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Model '%s' does not support vision capabilities. Please select a valid multimodal model (e.g., minicpm-v, llava).", newConfig.MultimodalModel))
			return
		}
	}

	// The web UI round-trips redacted secrets: the sentinel means "keep the
	// current value", an empty string means "clear".
	newConfig.RestoreRedactedSecrets(prev)
	// Never send stored redacted API keys to a different endpoint when the
	// client moved a base URL/host without explicitly supplying a new key.
	var rawBody map[string]json.RawMessage
	_ = json.Unmarshal(body, &rawBody)
	sentKey := func(field string) bool {
		if raw, ok := rawBody[field]; ok {
			var s string
			return json.Unmarshal(raw, &s) == nil && s != "" && s != gleann.RedactedSecret
		}
		return false
	}
	normURL := func(u string) string {
		u = gleann.NormalizeOpenAIBaseURL(u)
		if p, err := url.Parse(u); err == nil && p.Host != "" {
			p.Scheme, p.Host = strings.ToLower(p.Scheme), strings.ToLower(p.Host)
			return p.String()
		}
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
	}
	if prev.EmbeddingAPIKey != "" && newConfig.EmbeddingAPIKey == prev.EmbeddingAPIKey && !sentKey("embedding_api_key") {
		eff := func(c gleann.Config) string {
			if c.EmbeddingBaseURL != "" {
				return c.EmbeddingBaseURL
			}
			return c.OpenAIBaseURL
		}
		if normURL(eff(prev)) != normURL(eff(newConfig)) {
			newConfig.EmbeddingAPIKey = ""
		}
	}
	if prev.OpenAIAPIKey != "" && newConfig.OpenAIAPIKey == prev.OpenAIAPIKey && !sentKey("openai_api_key") {
		if normURL(prev.OpenAIBaseURL) != normURL(newConfig.OpenAIBaseURL) {
			newConfig.OpenAIAPIKey = ""
		}
	}
	if prev.OllamaAPIKey != "" && newConfig.OllamaAPIKey == prev.OllamaAPIKey && !sentKey("ollama_api_key") {
		if normURL(prev.OllamaHost) != normURL(newConfig.OllamaHost) {
			newConfig.OllamaAPIKey = ""
		}
	}
	if err := newConfig.ApplyStorageMode(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Non-serialisable fields cannot come from the client; keep them.
	newConfig.EmbedderResolver = prev.EmbedderResolver
	newConfig.EmbeddedEmbedding = prev.EmbeddedEmbedding

	// Persist first so the in-memory config never diverges from what a
	// restart would load. Start-up-only overrides (embedded llama-server URL,
	// provider fallback) are not written unless the user changed them.
	toSave, changedOverrides := s.withoutRuntimeOverrides(newConfig, prev)
	if err := saveServerConfig(prev, toSave); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}

	s.ApplyConfig(newConfig)
	if len(changedOverrides) > 0 {
		s.overridesMu.Lock()
		for _, k := range changedOverrides {
			delete(s.runtimeOverrides, k) // now an explicit user choice
		}
		s.overridesMu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ApplyConfig makes cfg the running config: it builds a new embedder and
// drops the cached searchers (each is closed once in-flight requests release
// it). POST /api/config and the settings registry (PUT /api/settings) call it
// after saving.
func (s *Server) ApplyConfig(cfg gleann.Config) {
	_ = cfg.ApplyStorageMode()
	embedder := embedding.NewComputer(embedding.OptionsFromConfig(cfg, cfg.EmbeddingModel))
	s.cfgMu.Lock()
	s.config = cfg
	s.embedder = embedder
	s.cfgMu.Unlock()
	// Drop cached searchers and clear memoryPool entity handles so they pick
	// up the new embedder/config lazily.
	s.invalidateAllSearchers()
	if s.memoryPool != nil {
		s.memoryPool.mu.Lock()
		s.memoryPool.handles = make(map[string]gleann.MemoryService)
		s.memoryPool.mu.Unlock()
	}
}

// CurrentConfig returns the running config.
func (s *Server) CurrentConfig() gleann.Config { return s.cfg() }

// configUpdateMu serialises handleUpdateConfig (read-merge-write of the
// config file and the in-memory config).
var configUpdateMu sync.Mutex

// WithConfigUpdateLock runs fn while holding the server config update lock so
// PUT /api/settings and PUT /api/config do not interleave disk writes.
func WithConfigUpdateLock(fn func() error) error {
	configUpdateMu.Lock()
	defer configUpdateMu.Unlock()
	return fn()
}

// serverConfigPath returns <configDir>/config.json, honouring GLEANN_CONFIG_DIR.
func serverConfigPath() (string, error) {
	dir, err := configpath.GetConfigDir()
	if err != nil {
		return "", fmt.Errorf("config dir: %w", err)
	}
	return filepath.Join(dir, "config.json"), nil
}

// serverConfigMap is cfg as the keys config.json holds: gleann.Config's own keys plus the flat reranker keys every
// command reads (rerank_enabled / rerank_model / rerank_provider, see cmd/gleann applySavedReranker), so a save from
// here reaches the CLI, the MCP server and the TUI as well.
func serverConfigMap(cfg gleann.Config) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("re-decode config: %w", err)
	}
	m["rerank_enabled"] = cfg.SearchConfig.UseReranker
	if v := cfg.SearchConfig.RerankerConfig.Model; v != "" {
		m["rerank_model"] = v
	}
	if v := cfg.SearchConfig.RerankerConfig.Provider; v != "" {
		m["rerank_provider"] = string(v)
	}
	if v := cfg.SearchConfig.RerankerConfig.BaseURL; v != "" {
		m["rerank_url"] = v
	}
	if v := cfg.SearchConfig.RerankerConfig.MaxDocChars; v != 0 {
		m["rerank_max_chars"] = v
	}
	// use_mmap carries omitempty, but false differs from absent (true) when the file is read again.
	for k, on := range map[string]bool{"hnsw_config": cfg.HNSWConfig.UseMmap, "diskann_config": cfg.DiskANNConfig.UseMmap} {
		if sub, ok := m[k].(map[string]any); ok {
			sub["use_mmap"] = on
		}
	}
	return m, nil
}

// saveServerConfig writes the difference between prev (the config that was running) and cfg to
// ~/.gleann/config.json through internal/cfgfile, the one writer of that file: a key whose value did not change
// keeps its value on disk (a setting edited elsewhere since start-up is not overwritten with the running one, and
// keys gleann.Config does not know are kept), a key that became empty is removed, and "completed" is set so
// auto-setup (EnsureConfig) won't overwrite user-saved settings on restart.
func saveServerConfig(prev, cfg gleann.Config) error {
	cfgPath, err := serverConfigPath()
	if err != nil {
		return err
	}
	next, err := serverConfigMap(cfg)
	if err != nil {
		return err
	}
	before, err := serverConfigMap(prev)
	if err != nil {
		return err
	}
	set := map[string]any{"completed": true}
	for k, v := range next {
		if ov, ok := before[k]; !ok || !reflect.DeepEqual(ov, v) {
			set[k] = v
		}
	}
	var remove []string
	for k := range before {
		if _, ok := next[k]; !ok {
			remove = append(remove, k)
		}
	}
	return cfgfile.Update(cfgPath, func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		// Inside the per-backend objects only the changed keys are written as well: a value that comes from a
		// flag or the environment of this process must not be saved along with another one.
		for _, k := range []string{"hnsw_config", "diskann_config", "faiss_config"} {
			sub, ok := set[k].(map[string]any)
			if !ok {
				continue
			}
			old, _ := before[k].(map[string]any)
			disk := map[string]any{}
			_ = json.Unmarshal(cur[k], &disk)
			for name, v := range sub {
				if ov, ok := old[name]; !ok || !reflect.DeepEqual(ov, v) {
					disk[name] = v
				}
			}
			for name := range old {
				if _, ok := sub[name]; !ok {
					delete(disk, name)
				}
			}
			set[k] = disk
		}
		return set, remove, nil
	})
}
