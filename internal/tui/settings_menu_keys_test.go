package tui

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	keyUp    = tea.KeyPressMsg{Code: tea.KeyUp}
	keyLeft  = tea.KeyPressMsg{Code: tea.KeyLeft}
	keyEsc   = tea.KeyPressMsg{Code: tea.KeyEscape}
	keyBksp  = tea.KeyPressMsg{Code: tea.KeyBackspace}
	keyDel   = tea.KeyPressMsg{Code: tea.KeyDelete}
	keyCtrlU = tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	keyCtrlC = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
)

func TestSettingsLeaveKeys(t *testing.T) {
	for name, key := range map[string]tea.KeyPressMsg{"esc": keyEsc, "q": keyText("q"), "ctrl+c": keyCtrlC} {
		t.Run(name, func(t *testing.T) {
			settingsHome(t)
			m := NewSettingsModel()
			r, cmd := m.Update(key)
			if !r.(SettingsModel).Done() || cmd == nil {
				t.Fatal("key must finish the screen and quit")
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatal("expected tea.QuitMsg")
			}
		})
	}
	settingsHome(t)
	m := NewSettingsModel()
	m.cursor = len(m.rows()) - 1 // the Back row
	r, cmd := m.Update(keyEnter)
	if !r.(SettingsModel).Done() || cmd == nil {
		t.Fatal("enter on Back must leave")
	}
	if NewSettingsModel().Init() == nil {
		t.Fatal("Init must read the model lists")
	}
}

func TestSettingsCursorMovesAndStaysInRange(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m = spress(m, keyUp)
	if m.cursor != 0 {
		t.Fatalf("cursor above first row: %d", m.cursor)
	}
	m = spress(m, keyDown, keyText("j"))
	if m.cursor != 2 {
		t.Fatalf("down+j = %d, want 2", m.cursor)
	}
	m = spress(m, keyText("k"))
	if m.cursor != 1 {
		t.Fatalf("k = %d, want 1", m.cursor)
	}
	for range m.rows() {
		m = spress(m, keyDown)
	}
	if m.cursor != len(m.rows())-1 {
		t.Fatalf("cursor must stop on Back, got %d", m.cursor)
	}
}

func TestSettingsWindowSizeAndUnknownMessages(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	r, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = r.(SettingsModel)
	if m.height != 30 || cmd != nil {
		t.Fatalf("height = %d cmd=%v", m.height, cmd)
	}
	if r, cmd = m.Update(struct{}{}); cmd != nil || r.(SettingsModel).height != 30 {
		t.Fatal("unknown messages are ignored")
	}
	// A short terminal shows a window of the rows, still including the cursor row.
	m.cursor = 20
	out := m.View().Content
	if !strings.Contains(out, "▸") {
		t.Fatal("the cursor row must stay in the window")
	}
	if strings.Count(out, "\n") > 30 {
		t.Fatalf("view exceeds terminal height: %d lines", strings.Count(out, "\n"))
	}
}

func TestSettingsStepBackAndForthAndReset(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m = cursorTo(t, m, "storage_mode")
	m = spress(m, keyRight)
	first := m.reg.Display(m.cfg, "storage_mode")
	m = spress(m, keyText("l"), keyLeft)
	if got := m.reg.Display(m.cfg, "storage_mode"); got != first {
		t.Fatalf("right,right,left should land on the first step: %q vs %q", got, first)
	}
	m = cursorTo(t, m, "top_k")
	m = spress(m, keyRight, keyRight)
	if saved, _ := Settings().Load(); saved.TopK == 0 {
		t.Fatal("stepping a number must save it")
	}
	m = spress(m, keyDel)
	if saved, _ := Settings().Load(); saved.TopK != 0 {
		t.Fatalf("delete must reset to the default, got %d", saved.TopK)
	}
	if m.notice != "Saved." {
		t.Fatalf("notice = %q", m.notice)
	}
	// Left/right on a text row does nothing.
	m = cursorTo(t, m, "ollama_host")
	m = spress(m, keyRight)
	if m.notice != "Saved." || m.err != nil {
		t.Fatal("a text row is not steppable")
	}
}

func TestSettingsEnterOnBoolTogglesAndRestartNoteShows(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m = cursorTo(t, m, "server_enabled")
	m = spress(m, keyEnter)
	if saved, _ := Settings().Load(); !saved.ServerEnabled {
		t.Fatal("enter on a bool toggles it")
	}
	if !strings.Contains(m.notice, "Restart") {
		t.Fatalf("a restart-only setting must say so: %q", m.notice)
	}
}

func TestSettingsTextEditing(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m = cursorTo(t, m, "ollama_host")
	m = spress(m, keyEnter)
	if !m.editing || m.input == "" {
		t.Fatalf("editing a text starts from the current value, input=%q", m.input)
	}
	m = spress(m, keyCtrlU)
	if m.input != "" {
		t.Fatal("ctrl+u clears")
	}
	m = spress(m, keyText("h"), keyText("x"), keyBksp)
	if m.input != "h" {
		t.Fatalf("input = %q", m.input)
	}
	m = spress(m, keyBksp, keyBksp) // backspace on empty is harmless
	if m.input != "" {
		t.Fatal("empty after backspaces")
	}
	if !strings.Contains(m.render(), "█") {
		t.Error("an open input shows the caret")
	}
	if !strings.Contains(m.render(), "ctrl+u clear") {
		t.Error("the hint explains the editing keys")
	}
	m = spress(m, keyEsc)
	if m.editing {
		t.Fatal("esc cancels")
	}
	// Secrets are never prefilled.
	m = cursorTo(t, m, "openai_api_key")
	m = spress(m, keyEnter)
	if !m.editing || m.input != "" {
		t.Fatalf("a secret opens empty, input=%q", m.input)
	}
	m = spress(m, keyText("s"), keyText("k"), keyEnter)
	if saved, _ := Settings().Load(); saved.OpenAIKey != "sk" {
		t.Fatalf("secret not saved: %q", saved.OpenAIKey)
	}
	// Opening it again and pressing enter changes nothing; only del clears it.
	m = spress(m, keyEnter)
	if out := m.render(); !strings.Contains(out, "empty keeps the current one") {
		t.Errorf("the hint must say what an empty field does:\n%s", out)
	}
	m = spress(m, keyEnter)
	if saved, _ := Settings().Load(); saved.OpenAIKey != "sk" || m.editing {
		t.Fatalf("an empty secret must keep the saved one: %q", saved.OpenAIKey)
	}
	m = spress(m, keyDel)
	if saved, _ := Settings().Load(); saved.OpenAIKey != "" {
		t.Fatal("del must clear the secret")
	}
}

func TestSettingsPickerNavigationEscAndCustomValue(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m = spress(cursorTo(t, m, "rerank_enabled"), keyRight)
	m.cfg.RerankProvider = "cohere"
	m.invalidateOptions()
	m = cursorTo(t, m, "rerank_model")
	m = spress(m, keyEnter)
	if !m.picking {
		t.Fatal("a select with options opens the picker")
	}
	m = spress(m, keyUp)
	if m.pick != 0 {
		t.Fatal("up stops at the first option")
	}
	m = spress(m, keyDown, keyDown, keyDown)
	if m.pick != len(m.filtered("rerank_model"))-1 {
		t.Fatalf("down stops at the last option: %d", m.pick)
	}
	if out := m.render(); !strings.Contains(out, "filter:") || !strings.Contains(out, "esc cancel") {
		t.Fatalf("picker view: %q", out)
	}
	m = spress(m, keyEsc)
	if m.picking {
		t.Fatal("esc closes the picker")
	}

	// A value no option matches is accepted as typed for AllowCustom fields.
	m = spress(m, keyEnter, keyText("m"), keyText("y"), keyText("-"), keyText("r"))
	if len(m.filtered("rerank_model")) != 0 {
		t.Fatal("the filter should match nothing")
	}
	if out := m.render(); !strings.Contains(out, `use "my-r"`) || !strings.Contains(out, "enter any name") {
		t.Fatalf("custom hint missing: %q", out)
	}
	m = spress(m, keyBksp, keyEnter)
	if saved, _ := Settings().Load(); saved.RerankModel != "my-" {
		t.Fatalf("custom model = %q", saved.RerankModel)
	}
}

func TestSettingsPickerRefusesEmptyEnterAndShowsNoMatch(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m = spress(cursorTo(t, m, "storage_mode"), keyEnter, keyText("z"), keyText("z"))
	if !strings.Contains(m.render(), "(no match)") {
		t.Fatal("no options and no custom values: say so")
	}
	m = spress(m, keyEnter)
	if !m.picking {
		t.Fatal("enter with nothing to pick keeps the picker open")
	}
}

func TestSettingsPickerErrorKeepsPickerOpen(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m.cfg.ServerAddr = "0.0.0.0:8080"
	if err := Settings().Save(m.cfg); err != nil {
		t.Fatal(err)
	}
	m = cursorTo(t, m, "auth")
	m = spress(m, keyEnter, keyText("o"), keyText("f"), keyText("f"), keyEnter)
	if m.err == nil || !m.picking {
		t.Fatalf("auth=off on a public address must be refused and keep the picker: err=%v", m.err)
	}
	if !strings.Contains(m.render(), "loopback") {
		t.Error("the picker shows the refusal")
	}
}

func TestSettingsDownloadedMessage(t *testing.T) {
	settingsHome(t)
	m := NewSettingsModel()
	m.downloading = "x"
	r, _ := m.Update(settingsDownloadedMsg{name: "bge", err: errors.New("disk full")})
	m = r.(SettingsModel)
	if m.downloading != "" || m.err == nil || m.notice != "" {
		t.Fatalf("failed download: %+v", m)
	}
	r, _ = m.Update(settingsDownloadedMsg{name: "bge"})
	m = r.(SettingsModel)
	if m.err != nil || m.notice != "Downloaded bge." {
		t.Fatalf("ok download: err=%v notice=%q", m.err, m.notice)
	}
	m.downloading = "bge"
	if !strings.Contains(m.render(), "Downloading bge") {
		t.Error("a running download is shown")
	}
}

func TestSettingsWindowHelper(t *testing.T) {
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = string(rune('a' + i))
	}
	tests := []struct {
		name    string
		cur, n  int
		first   string
		wantLen int
	}{
		{"too small to window", 10, 4, "a", 20},
		{"fits", 3, 30, "a", 20},
		{"cursor at top", 0, 10, "a", 10},
		{"cursor in middle", 10, 10, "f", 10},
		{"cursor at bottom", 19, 10, "k", 10},
	}
	for _, tc := range tests {
		got := window(lines, tc.cur, tc.n)
		if len(got) != tc.wantLen || got[0] != tc.first {
			t.Errorf("%s: len=%d first=%q", tc.name, len(got), got[0])
		}
	}
}

func TestEditTextKeys(t *testing.T) {
	if got := editText("héé", keyBksp); got != "hé" {
		t.Fatalf("backspace must drop one rune, got %q", got)
	}
	if got := editText("abc", keyCtrlU); got != "" {
		t.Fatalf("ctrl+u = %q", got)
	}
	if got := editText("a", keyText("b")); got != "ab" {
		t.Fatalf("typing = %q", got)
	}
	if got := editText("a", keyEsc); got != "a" {
		t.Fatalf("non-text keys leave the text: %q", got)
	}
}

func TestSettingsLoadErrorIsShown(t *testing.T) {
	home := settingsHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewSettingsModel()
	if m.err == nil || m.cfg == nil {
		t.Fatalf("a broken config must be reported, with a usable empty config: err=%v", m.err)
	}
	if !strings.Contains(strings.Join(strings.Fields(ansi.Strip(m.render())), " "), "not valid JSON") {
		t.Error("the error must be on screen")
	}
}

// Zero and "not set" are different for these settings: 0 is saved and shown,
// del removes the key, and a save of something else does not add it.
func TestSettingsZeroIsNotUnset(t *testing.T) {
	settingsHome(t)
	raw := func() map[string]any {
		data, err := os.ReadFile(configPath())
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := cursorTo(t, NewSettingsModel(), "temperature")
	if out := m.render(); !strings.Contains(out, "0.70") {
		t.Errorf("an unset temperature shows the default:\n%s", out)
	}
	m = spress(m, keyEnter, keyCtrlU, keyText("0"), keyEnter)
	if got := raw(); got["temperature"] != 0.0 || m.reg.Value(m.cfg, "temperature") != 0.0 {
		t.Fatalf("saved temperature %v", got["temperature"])
	}
	for _, key := range []string{"a2a_enabled", "translate_questions"} {
		if _, ok := raw()[key]; ok {
			t.Errorf("saving the temperature wrote %s", key)
		}
		m = spress(cursorTo(t, m, key), keyEnter)
		if raw()[key] != false {
			t.Errorf("%s not turned off: %v", key, raw()[key])
		}
		m = spress(m, keyDel)
		if v, ok := raw()[key]; ok || m.reg.Value(m.cfg, key) != true {
			t.Errorf("del must bring back the default (on) of %s: %v", key, v)
		}
	}
	m = spress(cursorTo(t, m, "temperature"), keyDel)
	if v, ok := raw()["temperature"]; ok || m.reg.Value(m.cfg, "temperature") != 0.7 {
		t.Errorf("del must reset the temperature: %v", v)
	}
	// A file of an older version is read as before.
	if err := os.WriteFile(configPath(), []byte(`{"temperature":0.4,"quiet":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg := LoadSavedConfig(); cfg == nil || cfg.Temperature == nil || *cfg.Temperature != 0.4 {
		t.Errorf("old file: %+v", cfg)
	}
}

// The model lists are read in the background: the screen works while a server
// does not answer, and says what went wrong under the field.
func TestSettingsModelListIsReadInTheBackground(t *testing.T) {
	asked := make(chan struct{}, 10)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked <- struct{}{}
		<-release
		http.Error(w, "broken", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	m := testSettingsConfig(t, OnboardResult{LLMProvider: "openai", OpenAIBaseURL: srv.URL, LLMModel: "one"})
	m = cursorTo(t, m, "llm_model")
	if out := m.render(); !strings.Contains(out, "one") || !strings.Contains(out, "reading the model list") {
		t.Fatalf("the screen must be there before the server answers:\n%s", out)
	}
	if r, _ := m.Update(keyRight); r.(SettingsModel).notice == "" {
		t.Error("→ must say that the list is still being read")
	}
	r, _ := m.Update(keyEnter)
	m = r.(SettingsModel)
	if !m.picking {
		t.Fatal("enter opens the picker while the list is being read")
	}
	if len(asked) != 0 {
		t.Fatal("a key or a redraw asked the server")
	}

	close(release)
	f := m.field("llm_model")
	opts, err := f.OptionsFrom(m.cfg)
	list := settingsOptionsMsg{key: "llm_model", generation: m.generation, list: optionList{opts: opts, err: err}}
	old := list
	old.generation--
	if r, _ := m.Update(old); !r.(SettingsModel).loading("llm_model") {
		t.Error("an answer from before the last change must be dropped")
	}
	r, _ = m.Update(list)
	m = r.(SettingsModel)
	if m.picking || !m.editing || m.input != "one" {
		t.Fatalf("without a list the name is typed: picking=%v editing=%v input=%q", m.picking, m.editing, m.input)
	}
	if !strings.Contains(m.render(), "could not list openai models") {
		t.Errorf("the reason must be under the field:\n%s", m.render())
	}
}

func TestSettingsPickerTypedNameWins(t *testing.T) {
	m := testSettingsConfig(t, OnboardResult{RerankEnabled: true, RerankProvider: "cohere"})
	m = spress(cursorTo(t, m, "rerank_model"), keyEnter)
	paste := func(s string) {
		r, _ := m.Update(tea.PasteMsg{Content: s})
		m = r.(SettingsModel)
	}
	// Part of the name of an option: still offered as a name of its own.
	paste("rerank-v3\n")
	if c := m.choices("rerank_model"); len(c) != 2 || c[1].Value != "rerank-v3" || m.pick != 0 {
		t.Fatalf("choices = %+v, pick %d", c, m.pick)
	}
	m = spress(m, keyDown, keyEnter)
	if m.err != nil || m.cfg.RerankModel != "rerank-v3" {
		t.Fatalf("model = %q, %v", m.cfg.RerankModel, m.err)
	}
}

func TestSettingsPasteIntoAField(t *testing.T) {
	m := testSettingsConfig(t, OnboardResult{})
	m = spress(cursorTo(t, m, "openai_base_url"), keyEnter, keyCtrlU)
	r, _ := m.Update(tea.PasteMsg{Content: "http://127.0.0.1:9/v1\n"})
	m = spress(r.(SettingsModel), keyEnter)
	if m.err != nil || m.cfg.OpenAIBaseURL != "http://127.0.0.1:9/v1" {
		t.Fatalf("pasted url = %q, %v", m.cfg.OpenAIBaseURL, m.err)
	}
}

// Nothing on the screen may be wider or higher than the terminal, and every
// group has one heading.
func TestSettingsFitTheTerminal(t *testing.T) {
	m := testSettingsConfig(t, OnboardResult{RerankEnabled: true, ProxyCover: true, SystemPrompt: strings.Repeat("long prompt ", 40)})
	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 60, Height: 30}, {Width: 140, Height: 45}} {
		r, _ := m.Update(size)
		m = withOptions(r.(SettingsModel))
		for i, key := range m.rows() {
			m.cursor = i
			out := ansi.Strip(m.render())
			if h := lipgloss.Height(out); h > size.Height {
				t.Errorf("%dx%d, %s: %d rows", size.Width, size.Height, key, h)
			}
			if w := lipgloss.Width(out); w > size.Width {
				t.Errorf("%dx%d, %s: %d columns", size.Width, size.Height, key, w)
			}
			if key != "" && !strings.Contains(out, "▸ "+m.field(key).Label) {
				t.Errorf("%dx%d: the cursor row %s is not on screen", size.Width, size.Height, key)
			}
		}
	}
	seen, group := map[string]bool{}, ""
	for _, f := range m.reg.Fields {
		if f.Group != group {
			if group = f.Group; seen[group] {
				t.Errorf("group %q has two headings (at %s)", group, f.Key)
			}
			seen[group] = true
		}
	}
}

// "quiet" is no setting any more; a config.json that has it still loads.
func TestSettingsOldQuietKeyIsIgnored(t *testing.T) {
	home := settingsHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), []byte(`{"quiet": true, "top_k": 7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewSettingsModel()
	if m.err != nil || m.cfg.TopK != 7 {
		t.Fatalf("top_k = %d, %v", m.cfg.TopK, m.err)
	}
	if _, ok := m.reg.Field("quiet"); ok {
		t.Error("nothing reads quiet, so it must not be offered")
	}
}
