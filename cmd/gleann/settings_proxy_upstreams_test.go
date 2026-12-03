package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/server"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// PUT /api/settings changes proxy_upstreams: a valid list is saved in canonical form and used by the running
// server at once; an invalid entry saves nothing; GET shows the list.
func TestSettingsAPIProxyUpstreams(t *testing.T) {
	h, srv, path := proxyHeadersFixture(t)
	t.Setenv("GLEANN_PROXY_UPSTREAMS", "")

	w := settingsPut(h, `{"values":{"proxy_upstreams":" HTTP://10.0.0.20:8080/ , http://10.0.0.21:9998/v1 "}}`)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"restart_required":true`) {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if got := srv.CurrentConfig().ProxyUpstreams; len(got) != 2 || got[0] != "http://10.0.0.20:8080" || got[1] != "http://10.0.0.21:9998" {
		t.Fatalf("running config: %v", got)
	}
	var saved map[string]any
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &saved)
	if list, _ := saved["proxy_upstreams"].([]any); len(list) != 2 || list[0] != "http://10.0.0.20:8080" {
		t.Fatalf("config.json: %s", data)
	}

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var form struct {
		Fields []struct {
			Key   string `json:"key"`
			Apply string `json:"apply"`
			Value any    `json:"value"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range form.Fields {
		if f.Key == "proxy_upstreams" {
			found = true
			if f.Apply != "live" || f.Value != "http://10.0.0.20:8080, http://10.0.0.21:9998" {
				t.Errorf("GET: apply %q value %v", f.Apply, f.Value)
			}
		}
	}
	if !found {
		t.Fatal("GET /api/settings does not list proxy_upstreams")
	}

	before, _ := os.ReadFile(path)
	for _, bad := range []string{"http://10.0.0.30:8080, 10.0.0.31", "http://user:secretpw@10.0.0.32", "http://h/api"} {
		w = settingsPut(h, `{"values":{"proxy_upstreams":"`+bad+`"}}`)
		if w.Code < 400 || strings.Contains(w.Body.String(), "secretpw") {
			t.Fatalf("%q: %d %s", bad, w.Code, w.Body)
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || len(srv.CurrentConfig().ProxyUpstreams) != 2 {
		t.Fatalf("a refused save changed something:\n%s\n%s", before, after)
	}

	if w := settingsPut(h, `{"values":{"proxy_upstreams":""}}`); w.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "proxy_upstreams") || len(srv.CurrentConfig().ProxyUpstreams) != 0 {
		t.Fatalf("not cleared: %s", data)
	}
}

// gleann config set checks every entry and stores the canonical list; config show prints it and the server reads
// it back through applySavedConfig.
func TestConfigSetProxyUpstreams(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := &tui.OnboardResult{}
	disp, err := applyConfigSet(cfg, "proxy_upstreams", "HTTP://10.0.0.20:8080/, http://host-b:80,,")
	if err != nil || disp != "http://10.0.0.20:8080, http://host-b" || len(cfg.ProxyUpstreams) != 2 {
		t.Fatalf("set: %q %v %v", disp, err, cfg.ProxyUpstreams)
	}
	if _, err := applyConfigSet(cfg, "proxy_upstreams", "http://ok:1,http://u:pw@h"); err == nil || strings.Contains(err.Error(), ":pw@") || len(cfg.ProxyUpstreams) != 2 {
		t.Fatalf("userinfo accepted: %v %v", err, cfg.ProxyUpstreams)
	}
	if err := tui.SaveConfigExact(*cfg); err != nil {
		t.Fatal(err)
	}
	if show := captureStdout(t, func() { cmdConfigShow() }); !strings.Contains(show, `"proxy_upstreams"`) || !strings.Contains(show, "http://host-b") {
		t.Errorf("config show:\n%s", show)
	}
	got := gleann.DefaultConfig()
	applySavedConfig(&got, nil)
	if len(got.ProxyUpstreams) != 2 || got.ProxyUpstreams[1] != "http://host-b" {
		t.Fatalf("applySavedConfig: %v", got.ProxyUpstreams)
	}
	if disp, err := applyConfigSet(cfg, "proxy-upstreams", ""); err != nil || len(cfg.ProxyUpstreams) != 0 || disp != `""` {
		t.Fatalf("clear: %q %v %v", disp, err, cfg.ProxyUpstreams)
	}
}

// While GLEANN_PROXY_UPSTREAMS is set it replaces the list: GET shows the field as locked and a save that
// changes the list says so in "notices".
func TestSettingsAPIProxyUpstreamsEnvLocked(t *testing.T) {
	h, _, _ := proxyHeadersFixture(t)
	t.Setenv("GLEANN_PROXY_UPSTREAMS", "http://10.0.0.50:8080")
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var form struct {
		Fields []struct {
			Key         string `json:"key"`
			Placeholder string `json:"placeholder"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range form.Fields {
		if f.Key == "proxy_upstreams" {
			found = true
			if !strings.Contains(f.Placeholder, "GLEANN_PROXY_UPSTREAMS") {
				t.Errorf("placeholder %q does not show the lock", f.Placeholder)
			}
		}
	}
	if !found {
		t.Fatal("proxy_upstreams missing")
	}
	w := settingsPut(h, `{"values":{"proxy_upstreams":"http://10.0.0.20:8080"}}`)
	var out struct {
		Notices []struct{ Key, Message string } `json:"notices"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != http.StatusOK || len(out.Notices) != 1 || out.Notices[0].Key != "proxy_upstreams" ||
		!strings.Contains(out.Notices[0].Message, "GLEANN_PROXY_UPSTREAMS") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	t.Setenv("GLEANN_PROXY_UPSTREAMS", "")
	if w := settingsPut(h, `{"values":{"proxy_upstreams":"http://10.0.0.21:8080"}}`); strings.Contains(w.Body.String(), "notices") {
		t.Fatalf("a notice without the lock: %s", w.Body)
	}
}

// The environment locks the list and the config file also holds one: GET shows the list in effect (the
// environment's), marks the field in its label and help, and saving another setting leaves the file's list alone.
func TestSettingsAPIProxyUpstreamsEnvAndFileValue(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_PROXY_UPSTREAMS", " HTTP://10.0.0.50:8080/ ")
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".gleann", "config.json")
	if err := os.WriteFile(path, []byte(`{"proxy_upstreams":["http://10.0.0.20:8080"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = filepath.Join(home, "indexes")
	srv := server.NewServer(cfg, "127.0.0.1:0", "test")
	h := settingsHandler(srv, nil, cfg, nil)

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var form struct {
		Fields []struct {
			Key, Label, Help string
			Value            any `json:"value"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range form.Fields {
		if f.Key != "proxy_upstreams" {
			continue
		}
		found = true
		if f.Value != "http://10.0.0.50:8080" || !strings.Contains(f.Label, "GLEANN_PROXY_UPSTREAMS") ||
			!strings.HasPrefix(f.Help, "LOCKED") {
			t.Errorf("value %v, label %q, help %q", f.Value, f.Label, f.Help)
		}
	}
	if !found {
		t.Fatal("proxy_upstreams missing")
	}
	if w := settingsPut(h, `{"values":{"llm_model":"other-model"}}`); w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	data, _ := os.ReadFile(path)
	var saved map[string]any
	_ = json.Unmarshal(data, &saved)
	if list, _ := saved["proxy_upstreams"].([]any); len(list) != 1 || list[0] != "http://10.0.0.20:8080" {
		t.Fatalf("the file's list changed: %s", data)
	}
}
