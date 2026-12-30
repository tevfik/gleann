package tui

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/gleann/pkg/gleann"
)

// testKey builds the key press a user would type: a named key ("enter",
// "down", "esc", "ctrl+c", …) or a single printable character.
func testKey(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "delete":
		return tea.KeyPressMsg{Code: tea.KeyDelete}
	case "f3":
		return tea.KeyPressMsg{Code: tea.KeyF3}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	}
	if letter, ok := strings.CutPrefix(s, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: rune(letter[0]), Mod: tea.ModCtrl}
	}
	r := []rune(s)
	return tea.KeyPressMsg{Code: r[0], Text: s}
}

// testPress feeds keys to a model the way the bubbletea loop would and
// returns the final model.
func testPress(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		m, _ = m.Update(testKey(k))
	}
	return m
}

// testScreen is what the fake program loop does with one screen: usually it
// types keys into it, sometimes it fails like a broken terminal would.
type testScreen func(m tea.Model) (tea.Model, error)

func testKeys(keys ...string) testScreen {
	return func(m tea.Model) (tea.Model, error) { return testPress(m, keys...), nil }
}

func testFail(msg string) testScreen {
	return func(m tea.Model) (tea.Model, error) { return m, errors.New(msg) }
}

// testScript replaces runProgram with a loop that plays the given screens in
// order and records the type of every screen shown.
func testScript(t *testing.T, screens ...testScreen) *[]string {
	t.Helper()
	var shown []string
	old := runProgram
	t.Cleanup(func() { runProgram = old })
	runProgram = func(m tea.Model) (tea.Model, error) {
		shown = append(shown, fmt.Sprintf("%T", m))
		if len(shown) > len(screens) {
			return m, fmt.Errorf("unexpected extra screen %T", m)
		}
		return screens[len(shown)-1](m)
	}
	return &shown
}

// testHome isolates HOME and the plugin registry (no network) for one test.
func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("OLLAMA_HOST", "") // it beats the saved host
	t.Setenv("OLLAMA_API_KEY", "")
	t.Setenv("GLEANN_CHAT_UI", "")
	t.Setenv("GLEANN_CONFIG_DIR", "") // models live under the temporary HOME
	t.Setenv("GLEANN_CONVERSATIONS_DIR", filepath.Join(home, ".gleann", "conversations"))
	t.Setenv("GLEANN_CONTEXT_TOKENS", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	oldURL := gleann.RegistryURL
	gleann.RegistryURL = srv.URL
	t.Cleanup(func() { gleann.RegistryURL = oldURL })
	return home
}

func testClassicChat(t *testing.T) {
	t.Helper()
	old := UseClassicUI
	UseClassicUI = true
	t.Cleanup(func() { UseClassicUI = old })
}

func testSetOnboard(f func(*OnboardModel)) testScreen {
	return func(m tea.Model) (tea.Model, error) {
		ob := m.(OnboardModel)
		f(&ob)
		return ob, nil
	}
}

func TestRunVisitsEveryScreenUntilQuit(t *testing.T) {
	testHome(t)
	shown := testScript(t,
		testKeys("down", "down", "enter"),         // home → Indexes
		testKeys("q"),                             // index manager: back
		testKeys("down", "down", "down", "enter"), // home → Plugins
		testKeys("q"),                             // plugins: back
		testKeys("enter"),                         // home → Setup
		testSetOnboard(func(o *OnboardModel) { o.cancelled = true }),
		testKeys("down", "enter"), // home → Chat
		testKeys("esc"),           // index picker: back
		testKeys("q"),             // home: quit
	)
	if err := Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{
		"tui.HomeModel", "tui.IndexManageModel",
		"tui.HomeModel", "tui.PluginModel",
		"tui.HomeModel", "tui.OnboardModel",
		"tui.HomeModel", "tui.IndexListModel",
		"tui.HomeModel",
	}
	if strings.Join(*shown, ",") != strings.Join(want, ",") {
		t.Errorf("screens = %v\nwant      %v", *shown, want)
	}
}

func TestRunReportsScreenErrors(t *testing.T) {
	cases := []struct {
		name    string
		screens []testScreen
		want    string
	}{
		{"home", []testScreen{testFail("no tty")}, "home screen: no tty"},
		{"setup", []testScreen{testKeys("enter"), testFail("boom")}, "onboard: boom"},
		{"chat", []testScreen{testKeys("down", "enter"), testFail("boom")}, "index list: boom"},
		{"indexes", []testScreen{testKeys("down", "down", "enter"), testFail("boom")}, "index manager: boom"},
		{"plugins", []testScreen{testKeys("down", "down", "down", "enter"), testFail("boom")}, "plugins: boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testHome(t)
			testScript(t, tc.screens...)
			err := Run()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("Run error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRunOnboardSavesACompletedSetup(t *testing.T) {
	home := testHome(t)
	testScript(t, testSetOnboard(func(o *OnboardModel) {
		o.result = OnboardResult{Completed: true, EmbeddingProvider: "ollama", EmbeddingModel: "bge-m3",
			LLMProvider: "ollama", LLMModel: "gemma3:4b", IndexDir: filepath.Join(home, "idx")}
	}))
	if err := runOnboard(); err != nil {
		t.Fatalf("runOnboard: %v", err)
	}
	cfg := LoadSavedConfig()
	if cfg == nil || !cfg.Completed || cfg.LLMModel != "gemma3:4b" || cfg.EmbeddingModel != "bge-m3" {
		t.Fatalf("saved config = %+v", cfg)
	}
}

func TestRunOnboardStartsFromTheSavedConfig(t *testing.T) {
	testHome(t)
	if err := SaveConfig(OnboardResult{Completed: true, LLMProvider: "ollama", LLMModel: "saved-model"}); err != nil {
		t.Fatal(err)
	}
	var started OnboardModel
	testScript(t, func(m tea.Model) (tea.Model, error) {
		started = m.(OnboardModel)
		started.cancelled = true
		return started, nil
	})
	if err := runOnboard(); err != nil {
		t.Fatalf("runOnboard: %v", err)
	}
	if !started.menuMode || started.existingCfg == nil || started.existingCfg.LLMModel != "saved-model" {
		t.Error("a completed saved config must open the settings menu, not a fresh wizard")
	}
}

func TestRunOnboardSaveFailureIsOnlyAWarning(t *testing.T) {
	home := testHome(t)
	// ~/.gleann is a file: the config directory cannot be created.
	if err := os.WriteFile(filepath.Join(home, ".gleann"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	testScript(t, testSetOnboard(func(o *OnboardModel) {
		o.result = OnboardResult{Completed: true, LLMProvider: "ollama", LLMModel: "m"}
	}))
	if err := runOnboard(); err != nil {
		t.Fatalf("a config that cannot be saved must not abort the TUI: %v", err)
	}
	if LoadSavedConfig() != nil {
		t.Error("nothing should have been saved")
	}
}

func TestRunOnboardOpensSettingsThenReturns(t *testing.T) {
	testHome(t)
	shown := testScript(t,
		testSetOnboard(func(o *OnboardModel) { o.openSettings = true }),
		testKeys("esc"), // settings screen: back
		testSetOnboard(func(o *OnboardModel) { o.cancelled = true }),
	)
	if err := runOnboard(); err != nil {
		t.Fatalf("runOnboard: %v", err)
	}
	want := "tui.OnboardModel,tui.SettingsModel,tui.OnboardModel"
	if got := strings.Join(*shown, ","); got != want {
		t.Errorf("screens = %s, want %s", got, want)
	}

	testScript(t,
		testSetOnboard(func(o *OnboardModel) { o.openSettings = true }),
		testFail("tty gone"),
	)
	if err := runOnboard(); err == nil || err.Error() != "settings: tty gone" {
		t.Errorf("a settings screen failure must surface: %v", err)
	}
}

func TestRunOnboardOpensPluginsAndSavesFirst(t *testing.T) {
	testHome(t)
	shown := testScript(t,
		testSetOnboard(func(o *OnboardModel) {
			o.openPlugins = true
			o.result = OnboardResult{Completed: true, LLMProvider: "ollama", LLMModel: "before-plugins"}
		}),
		testKeys("q"), // plugin screen: back
		testSetOnboard(func(o *OnboardModel) { o.cancelled = true }),
	)
	if err := runOnboard(); err != nil {
		t.Fatalf("runOnboard: %v", err)
	}
	if got := strings.Join(*shown, ","); got != "tui.OnboardModel,tui.PluginModel,tui.OnboardModel" {
		t.Errorf("screens = %s", got)
	}
	if cfg := LoadSavedConfig(); cfg == nil || cfg.LLMModel != "before-plugins" {
		t.Errorf("the completed settings must be saved before the plugin screen opens: %+v", cfg)
	}

	testScript(t,
		testSetOnboard(func(o *OnboardModel) { o.openPlugins = true }),
		testFail("tty gone"),
	)
	if err := runOnboard(); err == nil || err.Error() != "plugins: tty gone" {
		t.Errorf("a plugin screen failure must surface: %v", err)
	}
}

func TestRunOnboardWithPlugins(t *testing.T) {
	testHome(t)

	testScript(t, testSetOnboard(func(o *OnboardModel) { o.cancelled = true }))
	r, plugins, err := RunOnboardWithPlugins()
	if r != nil || plugins || err != nil {
		t.Errorf("cancel: r=%v plugins=%v err=%v", r, plugins, err)
	}

	testScript(t, testSetOnboard(func(o *OnboardModel) {
		o.openPlugins = true
		o.result = OnboardResult{Completed: true, LLMModel: "x"}
	}))
	r, plugins, err = RunOnboardWithPlugins()
	if err != nil || !plugins || r == nil || r.LLMModel != "x" {
		t.Errorf("plugins: r=%+v plugins=%v err=%v", r, plugins, err)
	}

	if err := SaveConfig(OnboardResult{Completed: true, LLMModel: "saved"}); err != nil {
		t.Fatal(err)
	}
	testScript(t, testFail("boom"))
	if _, _, err := RunOnboardWithPlugins(); err == nil || err.Error() != "onboard: boom" {
		t.Errorf("error: %v", err)
	}
}

func TestRunSettingsAndRunPlugins(t *testing.T) {
	testHome(t)
	shown := testScript(t, testKeys("esc"), testKeys("q"))
	if err := RunSettings(); err != nil {
		t.Fatalf("RunSettings: %v", err)
	}
	if err := RunPlugins(); err != nil {
		t.Fatalf("RunPlugins: %v", err)
	}
	if got := strings.Join(*shown, ","); got != "tui.SettingsModel,tui.PluginModel" {
		t.Errorf("screens = %s", got)
	}
	testScript(t, testFail("x"))
	if err := RunSettings(); err == nil || !strings.HasPrefix(err.Error(), "settings: ") {
		t.Errorf("RunSettings error = %v", err)
	}
}

// testChatScreen captures the classic chat screen the flow opens.
func testChatScreen(got *ChatModel) testScreen {
	return func(m tea.Model) (tea.Model, error) {
		*got = m.(ChatModel)
		return m, nil
	}
}

// testAnswered is a chat screen that ends an answer, then with err.
func testAnswered(got *ChatModel, err error) testScreen {
	return func(m tea.Model) (tea.Model, error) {
		m, _ = m.Update(streamDoneMsg{})
		*got = m.(ChatModel)
		return m, err
	}
}

func TestRunChatSavesTheSession(t *testing.T) {
	home := testHome(t)
	testClassicChat(t)
	var shown ChatModel
	testScript(t, testAnswered(&shown, nil))

	chat := gleann.NewChat(gleann.NullSearcher{}, gleann.ChatConfig{Provider: gleann.LLMMock, Model: "mock"})
	chat.AppendHistory(gleann.ChatMessage{Role: "user", Content: "hello"})
	if err := RunChat(chat, "notes", "mock"); err != nil {
		t.Fatalf("RunChat: %v", err)
	}
	if shown.indexName != "notes" || shown.modelName != "mock" {
		t.Errorf("chat screen opened for %q/%q", shown.indexName, shown.modelName)
	}
	files, _ := filepath.Glob(filepath.Join(home, ".gleann", "conversations", "*.json"))
	if len(files) != 1 {
		t.Fatalf("saved sessions = %v", files)
	}
	data, _ := os.ReadFile(files[0])
	if !strings.Contains(string(data), "hello") || !strings.Contains(string(data), "notes") {
		t.Errorf("session file lacks the conversation: %s", data)
	}
}

func TestRunChatSaveFailureKeepsTheProgramError(t *testing.T) {
	home := testHome(t)
	testClassicChat(t)
	// Nothing can be saved: ~/.gleann/conversations is a file.
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "conversations"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var shown ChatModel
	testScript(t, testAnswered(&shown, errors.New("terminal closed")))
	chat := gleann.NewChat(gleann.NullSearcher{}, gleann.ChatConfig{Provider: gleann.LLMMock, Model: "mock"})
	chat.AppendHistory(gleann.ChatMessage{Role: "user", Content: "hello"})
	if err := RunChat(chat, "notes", "mock"); err == nil || err.Error() != "terminal closed" {
		t.Errorf("RunChat must return the program error even when saving fails: %v", err)
	}
	if shown.transcript.err == nil {
		t.Error("the failed save must be known, for the warning on exit")
	}
}

// testPickNoIndex chooses "continue without index" in the index picker.
var testPickNoIndex = testKeys("enter")

func TestChatFlowPureLLMUsesTheSavedProvider(t *testing.T) {
	cases := []struct {
		name      string
		saved     OnboardResult
		wantModel string
		check     func(t *testing.T, c gleann.ChatConfig)
	}{
		{
			name: "ollama",
			saved: OnboardResult{LLMProvider: "ollama", LLMModel: "qwen3:8b", OllamaHost: "http://ollama.test:1",
				OllamaAPIKey: "ok-key", RepeatPenalty: 1.3},
			wantModel: "qwen3:8b",
			check: func(t *testing.T, c gleann.ChatConfig) {
				if c.Provider != gleann.LLMOllama || c.BaseURL != "http://ollama.test:1" || c.APIKey != "ok-key" || c.RepeatPenalty != 1.3 {
					t.Errorf("chat config = %+v", c)
				}
			},
		},
		{
			name:      "openai key",
			saved:     OnboardResult{LLMProvider: "openai", LLMModel: "gpt-x", OpenAIKey: "sk-test"},
			wantModel: "gpt-x",
			check: func(t *testing.T, c gleann.ChatConfig) {
				if c.Provider != gleann.LLMOpenAI || c.APIKey != "sk-test" {
					t.Errorf("chat config = %+v", c)
				}
			},
		},
		{
			name:      "eif",
			saved:     OnboardResult{LLMProvider: "eif", LLMModel: "local.gguf"},
			wantModel: "local.gguf",
			check: func(t *testing.T, c gleann.ChatConfig) {
				if c.Provider != gleann.LLMEIF {
					t.Errorf("provider = %q", c.Provider)
				}
			},
		},
		{
			name:  "auto-scan host falls back to the default host",
			saved: OnboardResult{LLMProvider: "ollama", LLMModel: "m", OllamaHost: "(auto-scan localhost)"},
			check: func(t *testing.T, c gleann.ChatConfig) {
				if strings.Contains(c.BaseURL, "auto-scan") || c.BaseURL == "" {
					t.Errorf("base URL = %q", c.BaseURL)
				}
			},
			wantModel: "m",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testHome(t)
			testClassicChat(t)
			if err := SaveConfig(tc.saved); err != nil {
				t.Fatal(err)
			}
			var chat ChatModel
			testScript(t, testPickNoIndex, testChatScreen(&chat))
			if err := runChatFlow(); err != nil {
				t.Fatalf("runChatFlow: %v", err)
			}
			if chat.indexName != "(no index)" || chat.modelName != tc.wantModel {
				t.Errorf("chat opened for %q/%q", chat.indexName, chat.modelName)
			}
			tc.check(t, chat.chat.Config())
		})
	}
}

func TestChatFlowEmbeddedLlamaCppNeedsTheModelFile(t *testing.T) {
	cases := []struct {
		name  string
		saved OnboardResult
		pick  testScreen
		want  string
	}{
		{"chat model", OnboardResult{LLMProvider: "llamacpp", LLMModel: "missing-chat.gguf"}, testPickNoIndex,
			"failed to start embedded llama-server for chat"},
		{"embedding model", OnboardResult{EmbeddingProvider: "llamacpp", EmbeddingModel: "missing-embed.gguf"},
			testSetIndexPick("docs"), "failed to start embedded llama-server:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testHome(t)
			testClassicChat(t)
			if err := SaveConfig(tc.saved); err != nil {
				t.Fatal(err)
			}
			testScript(t, tc.pick)
			err := runChatFlow()
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "not found") {
				t.Errorf("err = %v, want %q and a missing model file", err, tc.want)
			}
		})
	}
}

// testSetIndexPick selects the named index in the picker, as enter on it would.
func testSetIndexPick(name string) testScreen {
	return func(m tea.Model) (tea.Model, error) {
		il := m.(IndexListModel)
		il.selected = name
		return il, nil
	}
}

func TestChatFlowMissingIndexIsAnError(t *testing.T) {
	home := testHome(t)
	testClassicChat(t)
	if err := SaveConfig(OnboardResult{EmbeddingProvider: "openai", OpenAIBaseURL: "http://embed.test:1",
		IndexDir: filepath.Join(home, "indexes")}); err != nil {
		t.Fatal(err)
	}
	testScript(t, testSetIndexPick("nope"))
	err := runChatFlow()
	if err == nil || !strings.Contains(err.Error(), `load index "nope"`) {
		t.Errorf("err = %v", err)
	}
}

func TestChatFlowOpensTheSelectedIndex(t *testing.T) {
	home := testHome(t)
	testClassicChat(t)
	indexDir := filepath.Join(home, "indexes")
	b, err := gleann.NewBuilder(gleann.Config{IndexDir: indexDir, Backend: "hnsw"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.BuildLexicalOnly("docs", []gleann.Item{
		{Text: "gleann indexes code", Metadata: map[string]any{"source": "a.md"}},
		{Text: "the TUI picks an index", Metadata: map[string]any{"source": "b.md"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := SaveConfig(OnboardResult{EmbeddingProvider: "ollama", OllamaHost: "(auto-scan)",
		LLMProvider: "ollama", LLMModel: "chat-model", IndexDir: indexDir}); err != nil {
		t.Fatal(err)
	}
	var chat ChatModel
	shown := testScript(t,
		func(m tea.Model) (tea.Model, error) {
			il := m.(IndexListModel)
			if len(il.indexes) != 1 || il.indexes[0].Name != "docs" {
				return m, fmt.Errorf("picker lists %+v", il.indexes)
			}
			return testPress(il, "enter"), nil // the cursor starts on "docs"
		},
		testChatScreen(&chat),
	)
	t.Cleanup(func() { SearcherLoader = nil })
	if err := runChatFlow(); err != nil {
		t.Fatalf("runChatFlow: %v (screens %v)", err, *shown)
	}
	if chat.indexName != "docs" || chat.modelName != "chat-model" {
		t.Errorf("chat opened for %q/%q", chat.indexName, chat.modelName)
	}
	if SearcherLoader == nil {
		t.Error("the flow must install a SearcherLoader for /scope")
	}
}

// The chat flow sends OpenAI-compatible embeddings to openai_base_url; it
// used to be dropped here, so they went to the Ollama URL instead.
func TestLoadConfigOverlaysSavedValues(t *testing.T) {
	testHome(t)
	if err := SaveConfig(OnboardResult{EmbeddingProvider: "openai", EmbeddingModel: "text-embedding-3-small",
		OllamaHost: "http://h:1", OpenAIKey: "sk-a", OllamaAPIKey: "ok-b", OpenAIBaseURL: "http://embed.test:1"}); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig()
	if cfg.EmbeddingProvider != "openai" || cfg.EmbeddingModel != "text-embedding-3-small" ||
		cfg.OllamaHost != "http://h:1" || cfg.OpenAIAPIKey != "sk-a" || cfg.OllamaAPIKey != "ok-b" ||
		cfg.OpenAIBaseURL != "http://embed.test:1" {
		t.Errorf("config = %+v", cfg)
	}
	if cfg.IndexDir != DefaultIndexDir() {
		t.Errorf("index dir = %q, want the default", cfg.IndexDir)
	}
}
