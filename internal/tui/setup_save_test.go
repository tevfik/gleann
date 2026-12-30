package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/gleann/internal/autosetup"
)

// savedKeys returns the keys of config.json as they are on disk.
func savedKeys(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(configPath())
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func writeConfig(t *testing.T, body string) {
	t.Helper()
	if err := SaveConfig(OnboardResult{Completed: true}); err != nil { // creates the directory
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const menuConfig = `{"completed":true,"embedding_provider":"ollama","embedding_model":"bge-m3","code_embedding_model":"code-x",
"ollama_host":"http://box:11434","ollama_api_key":"ok","openai_api_key":"sk-kept","anthropic_api_key":"ant-kept",
"llm_provider":"ollama","llm_model":"phi","storage_mode":"recompute","proxy_mode":"passthrough","rerank_model":"rr",
"top_k":7,"someone_elses_key":{"a":1}}`

// Save & Exit writes what was changed in the menu: a cleared value goes, and
// everything else stays, also the keys of providers that are not in use.
func TestSetupMenuSavesExactlyTheChanges(t *testing.T) {
	testHome(t)
	writeConfig(t, menuConfig)
	if err := UpdateConfig(func(*OnboardResult) {}); err != nil { // writes the keys that are always there
		t.Fatal(err)
	}
	before := savedKeys(t)

	m := NewOnboardModelWithConfig(LoadSavedConfig())
	if err := SaveSetup(menuSave(t, m)); err != nil {
		t.Fatal(err)
	}
	if after := savedKeys(t); !equalJSON(before, after) {
		t.Fatalf("an untouched menu changed the file:\n%v\n%v", before, after)
	}

	m = menuAt(t, m, phaseCodeEmbModel)
	m = feed(t, m, modelsFetchedMsg{models: models("bge-m3", "code-x"), fetchID: m.fetchID})
	m, _ = step(t, m, "up", "up", "up", "enter") // (Use Primary Default)
	m = menuAt(t, m, phaseEmbHost)
	m, _ = step(t, m, "enter")
	m, _ = step(t, m, "ctrl+u", "enter") // clears the Ollama key
	r := menuSave(t, m)
	if r.CodeEmbeddingModel != "" || r.TopK != 7 || r.StorageMode != "recompute" {
		t.Errorf("result: %+v", r)
	}
	// Another program saves in the meantime.
	if err := UpdateConfig(func(c *OnboardResult) { c.TopK = 9 }); err != nil {
		t.Fatal(err)
	}
	if err := SaveSetup(r); err != nil {
		t.Fatal(err)
	}
	want := before
	delete(want, "code_embedding_model")
	delete(want, "ollama_api_key")
	want["top_k"] = 9.0
	if after := savedKeys(t); !equalJSON(want, after) {
		t.Errorf("saved %v\nwant  %v", after, want)
	}
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// esc in the menu asks only when there is something to lose.
func TestSetupMenuAsksAboutUnsavedChanges(t *testing.T) {
	testHome(t)
	open := func() OnboardModel { return testMenu(t, ollamaCfg()) }
	if m, cmd := step(t, open(), "esc"); !m.Cancelled() || cmd == nil {
		t.Fatal("esc in an untouched menu leaves at once")
	}
	edited := menuAt(t, open(), phaseBackend)
	edited, _ = step(t, edited, "down", "enter")
	m, cmd := step(t, edited, "esc")
	if m.Cancelled() || cmd != nil || !strings.Contains(m.View().Content, "not saved") {
		t.Fatalf("esc must ask:\n%s", m.View().Content)
	}
	if m2, _ := step(t, m, "esc"); m2.Cancelled() || m2.askLeave || m2.phase != phaseMenu {
		t.Error("another key stays in the menu")
	}
	if m2, _ := step(t, m, "n"); !m2.Cancelled() {
		t.Error("n leaves without saving")
	}
	if m2, _ := step(t, m, "y"); m2.Cancelled() || !m2.done || m2.Result().Backend != "flat" {
		t.Errorf("y saves: %+v", m2.Result())
	}
}

// "All Settings" works from `gleann setup` too, saves what was changed in the
// menu first, and comes back to the menu.
func TestSetupCommandOpensAllSettings(t *testing.T) {
	testHome(t)
	writeConfig(t, menuConfig)
	var second OnboardModel
	shown := testScript(t,
		func(m tea.Model) (tea.Model, error) {
			om := menuAt(t, m.(OnboardModel), phaseBackend)
			om, _ = step(t, om, "down", "down", "down", "enter")
			return menuAt(t, om, phaseSettingsScreen), nil
		},
		func(m tea.Model) (tea.Model, error) {
			if got := m.(SettingsModel).cfg.Backend; got != "diskann" {
				t.Errorf("the settings screen shows backend %q", got)
			}
			return testPress(m, "esc"), nil
		},
		func(m tea.Model) (tea.Model, error) {
			second = m.(OnboardModel)
			return testPress(m, "esc"), nil
		},
	)
	r, plugins, err := RunOnboardWithPlugins()
	if r != nil || plugins || err != nil {
		t.Errorf("r=%v plugins=%v err=%v", r, plugins, err)
	}
	if got := strings.Join(*shown, ","); got != "tui.OnboardModel,tui.SettingsModel,tui.OnboardModel" {
		t.Errorf("screens = %s", got)
	}
	if second.selectedBackend() != "diskann" {
		t.Errorf("the menu lost the change: %s", second.selectedBackend())
	}
}

// A new provider in the menu asks for its address and model: the ones of the
// old provider must not be saved with it. esc brings the old provider back.
func TestSetupMenuNewProviderAsksForItsModel(t *testing.T) {
	testHome(t)
	t.Setenv("OPENAI_BASE_URL", "")
	open := func() OnboardModel {
		m := menuAt(t, testMenu(t, ollamaCfg()), phaseEmbProvider)
		m, _ = step(t, m, "down", "enter")
		return m
	}
	m := open()
	if m.phase != phaseEmbOpenAIURL {
		t.Fatalf("phase %d", m.phase)
	}
	m, _ = step(t, m, "enter")
	if m.phase != phaseEmbOpenAIURL || !strings.Contains(m.View().Content, "Enter the address") {
		t.Fatalf("an empty address must be refused:\n%s", m.View().Content)
	}
	m, _ = m2(m.Update(tea.PasteMsg{Content: "http://127.0.0.1:1/v1\n"}))
	m, _ = step(t, m, "enter", "k", "enter")
	if m.phase != phaseEmbFetching {
		t.Fatalf("phase %d", m.phase)
	}
	fetched := feed(t, m, modelsFetchedMsg{models: models("text-embed-a", "text-embed-b"), fetchID: m.fetchID})
	done, _ := step(t, fetched, "down", "enter")
	r := menuSave(t, done)
	if r.EmbeddingProvider != "openai" || r.EmbeddingModel != "text-embed-b" || r.OpenAIBaseURL != "http://127.0.0.1:1/v1" || r.OpenAIKey != "k" {
		t.Errorf("saved %+v", r)
	}
	if opts := done.codeModelOptions(); !strings.Contains(opts[0].Name, "text-embed-b") {
		t.Errorf("the primary model of the code step: %q", opts[0].Name)
	}
	for name, at := range map[string]OnboardModel{"address": open(), "model list": fetched} {
		back, _ := step(t, at, "esc")
		if r := menuSave(t, back); r.EmbeddingProvider != "ollama" || r.EmbeddingModel != "bge-m3" || back.changed() {
			t.Errorf("esc at the %s leaves %s/%s", name, r.EmbeddingProvider, r.EmbeddingModel)
		}
	}
	// The same provider again: nothing to ask.
	same := menuAt(t, testMenu(t, ollamaCfg()), phaseEmbProvider)
	if same, _ = step(t, same, "enter"); same.phase != phaseMenu {
		t.Errorf("phase %d", same.phase)
	}
}

func m2(m tea.Model, cmd tea.Cmd) (OnboardModel, tea.Cmd) { return m.(OnboardModel), cmd }

// The wizard reaches a private OpenAI-compatible server, for both steps, and
// esc walks back through the steps that were shown.
func TestSetupWizardOpenAIServer(t *testing.T) {
	testHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"served-embed"}]}`))
	}))
	defer srv.Close()
	m := testWizard(t, "openai", "openai")
	m.phase = phaseEmbProvider
	m, _ = step(t, m, "enter")
	m, _ = m2(m.Update(tea.PasteMsg{Content: srv.URL}))
	m, cmd := step(t, m, "enter", "enter")
	m = feed(t, m, testFetch(t, cmd))
	if m.phase != phaseEmbModel || m.embModels[0].Name != "served-embed" {
		t.Fatalf("phase %d models %v err %q", m.phase, m.embModels, m.fetchErr)
	}
	if r := menuResult(m); r.OpenAIBaseURL != srv.URL {
		t.Errorf("saved address %q", r.OpenAIBaseURL)
	}
	var back []wizardPhase
	for m.phase != phaseEmbProvider {
		m, _ = step(t, m, "esc")
		back = append(back, m.phase)
	}
	if len(back) != 3 || back[0] != phaseEmbAPIKey || back[1] != phaseEmbOpenAIURL {
		t.Errorf("esc walked through %v", back)
	}
	local := testWizard(t, "llamacpp", "ollama")
	local.phase = phaseEmbModel
	if local, _ = step(t, local, "esc"); local.phase != phaseEmbProvider {
		t.Errorf("a local provider has no host step to go back to: %d", local.phase)
	}
}

func menuResult(m OnboardModel) OnboardResult { m.buildResult(); return m.Result() }

// Quick Setup asks the Ollama every other command would use, and saves it.
func TestQuickSetupUsesTheConfiguredOllama(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"models":[{"name":"bge-m3:latest"},{"name":"qwen3:8b"}]}`))
	}))
	defer srv.Close()
	for name, set := range map[string]func(t *testing.T){
		"environment": func(t *testing.T) { t.Setenv("OLLAMA_HOST", srv.URL) },
		"config set": func(t *testing.T) {
			if err := SaveConfig(OnboardResult{OllamaHost: srv.URL}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			testHome(t)
			set(t)
			m, _ := step(t, NewOnboardModel(), "enter")
			if r := m.Result(); !m.done || r.OllamaHost != srv.URL || r.LLMModel != "qwen3:8b" {
				t.Errorf("host %q model %q", r.OllamaHost, r.LLMModel)
			}
		})
	}
	// Without a server the wizard names the model the other setups name.
	if m := NewOnboardModel(); m.primaryLLMModel() != autosetup.DefaultLLMModel {
		t.Errorf("default model %q", m.primaryLLMModel())
	}
}

// A provider that this build does not offer in the setup is kept.
func TestSetupMenuKeepsAnUnlistedProvider(t *testing.T) {
	testHome(t)
	m := testMenu(t, OnboardResult{Completed: true, EmbeddingProvider: "gemini", EmbeddingModel: "g", LLMProvider: "ollama"})
	if v := m.settingsMenuValues(); v[1] != "gemini" {
		t.Errorf("shown as %q", v[1])
	}
	if r := menuSave(t, m); r.EmbeddingProvider != "gemini" || r.EmbeddingModel != "g" {
		t.Errorf("saved %s/%s", r.EmbeddingProvider, r.EmbeddingModel)
	}
}

// A provider inside gleann has no host row to open: the cursor skips it.
func TestSetupMenuSkipsTheHostOfALocalProvider(t *testing.T) {
	m := testMenu(t, OnboardResult{Completed: true, EmbeddingProvider: "llamacpp", LLMProvider: "llamacpp"})
	seen := map[wizardPhase]bool{}
	for range m.menuItems {
		seen[m.menuItems[m.menuCursor].phase] = true
		m, _ = step(t, m, "down")
	}
	if seen[phaseEmbHost] || seen[phaseLLMHost] || !seen[phaseEmbModel] || !seen[phaseSummary] {
		t.Errorf("rows visited: %v", seen)
	}
}

// A model name can be pasted into the Custom… row.
func TestSetupPasteIntoCustomModel(t *testing.T) {
	m := NewOnboardModel()
	m.phase = phaseEmbModel
	m.embModels = models("a")
	m, _ = step(t, m, "down")
	m, _ = m2(m.Update(tea.PasteMsg{Content: "org/model:tag"}))
	m, _ = step(t, m, "enter")
	if m.primaryEmbModel() != "org/model:tag" {
		t.Errorf("model %q", m.primaryEmbModel())
	}
}
