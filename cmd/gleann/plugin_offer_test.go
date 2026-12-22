package main

import (
	"bufio"
	"errors"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// offerStub fakes a terminal with typed answers, the registry and the commands.
func offerStub(t *testing.T, terminal bool, answers string, registered []string, missing ...gleann.PluginTool) *[]string {
	t.Helper()
	op, oi, or, ol, om := canPrompt, promptInput, runVisible, loadPluginRegistry, missingPluginTools
	t.Cleanup(func() {
		canPrompt, promptInput, runVisible, loadPluginRegistry, missingPluginTools = op, oi, or, ol, om
	})
	var ran []string
	canPrompt = func() bool { return terminal }
	promptInput = bufio.NewReader(strings.NewReader(answers))
	runVisible = func(args []string) error {
		ran = append(ran, strings.Join(args, " "))
		if args[0] == "fail" {
			return errors.New("exit status 100")
		}
		return nil
	}
	loadPluginRegistry = func() (*gleann.PluginRegistry, error) {
		reg := &gleann.PluginRegistry{}
		for _, n := range registered {
			reg.Plugins = append(reg.Plugins, gleann.Plugin{Name: n, Command: []string{"/opt/" + n}})
		}
		return reg, nil
	}
	missingPluginTools = func(string) []gleann.PluginTool { return missing }
	return &ran
}

func TestOfferPluginToolsRunsOnlyAfterYes(t *testing.T) {
	ffmpeg := gleann.PluginTool{Name: "ffmpeg", NeededFor: "audio files", Install: []string{"sudo", "apt-get", "install", "-y", "ffmpeg"}}
	unknown := gleann.PluginTool{Name: "other", NeededFor: "x"}
	for _, tc := range []struct {
		name     string
		terminal bool
		answers  string
		runs     int
	}{
		{"yes", true, "y\n", 1},
		{"empty answer", true, "\n", 0},
		{"end of input", true, "", 0},
		{"no terminal", false, "y\n", 0},
	} {
		ran := offerStub(t, tc.terminal, tc.answers, []string{"gleann-plugin-sound"}, ffmpeg, unknown)
		out := captureStdout(t, func() { offerPluginTools("gleann-plugin-sound") })
		if len(*ran) != tc.runs {
			t.Errorf("%s: ran %v, want %d command(s)", tc.name, *ran, tc.runs)
		}
		if !strings.Contains(out, "sudo apt-get install -y ffmpeg") || !strings.Contains(out, "other is not installed") {
			t.Errorf("%s: the commands must be shown:\n%s", tc.name, out)
		}
	}
}

func TestOfferPluginsAtTheEndOfSetup(t *testing.T) {
	s := &d1PluginStub{catalog: []gleann.PluginMeta{{Name: "gleann-plugin-docs"}, {Name: "gleann-plugin-sound"}}}
	d1StubPlugins(t, s)
	t.Setenv("HOME", t.TempDir())

	offerStub(t, true, "y\nn\n", nil)
	out := captureStdout(t, func() { offerPlugins(true) })
	if strings.Join(s.installed, ",") != "gleann-plugin-docs" || !strings.Contains(out, "gleann plugin install sound") {
		t.Errorf("installed %v:\n%s", s.installed, out)
	}

	// Without a question (setup --auto) or a terminal, only the commands are printed.
	s.installed = nil
	offerStub(t, true, "y\ny\n", nil)
	out = captureStdout(t, func() { offerPlugins(false) })
	offerStub(t, false, "y\ny\n", nil)
	out += captureStdout(t, func() { offerPlugins(true) })
	if len(s.installed) != 0 || strings.Count(out, "gleann plugin install docs") != 2 {
		t.Errorf("installed %v:\n%s", s.installed, out)
	}

	// Installed plugins are not offered again.
	offerStub(t, true, "", []string{"gleann-plugin-docs", "gleann-plugin-sound"})
	if out := captureStdout(t, func() { offerPlugins(true) }); out != "" {
		t.Errorf("nothing to offer, got:\n%s", out)
	}
}
