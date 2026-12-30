package tui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// menuAt opens the settings-menu entry that leads to phase.
func menuAt(t *testing.T, m OnboardModel, phase wizardPhase) OnboardModel {
	t.Helper()
	if m.phase != phaseMenu {
		t.Fatalf("not at the menu: phase %d", m.phase)
	}
	for i, it := range m.menuItems {
		if it.phase == phase {
			m.menuCursor = i
			m, _ = step(t, m, "enter")
			return m
		}
	}
	t.Fatalf("no menu entry for phase %d", phase)
	return m
}

// menuSave chooses "Save & Exit" and returns what would be stored.
func menuSave(t *testing.T, m OnboardModel) OnboardResult {
	t.Helper()
	m = menuAt(t, m, phaseSummary)
	if !m.done {
		t.Fatal("Save & Exit must finish")
	}
	return m.Result()
}

func ollamaCfg() OnboardResult {
	return OnboardResult{EmbeddingProvider: "ollama", LLMProvider: "ollama", EmbeddingModel: "bge-m3", LLMModel: "phi",
		OllamaHost: "http://box:11434", IndexDir: "/idx", Backend: "hnsw", Completed: true}
}

// Every entry of both menu shapes does what its label says, and only after enter.
func TestOnboardInstallChoiceFollowsTheEntry(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		for i, opt := range installOptionsFor(goos) {
			open := func() OnboardModel {
				m := testMenu(t, ollamaCfg())
				m.installOptions = installOptionsFor(goos)
				m = menuAt(t, m, phaseInstall)
				for range i {
					m, _ = step(t, m, "down")
				}
				return m
			}

			m, _ := step(t, open(), "esc")
			r := menuSave(t, m)
			if r.Uninstall || r.UninstallData || r.InstallPath != "" || r.InstallCompletions {
				t.Errorf("%s: esc on %q still acts: %+v", goos, opt.label, r)
			}

			m, _ = step(t, open(), "enter")
			if opt.uninstall {
				if m.done || !m.askUninstall {
					t.Fatalf("%s: %q must ask first", goos, opt.label)
				}
				m, _ = step(t, m, "y")
			}
			if !m.done {
				m, _ = step(t, menuAt(t, m, phaseSummary))
			}
			r = m.Result()
			wantUninstall := strings.HasPrefix(opt.label, "Uninstall")
			wantData := strings.Contains(opt.label, "all data")
			wantInstall := strings.HasPrefix(opt.label, "Install to")
			if r.Uninstall != wantUninstall || r.UninstallData != wantData {
				t.Errorf("%s: %q: uninstall=%v data=%v", goos, opt.label, r.Uninstall, r.UninstallData)
			}
			if (r.InstallPath != "") != wantInstall || r.InstallCompletions != wantInstall {
				t.Errorf("%s: %q: path=%q completions=%v", goos, opt.label, r.InstallPath, r.InstallCompletions)
			}
			if strings.HasPrefix(r.InstallPath, "/usr") != strings.Contains(opt.label, "system-wide") {
				t.Errorf("%s: %q installs to %q", goos, opt.label, r.InstallPath)
			}
		}
	}
}

// In the wizard, walking back from the install step and finishing with Quick
// Setup must not run the entry that was only highlighted.
func TestOnboardWizardLeavingInstallDropsTheHighlight(t *testing.T) {
	m := NewOnboardModel()
	m.phase = phaseInstall
	m.embHostInput.SetValue("http://127.0.0.1:1") // closed port: quick setup finds no server
	for range m.installOptions {
		m, _ = step(t, m, "down")
	}
	for m.phase != phaseQuickOrAdv {
		m, _ = step(t, m, "esc")
	}
	m, _ = step(t, m, "enter")
	if r := m.Result(); !m.done || r.Uninstall || r.UninstallData {
		t.Errorf("done=%v uninstall=%v data=%v", m.done, r.Uninstall, r.UninstallData)
	}
}

// Esc in a settings step leaves the setting as it was; enter keeps it.
func TestOnboardMenuEscDiscardsTheStep(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tests := []struct {
		name  string
		phase wizardPhase
		keys  []string
	}{
		{"embedding provider", phaseEmbProvider, []string{"down"}},
		{"LLM provider", phaseLLMProvider, []string{"down"}},
		{"backend", phaseBackend, []string{"down", "down"}},
		{"reranker", phaseReranker, []string{"down"}},
		{"A2A", phaseA2A, []string{"up"}},
		{"MCP", phaseMCP, []string{"down"}},
		{"server", phaseServer, []string{"down"}},
		{"index directory", phaseIndexDir, []string{"backspace", "Z"}},
		{"host", phaseEmbHost, []string{"backspace", "Z"}},
	}
	want := menuSave(t, testMenu(t, ollamaCfg()))
	for _, tc := range tests {
		m := menuAt(t, testMenu(t, ollamaCfg()), tc.phase)
		m, _ = step(t, m, append(tc.keys, "esc")...)
		if m.phase != phaseMenu {
			t.Fatalf("%s: esc leads to phase %d", tc.name, m.phase)
		}
		before := testMenu(t, ollamaCfg())
		if m.a2aOptionIdx != before.a2aOptionIdx || m.mcpOptionIdx != before.mcpOptionIdx ||
			m.serverOptionIdx != before.serverOptionIdx || m.rerankOptionIdx != before.rerankOptionIdx {
			t.Errorf("%s: the cursor stayed where esc left it", tc.name)
		}
		got := menuSave(t, m)
		if got.EmbeddingProvider != want.EmbeddingProvider || got.LLMProvider != want.LLMProvider || got.Backend != want.Backend ||
			got.IndexDir != want.IndexDir || got.OllamaHost != want.OllamaHost || got.RerankEnabled != want.RerankEnabled ||
			!reflect.DeepEqual(got.A2AEnabled, want.A2AEnabled) || got.MCPEnabled != want.MCPEnabled || got.ServerEnabled != want.ServerEnabled {
			t.Errorf("%s: esc changed the saved settings:\n got %+v\nwant %+v", tc.name, got, want)
		}
	}

	m := menuAt(t, testMenu(t, ollamaCfg()), phaseBackend)
	m, _ = step(t, m, "down", "enter")
	m = menuAt(t, m, phaseMCP)
	m, _ = step(t, m, "down", "esc")
	if r := menuSave(t, m); r.Backend != "flat" || r.MCPEnabled {
		t.Errorf("a confirmed step must survive esc in the next one: backend=%q mcp=%v", r.Backend, r.MCPEnabled)
	}
}

// A model list opened and left with esc keeps the saved model, also through
// the custom-repo input; a host confirmed before esc on the key step stays.
func TestOnboardMenuEscKeepsModelAndConfirmedHost(t *testing.T) {
	fetched := modelsFetchedMsg{models: []ModelInfo{{Name: "bge-m3"}, {Name: "nomic-embed-text"}, {Name: "mxbai-embed-large", Tag: "custom"}}}
	open := func() OnboardModel {
		return feed(t, menuAt(t, testMenu(t, ollamaCfg()), phaseEmbModel), fetched)
	}
	m, _ := step(t, open(), "down", "esc")
	if r := menuSave(t, m); r.EmbeddingModel != "bge-m3" {
		t.Errorf("esc in the model list saved %q", r.EmbeddingModel)
	}
	m, _ = step(t, open(), "down", "down", "enter")
	if m.phase != phaseCustomHFInput {
		t.Fatalf("phase %d", m.phase)
	}
	m, _ = step(t, m, "esc")
	if r := menuSave(t, m); r.EmbeddingModel != "bge-m3" {
		t.Errorf("esc in the custom input saved %q", r.EmbeddingModel)
	}
	m, _ = step(t, open(), "down", "enter")
	if r := menuSave(t, m); r.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("enter saved %q", r.EmbeddingModel)
	}

	m = menuAt(t, testMenu(t, ollamaCfg()), phaseEmbHost)
	m.embHostInput.SetValue("http://other:11434")
	m, _ = step(t, m, "enter", "Z", "esc")
	if r := menuSave(t, m); r.OllamaHost != "http://other:11434" || r.OllamaAPIKey != "" {
		t.Errorf("host=%q key=%q", r.OllamaHost, r.OllamaAPIKey)
	}
}

func TestOnboardMenuEscOnUnsupportedBackend(t *testing.T) {
	if gleann.IsFaissSupported() {
		t.Skip("FAISS build")
	}
	m := menuAt(t, testMenu(t, ollamaCfg()), phaseBackend)
	m, _ = step(t, m, "down", "down", "down", "down", "enter", "esc") // enter is refused
	if r := menuSave(t, m); r.Backend != "hnsw" {
		t.Errorf("backend = %q", r.Backend)
	}
}
