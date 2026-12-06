package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// audio_language is in the settings registry (TUI and web), saved by
// PUT /api/settings, applied to the running server at once and validated.
func TestSettingsAPIAudioLanguage(t *testing.T) {
	h, srv, path := proxyHeadersFixture(t)
	t.Setenv(gleann.AudioLanguageEnv, "")

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	var form struct {
		Fields []struct {
			Key   string `json:"key"`
			Type  string `json:"type"`
			Apply string `json:"apply"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &form); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range form.Fields {
		if f.Key == "audio_language" {
			found = true
			if f.Apply != "live" || f.Type != "text" {
				t.Errorf("GET: %+v", f)
			}
		}
	}
	if !found {
		t.Fatal("GET /api/settings does not list audio_language")
	}

	w := settingsPut(h, `{"values":{"audio_language":" TR "}}`)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"restart_required":true`) {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if got := srv.CurrentConfig().AudioLanguage; got != "tr" {
		t.Fatalf("running config: %q", got)
	}
	data, _ := os.ReadFile(path)
	var saved map[string]any
	_ = json.Unmarshal(data, &saved)
	if saved["audio_language"] != "tr" {
		t.Fatalf("config.json: %s", data)
	}

	before, _ := os.ReadFile(path)
	if w := settingsPut(h, `{"values":{"audio_language":"tr;rm"}}`); w.Code < 400 {
		t.Errorf("an invalid language was accepted: %d %s", w.Code, w.Body)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Errorf("a refused save changed config.json")
	}
}

func TestConfigSetAudioLanguage(t *testing.T) {
	cfg := &tui.OnboardResult{}
	disp, err := applyConfigSet(cfg, "audio_language", " TR ")
	if err != nil || cfg.AudioLanguage != "tr" || disp != "tr" {
		t.Fatalf("set tr: %q %v (%q)", disp, err, cfg.AudioLanguage)
	}
	if _, err := applyConfigSet(cfg, "audio-language", "pt-br"); err != nil || cfg.AudioLanguage != "pt-br" {
		t.Fatalf("dashed alias: %v (%q)", err, cfg.AudioLanguage)
	}
	if _, err := applyConfigSet(cfg, "audio_language", " TR, en,tr "); err != nil || cfg.AudioLanguage != "tr,en" {
		t.Fatalf("list: %v (%q)", err, cfg.AudioLanguage)
	}
	cfg.AudioLanguage = "pt-br"
	if _, err := applyConfigSet(cfg, "audio_language", "tr;rm"); err == nil || cfg.AudioLanguage != "pt-br" {
		t.Fatalf("an invalid value must be refused and change nothing: %v (%q)", err, cfg.AudioLanguage)
	}
	if _, err := applyConfigSet(cfg, "audio_language", "auto"); err != nil || cfg.AudioLanguage != "" {
		t.Fatalf("auto must clear: %v %q", err, cfg.AudioLanguage)
	}
}

// A saved audio_language reaches the config the commands run with.
func TestSavedAudioLanguageReachesConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := tui.SaveConfig(tui.OnboardResult{AudioLanguage: "tr", Completed: true}); err != nil {
		t.Fatal(err)
	}
	cfg := gleann.DefaultConfig()
	applySavedConfig(&cfg, nil)
	if cfg.AudioLanguage != "tr" {
		t.Fatalf("AudioLanguage = %q, want the saved value", cfg.AudioLanguage)
	}
}
