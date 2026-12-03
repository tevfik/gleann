package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/server"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

func proxyHeadersFixture(t *testing.T) (http.Handler, *server.Server, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", "")
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = filepath.Join(home, "indexes")
	srv := server.NewServer(cfg, "127.0.0.1:0", "test")
	return settingsHandler(srv, nil, cfg, nil), srv, filepath.Join(home, ".gleann", "config.json")
}

func settingsPut(h http.Handler, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// GET /api/settings lists proxy_response_headers in the services group, and PUT changes it: the running server
// uses the new list at once (no restart is asked for), config.json holds a list, and refused names are not saved.
func TestSettingsAPIProxyResponseHeaders(t *testing.T) {
	h, srv, path := proxyHeadersFixture(t)

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var form struct {
		Fields []struct {
			Key   string `json:"key"`
			Group string `json:"group"`
			Type  string `json:"type"`
			Apply string `json:"apply"`
			Value any    `json:"value"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	group := map[string]string{}
	for _, f := range form.Fields {
		group[f.Key] = f.Group
		if f.Key == "proxy_response_headers" && (f.Apply != "live" || f.Type != "text") {
			t.Errorf("proxy_response_headers: apply %q type %q", f.Apply, f.Type)
		}
	}
	if group["proxy_response_headers"] == "" || group["proxy_response_headers"] != group["proxy_mode"] ||
		group["proxy_response_headers"] != group["proxy_context_intro"] {
		t.Fatalf("groups: headers %q, mode %q, intro %q", group["proxy_response_headers"], group["proxy_mode"], group["proxy_context_intro"])
	}

	w := settingsPut(h, `{"values":{"proxy_response_headers":"x-upstream-budget, X-Timing"}}`)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"restart_required":true`) {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if got := srv.CurrentConfig().ProxyResponseHeaders; len(got) != 2 || got[0] != "x-upstream-budget" || got[1] != "X-Timing" {
		t.Fatalf("running config: %v", got)
	}
	var saved map[string]any
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &saved)
	if list, _ := saved["proxy_response_headers"].([]any); len(list) != 2 {
		t.Fatalf("config.json: %s", data)
	}

	// A refused name saves nothing and is reported per field.
	w = settingsPut(h, `{"values":{"proxy_response_headers":"X-Ok, Set-Cookie"}}`)
	if w.Code < 400 || !strings.Contains(w.Body.String(), "Set-Cookie") {
		t.Fatalf("Set-Cookie accepted: %d %s", w.Code, w.Body)
	}
	if got := srv.CurrentConfig().ProxyResponseHeaders; len(got) != 2 {
		t.Fatalf("a refused save changed the running config: %v", got)
	}

	// Clearing it removes the key.
	if w := settingsPut(h, `{"values":{"proxy_response_headers":""}}`); w.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "proxy_response_headers") || len(srv.CurrentConfig().ProxyResponseHeaders) != 0 {
		t.Fatalf("not cleared: %s", data)
	}
}

// gleann config set writes the key as a list (checking each name), config show prints it, and the server reads it
// back through applySavedConfig. There is no `config get` subcommand; `config show` is the read side.
func TestConfigSetProxyResponseHeaders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := &tui.OnboardResult{}
	disp, err := applyConfigSet(cfg, "proxy_response_headers", "X-Upstream-Budget, x-timing,,")
	if err != nil || disp != "X-Upstream-Budget, x-timing" || len(cfg.ProxyResponseHeaders) != 2 {
		t.Fatalf("set: %q %v %v", disp, err, cfg.ProxyResponseHeaders)
	}
	if _, err := applyConfigSet(cfg, "proxy_response_headers", "X-Ok,Connection"); err == nil || len(cfg.ProxyResponseHeaders) != 2 {
		t.Fatalf("Connection accepted: %v %v", err, cfg.ProxyResponseHeaders)
	}
	if err := tui.SaveConfig(*cfg); err != nil {
		t.Fatal(err)
	}
	if show := captureStdout(t, func() { cmdConfigShow() }); !strings.Contains(show, `"proxy_response_headers"`) || !strings.Contains(show, "x-timing") {
		t.Errorf("config show:\n%s", show)
	}
	got := gleann.DefaultConfig()
	applySavedConfig(&got, nil)
	if len(got.ProxyResponseHeaders) != 2 || got.ProxyResponseHeaders[1] != "x-timing" {
		t.Fatalf("applySavedConfig: %v", got.ProxyResponseHeaders)
	}
	if disp, err := applyConfigSet(cfg, "proxy-response-headers", ""); err != nil || len(cfg.ProxyResponseHeaders) != 0 || disp != `""` {
		t.Fatalf("clear: %q %v %v", disp, err, cfg.ProxyResponseHeaders)
	}
}

func rawConfigFile(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".gleann", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("config.json is not valid JSON: %v\n%s", err, data)
	}
	return m
}

func wantStringList(t *testing.T, how string, m map[string]any, want ...string) {
	t.Helper()
	list, ok := m["proxy_response_headers"].([]any)
	if !ok || len(list) != len(want) {
		t.Fatalf("%s: proxy_response_headers on disk = %#v, want the string array %v", how, m["proxy_response_headers"], want)
	}
	for i, w := range want {
		if list[i] != w {
			t.Fatalf("%s: proxy_response_headers on disk = %#v, want %v", how, list, want)
		}
	}
}

// Every way to write the key (gleann config set, PUT /api/settings, the registry the TUI screen saves through)
// leaves the same string array in config.json beside the keys that were there, and the value is read back by GET
// /api/settings, `gleann config show`, and a freshly started server's config.
func TestProxyResponseHeadersPersistThroughEveryPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", "")
	fSaveConfig(t, home, `{"embedding_provider":"ollama","embedding_model":"m"}`)

	readBack := func(how string, want ...string) {
		t.Helper()
		raw := rawConfigFile(t, home)
		wantStringList(t, how, raw, want...)
		if raw["embedding_provider"] != "ollama" || raw["embedding_model"] != "m" {
			t.Fatalf("%s: existing keys lost: %v", how, raw)
		}
		// config show
		if show := captureStdout(t, func() { cmdConfigShow() }); !strings.Contains(show, want[0]) {
			t.Fatalf("%s: config show lacks %s:\n%s", how, want[0], show)
		}
		// GET /api/settings, from a handler that loads the file afresh
		srv := server.NewServer(gleann.DefaultConfig(), "127.0.0.1:0", "test")
		w := httptest.NewRecorder()
		settingsHandler(srv, nil, gleann.DefaultConfig(), nil).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
		var form struct {
			Fields []struct {
				Key   string `json:"key"`
				Value any    `json:"value"`
			} `json:"fields"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &form); err != nil {
			t.Fatal(err)
		}
		var got any
		for _, f := range form.Fields {
			if f.Key == "proxy_response_headers" {
				got = f.Value
			}
		}
		if got != strings.Join(want, ", ") {
			t.Fatalf("%s: GET /api/settings value %#v, want %q", how, got, strings.Join(want, ", "))
		}
		// a restart: the config the server starts with
		fresh := gleann.DefaultConfig()
		applySavedConfig(&fresh, nil)
		if strings.Join(fresh.ProxyResponseHeaders, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: restarted config %v", how, fresh.ProxyResponseHeaders)
		}
	}

	// 1. gleann config set
	cmdConfigSet([]string{"proxy_response_headers", "X-Upstream-Budget,X-Other"})
	readBack("config set", "X-Upstream-Budget", "X-Other")

	// 2. PUT /api/settings
	srv := server.NewServer(gleann.DefaultConfig(), "127.0.0.1:0", "test")
	h := settingsHandler(srv, nil, gleann.DefaultConfig(), nil)
	if w := settingsPut(h, `{"values":{"proxy_response_headers":"X-Upstream-Budget, X-Two"}}`); w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	readBack("PUT", "X-Upstream-Budget", "X-Two")
	if got := srv.CurrentConfig().ProxyResponseHeaders; len(got) != 2 || got[1] != "X-Two" {
		t.Fatalf("the running server did not take the PUT: %v", got)
	}

	// 3. the registry the TUI settings screen edits and saves through
	reg := tui.Settings()
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, errs := reg.Update(c, map[string]any{"proxy_response_headers": "X-Tui, X-Screen"}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	readBack("TUI registry", "X-Tui", "X-Screen")

	// config set keeps working after the others, and clears.
	cmdConfigSet([]string{"proxy_response_headers", "X-Last"})
	readBack("config set again", "X-Last")
	cmdConfigSet([]string{"proxy_response_headers", ""})
	if _, ok := rawConfigFile(t, home)["proxy_response_headers"]; ok {
		t.Fatal("config set \"\" must remove the key")
	}
}

// Starting from a config.json with a value for every saved key and one this version does not know, `gleann config
// set` and PUT /api/settings each change one key and leave every other key as it was on disk.
func TestConfigWritersKeepEveryOtherKey(t *testing.T) {
	cases := []struct {
		name    string
		write   func(t *testing.T, home string)
		changed map[string]any
	}{
		{"config set", func(t *testing.T, home string) {
			cmdConfigSet([]string{"llm_model", "changed-llm"})
		}, map[string]any{"llm_model": "changed-llm"}},
		{"config set (list key)", func(t *testing.T, home string) {
			cmdConfigSet([]string{"proxy_response_headers", "X-Changed"})
		}, map[string]any{"proxy_response_headers": []any{"X-Changed"}}},
		{"PUT /api/settings", func(t *testing.T, home string) {
			cfg := gleann.DefaultConfig()
			srv := server.NewServer(cfg, "127.0.0.1:0", "test")
			w := settingsPut(settingsHandler(srv, nil, cfg, nil), `{"values":{"top_k":33}}`)
			if w.Code != http.StatusOK {
				t.Fatalf("PUT: %d %s", w.Code, w.Body)
			}
		}, map[string]any{"top_k": 33.0}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("GLEANN_PROXY_RESPONSE_HEADERS", "")
			var saved tui.OnboardResult
			fillSavedSentinel(t, reflect.ValueOf(&saved).Elem(), "")
			// Values the settings checks accept.
			saved.Auth, saved.StorageMode, saved.ProxyMode = "on", "store", "passthrough"
			saved.ServerAddr, saved.CORSOrigins, saved.ProxyResponseHeaders = "127.0.0.1:8081", []string{"https://a.example"}, []string{"X-Old"}
			saved.OpenAIBaseURL, saved.OllamaHost, saved.A2ABaseURL = "http://llm.example/v1", "http://h.example:11434", "https://a2a.example"
			saved.LLMProvider, saved.EmbeddingProvider, saved.Backend, saved.RerankProvider = "openai", "ollama", "hnsw", ""
			writeSavedConfigJSON(t, home, saved)
			path := filepath.Join(home, ".gleann", "config.json")
			data, _ := os.ReadFile(path)
			var before map[string]any
			_ = json.Unmarshal(data, &before)
			before["future_setting"] = map[string]any{"x": []any{1.0, "y"}}
			data, _ = json.MarshalIndent(before, "", "  ")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			c.write(t, home)
			after := rawConfigFile(t, home)
			for k, v := range before {
				want := v
				if nv, ok := c.changed[k]; ok {
					want = nv
				}
				if !reflect.DeepEqual(after[k], want) {
					t.Errorf("%s: key %s = %#v, want %#v", c.name, k, after[k], want)
				}
			}
		})
	}
}
