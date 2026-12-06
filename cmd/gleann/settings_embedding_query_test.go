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

// embedding_query_timeout is in the settings registry, saved by PUT
// /api/settings, applied to the running server, validated, and reachable
// through `gleann config set` and the saved config.
func TestSettingsAPIEmbeddingQueryTimeout(t *testing.T) {
	h, srv, path := proxyHeadersFixture(t)
	t.Setenv(gleann.EmbeddingQueryTimeoutEnv, "")

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var form struct {
		Fields []struct {
			Key     string `json:"key"`
			Default any    `json:"default"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range form.Fields {
		if f.Key == "embedding_query_timeout" {
			found = true
			if f.Default != "10s" {
				t.Errorf("default %v, want 10s", f.Default)
			}
		}
	}
	if !found {
		t.Fatal("GET /api/settings does not list embedding_query_timeout")
	}
	if w := settingsPut(h, `{"values":{"embedding_query_timeout":"45s"}}`); w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if got := gleann.ResolveEmbeddingQueryTimeout(srv.CurrentConfig().EmbeddingQueryTimeout); got != 45*time.Second {
		t.Fatalf("effective timeout %v", got)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"embedding_query_timeout": "45s"`) && !strings.Contains(string(data), `"embedding_query_timeout":"45s"`) {
		t.Fatalf("not saved: %s", data)
	}
	for _, bad := range []string{"soon", "0s", "-1s", "10"} {
		if w := settingsPut(h, `{"values":{"embedding_query_timeout":"`+bad+`"}}`); w.Code < 400 {
			t.Errorf("%q accepted: %d", bad, w.Code)
		}
	}
}

func TestConfigSetEmbeddingQueryTimeout(t *testing.T) {
	cfg := &tui.OnboardResult{}
	if disp, err := applyConfigSet(cfg, "embedding_query_timeout", " 30s "); err != nil || cfg.EmbeddingQueryTimeout != "30s" || disp != "30s" {
		t.Fatalf("set: %q %v (%q)", disp, err, cfg.EmbeddingQueryTimeout)
	}
	if _, err := applyConfigSet(cfg, "embedding-query-timeout", "1m"); err != nil || cfg.EmbeddingQueryTimeout != "1m" {
		t.Fatalf("dashed alias: %v (%q)", err, cfg.EmbeddingQueryTimeout)
	}
	for _, bad := range []string{"soon", "0", "0s", "-1m", "30"} {
		if _, err := applyConfigSet(cfg, "embedding_query_timeout", bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if _, err := applyConfigSet(cfg, "embedding_query_timeout", ""); err != nil || cfg.EmbeddingQueryTimeout != "" {
		t.Fatalf("empty must clear: %v %q", err, cfg.EmbeddingQueryTimeout)
	}
}

func TestSavedEmbeddingQueryTimeoutReachesConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := tui.SaveConfig(tui.OnboardResult{EmbeddingQueryTimeout: "45s", Completed: true}); err != nil {
		t.Fatal(err)
	}
	cfg := gleann.DefaultConfig()
	applySavedConfig(&cfg, nil)
	if cfg.EmbeddingQueryTimeout != "45s" {
		t.Fatalf("EmbeddingQueryTimeout = %q, want the saved value", cfg.EmbeddingQueryTimeout)
	}
}
