package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// plugin_start_timeout is in the settings registry (TUI and web), saved by PUT /api/settings, applied to the
// running server at once, validated, and reachable through `gleann config set`.
func TestSettingsAPIPluginStartTimeout(t *testing.T) {
	h, srv, path := proxyHeadersFixture(t)
	t.Setenv(gleann.PluginStartTimeoutEnv, "")

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var form struct {
		Fields []struct {
			Key     string `json:"key"`
			Type    string `json:"type"`
			Apply   string `json:"apply"`
			Default any    `json:"default"`
			Value   any    `json:"value"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range form.Fields {
		if f.Key == "plugin_start_timeout" {
			found = true
			if f.Apply != "live" || f.Type != "text" || f.Default != "30s" {
				t.Errorf("GET: %+v", f)
			}
		}
	}
	if !found {
		t.Fatal("GET /api/settings does not list plugin_start_timeout")
	}

	w := settingsPut(h, `{"values":{"plugin_start_timeout":"4m"}}`)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"restart_required":true`) {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if got := srv.CurrentConfig().PluginStartTimeout; got != "4m" {
		t.Fatalf("running config: %q", got)
	}
	if got := gleann.ResolvePluginStartTimeout(srv.CurrentConfig().PluginStartTimeout); got != 4*time.Minute {
		t.Fatalf("effective timeout: %v", got)
	}
	data, _ := os.ReadFile(path)
	var saved map[string]any
	_ = json.Unmarshal(data, &saved)
	if saved["plugin_start_timeout"] != "4m" {
		t.Fatalf("config.json: %s", data)
	}

	// Round trip: GET shows what was saved.
	get = httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	for _, f := range form.Fields {
		if f.Key == "plugin_start_timeout" && f.Value != "4m" {
			t.Errorf("GET after PUT shows %v", f.Value)
		}
	}

	before, _ := os.ReadFile(path)
	for _, bad := range []string{"soon", "0", "0s", "-5s", "30"} {
		if w := settingsPut(h, `{"values":{"plugin_start_timeout":"`+bad+`"}}`); w.Code < 400 {
			t.Fatalf("%q was accepted: %d %s", bad, w.Code, w.Body)
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || srv.CurrentConfig().PluginStartTimeout != "4m" {
		t.Fatalf("a refused save changed something:\n%s\n%s", before, after)
	}

	if w := settingsPut(h, `{"values":{"plugin_start_timeout":""}}`); w.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "plugin_start_timeout") || srv.CurrentConfig().PluginStartTimeout != "" {
		t.Fatalf("not cleared: %s", data)
	}
}

func TestConfigSetPluginStartTimeout(t *testing.T) {
	cfg := &tui.OnboardResult{}
	disp, err := applyConfigSet(cfg, "plugin_start_timeout", " 4m ")
	if err != nil || cfg.PluginStartTimeout != "4m" || disp != "4m" {
		t.Fatalf("set 4m: %q %v (%q)", disp, err, cfg.PluginStartTimeout)
	}
	if _, err := applyConfigSet(cfg, "plugin-start-timeout", "90s"); err != nil || cfg.PluginStartTimeout != "90s" {
		t.Fatalf("dashed alias: %v (%q)", err, cfg.PluginStartTimeout)
	}
	for _, bad := range []string{"soon", "0", "0s", "-1m", "30"} {
		if _, err := applyConfigSet(cfg, "plugin_start_timeout", bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if cfg.PluginStartTimeout != "90s" {
		t.Fatalf("a refused value changed the setting: %q", cfg.PluginStartTimeout)
	}
	if _, err := applyConfigSet(cfg, "plugin_start_timeout", ""); err != nil || cfg.PluginStartTimeout != "" {
		t.Fatalf("empty must clear: %v %q", err, cfg.PluginStartTimeout)
	}
}

// A saved plugin_start_timeout reaches the config the commands run with.
func TestSavedPluginStartTimeoutReachesConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := tui.SaveConfig(tui.OnboardResult{PluginStartTimeout: "4m", Completed: true}); err != nil {
		t.Fatal(err)
	}
	cfg := gleann.DefaultConfig()
	applySavedConfig(&cfg, nil)
	if cfg.PluginStartTimeout != "4m" {
		t.Fatalf("PluginStartTimeout = %q, want the saved value", cfg.PluginStartTimeout)
	}
}
