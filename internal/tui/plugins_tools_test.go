package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/gleann/pkg/gleann"
)

// The plugin screen names the programs a plugin lacks and offers to run the
// command, both in the details and right after the installation.
func TestPluginScreenShowsMissingTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := missingPluginTools
	t.Cleanup(func() { missingPluginTools = old })
	missingPluginTools = func(bin string) []gleann.PluginTool {
		if bin != "/opt/plug-a" {
			t.Errorf("asked %q", bin)
		}
		return []gleann.PluginTool{{Name: "ffmpeg", NeededFor: "audio files", Install: []string{"brew", "install", "ffmpeg"}}}
	}
	for _, state := range []pluginScreenState{psDetail, psResult} {
		m := actionTestModel(statusInstalled)
		m.registry.Plugins = []gleann.Plugin{{Name: "plug-a", Command: []string{"/opt/plug-a"}}}
		m.state = state
		if _, cmd := m.startToolInstall(); cmd != nil {
			t.Error("nothing is known to be missing yet")
		}
		got, _ := m.Update(m.fetchMissingTools()())
		m = got.(PluginModel)
		if v := m.viewMissing(); !strings.Contains(v, "brew install ffmpeg") || !strings.Contains(v, "Press d") {
			t.Errorf("state %v: view = %q", state, v)
		}
		if _, cmd := m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"}); cmd == nil {
			t.Errorf("state %v: d must run the install command", state)
		}
	}

	// A late answer for another plugin is dropped; a failed command says what to run.
	m := actionTestModel(statusInstalled, statusInstalled)
	got, _ := m.Update(missingToolsMsg{plugin: "plug-b", tools: []gleann.PluginTool{{Name: "x"}}})
	if len(got.(PluginModel).missing) != 0 {
		t.Error("tools of another plugin shown")
	}
	got, _ = m.Update(pluginActionMsg{plugin: "plug-a", action: "tools", err: errors.New("run it yourself: brew install ffmpeg")})
	if s := got.(PluginModel).status; !strings.Contains(s, "brew install ffmpeg") {
		t.Errorf("status = %q", s)
	}
}
