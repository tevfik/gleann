package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsPluginStartTimeout(t *testing.T) {
	t.Setenv("GLEANN_PLUGIN_START_TIMEOUT", "")
	reg := Settings()
	f, ok := reg.Field("plugin_start_timeout")
	if !ok {
		t.Fatal("the registry (TUI and web UI) must list plugin_start_timeout")
	}
	if f.Group != groupIndex {
		t.Errorf("group %q, want %q", f.Group, groupIndex)
	}
	if f.Default != "30s" {
		t.Errorf("default %v, want 30s", f.Default)
	}
	for _, want := range []string{"GLEANN_PLUGIN_START_TIMEOUT", "no restart"} {
		if !strings.Contains(f.Help, want) {
			t.Errorf("help lacks %q: %s", want, f.Help)
		}
	}
	home := settingsHome(t)
	path := filepath.Join(home, ".gleann", "config.json")
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"soon", "0", "0s", "-5s", "30"} {
		if err := reg.Set(c, "plugin_start_timeout", bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if _, errs := reg.Update(c, map[string]any{"plugin_start_timeout": " 4m "}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if got := reg.Display(c, "plugin_start_timeout"); got != "4m" {
		t.Fatalf("shows %q", got)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &raw)
	if raw["plugin_start_timeout"] != "4m" {
		t.Fatalf("not saved: %s", data)
	}
	if _, errs := reg.Update(c, map[string]any{"plugin_start_timeout": ""}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "plugin_start_timeout") {
		t.Fatalf("not cleared: %s", data)
	}
}

func TestPluginStartTimeoutPlaceholderOnlyClaimsAValidOverride(t *testing.T) {
	f, _ := Settings().Field("plugin_start_timeout")
	for env, want := range map[string]string{"": "30s", "soon": "30s", "0": "30s", "45m": "overridden by GLEANN_PLUGIN_START_TIMEOUT", "2m": "overridden by GLEANN_PLUGIN_START_TIMEOUT"} {
		t.Setenv("GLEANN_PLUGIN_START_TIMEOUT", env)
		if got := f.Placeholder(&OnboardResult{}); got != want {
			t.Errorf("env %q: placeholder %q, want %q", env, got, want)
		}
	}
	settingsHome(t)
	reg := Settings()
	c, _ := reg.Load()
	if err := reg.Set(c, "plugin_start_timeout", "31m"); err != nil {
		t.Errorf("a start timeout above 30m is saved and clamped where used: %v", err)
	}
}
