package tui

import (
	"strings"
	"testing"
)

func saveRoles(t *testing.T) {
	t.Helper()
	testHome(t)
	if err := SaveConfig(OnboardResult{Completed: true, Roles: map[string][]string{
		"pirate":   {"Talk like a pirate.", "Be brief."},
		"reviewer": {"My own reviewer."},
	}}); err != nil {
		t.Fatal(err)
	}
}

// Roles of config.json change the system prompt like the built-in ones.
func TestSettingsApplyConfigRole(t *testing.T) {
	saveRoles(t)
	m := NewChatModel(testMockChat(), "idx", "mock")
	for name, want := range map[string]string{
		"pirate":   "Talk like a pirate.\nBe brief.",
		"reviewer": "My own reviewer.", // wins over the built-in role
	} {
		m.roleIdx = testIdx(t, m.roleNames, name)
		m.applySettings()
		if m.systemPrompt != want || m.chat.Config().SystemPrompt != want {
			t.Errorf("%s: panel %q, engine %q, want %q", name, m.systemPrompt, m.chat.Config().SystemPrompt, want)
		}
		if cfg := LoadSavedConfig(); cfg == nil || cfg.SystemPrompt != want || len(cfg.Roles) != 2 {
			t.Errorf("%s: not saved: %+v", name, cfg)
		}
	}
	// A built-in role with several parts is used whole.
	m.roleIdx = testIdx(t, m.roleNames, "shell")
	m.applySettings()
	if !strings.Contains(m.systemPrompt, "one-liners") || !strings.Contains(m.systemPrompt, "do not explain") {
		t.Errorf("shell: %q", m.systemPrompt)
	}
}

func chatKeys(t *testing.T, m ChatModel, keys ...string) ChatModel {
	t.Helper()
	for _, k := range keys {
		res, _ := m.Update(testKey(k))
		m = res.(ChatModel)
	}
	return m
}

// A prompt edited after choosing a role stays; an untouched one keeps the role.
func TestSettingsEditedPromptWinsOverRole(t *testing.T) {
	saveRoles(t)
	m := NewChatModel(testMockChat(), "idx", "mock")
	m.roleIdx = testIdx(t, m.roleNames, "pirate")
	m.applySettings()

	m = chatKeys(t, m, "ctrl+s")
	m.settingsCursor = fieldSystemPrompt
	m = chatKeys(t, m, "enter", "ctrl+s", "esc")
	if m.roleNames[m.roleIdx] != "pirate" || !strings.HasPrefix(m.systemPrompt, "Talk like") {
		t.Fatalf("an unchanged prompt must keep the role: %q %q", m.roleNames[m.roleIdx], m.systemPrompt)
	}

	m = chatKeys(t, m, "ctrl+s", "enter")
	m.promptInput.SetValue("my prompt")
	m = chatKeys(t, m, "ctrl+s", "esc")
	if m.systemPrompt != "my prompt" || m.chat.Config().SystemPrompt != "my prompt" || m.roleIdx != 0 {
		t.Errorf("prompt %q, engine %q, role %q", m.systemPrompt, m.chat.Config().SystemPrompt, m.roleNames[m.roleIdx])
	}
}

// Opening the settings during an answer must not stop it; the changes reach
// the engine when the answer is complete.
func TestSettingsDuringAnswerKeepStreaming(t *testing.T) {
	testHome(t)
	for _, closeEarly := range []bool{false, true} {
		m := NewChatModel(testMockChat(), "idx", "mock")
		oldPenalty := m.chat.RepeatPenalty()
		ch := make(chan string, 3)
		ch <- "one "
		ch <- "two "
		ch <- "three"
		close(ch)
		m.messages = append(m.messages, chatMsg{role: "assistant"})
		m.waiting = true

		res, cmd := m.Update(streamStartMsg{tokenChan: ch})
		m = chatKeys(t, res.(ChatModel), "ctrl+s")
		m.settingsCursor = fieldRepeatPenalty
		m = chatKeys(t, m, "l")
		if closeEarly {
			m = chatKeys(t, m, "esc")
			if m.chat.RepeatPenalty() != oldPenalty {
				t.Error("the engine was changed while the answer was running")
			}
		}
		for i := 0; m.waiting && cmd != nil && i < 10; i++ {
			res, cmd = m.Update(cmd())
			m = res.(ChatModel)
		}
		if m.waiting {
			t.Fatalf("closeEarly=%v: the answer never finished", closeEarly)
		}
		answer := ""
		for _, msg := range m.messages {
			if msg.role == "assistant" {
				answer = msg.content
			}
		}
		if answer != "one two three" {
			t.Errorf("closeEarly=%v: answer %q", closeEarly, answer)
		}
		if !closeEarly {
			if !m.showSettings {
				t.Error("the panel must stay open")
			}
			m = chatKeys(t, m, "esc")
		}
		if m.repeatPenalty == oldPenalty || m.chat.RepeatPenalty() != m.repeatPenalty {
			t.Errorf("closeEarly=%v: penalty panel %v, engine %v", closeEarly, m.repeatPenalty, m.chat.RepeatPenalty())
		}
	}
}

// Closing the panel writes what was changed in it and nothing else: a model
// from --llm-model or a default must not end up in config.json.
func TestSettingsSaveOnlyWhatChanged(t *testing.T) {
	testHome(t)
	saved := func() map[string]any {
		cfg := LoadSavedConfig()
		if cfg == nil {
			return nil
		}
		keys := jsonKeys(*cfg)
		for k, v := range keys {
			if m, ok := v.(map[string]any); v == "" || v == false || v == nil || ok && allZero(m) {
				delete(keys, k)
			}
		}
		return keys
	}
	m := NewChatModel(testMockChat(), "idx", "from-a-flag")
	m = chatKeys(t, m, "ctrl+s", "esc")
	if got := saved(); len(got) != 0 {
		t.Fatalf("an unchanged panel wrote %v", got)
	}
	m.temperature = 0.5
	m = chatKeys(t, m, "ctrl+s")
	m.settingsCursor = fieldTemperature
	for m.temperature > 0 {
		m = chatKeys(t, m, "left")
	}
	m = chatKeys(t, m, "esc")
	if got := saved(); len(got) != 1 || got["temperature"] != 0.0 {
		t.Fatalf("saved %v, want only temperature 0", got)
	}
	// 0 is the saved value of the next chat, not "unset".
	if next := NewChatModel(testMockChat(), "idx", "mock"); next.temperature != 0 || next.chat.Config().Temperature != 0 {
		t.Errorf("the next chat starts with temperature %v", next.temperature)
	}
}

// Leaving a role brings the prompt back that it replaced.
func TestSettingsRoleNoneRestoresThePrompt(t *testing.T) {
	for name, own := range map[string]string{"own prompt": "My own prompt.", "built-in prompt": ""} {
		t.Run(name, func(t *testing.T) {
			saveRoles(t)
			if err := UpdateConfig(func(c *OnboardResult) { c.SystemPrompt = own }); err != nil {
				t.Fatal(err)
			}
			m := NewChatModel(testMockChat(), "idx", "mock")
			before := m.systemPrompt
			for _, role := range []string{"pirate", "reviewer", "(none)"} {
				m = chatKeys(t, m, "ctrl+s")
				m.roleIdx = testIdx(t, m.roleNames, role)
				m = chatKeys(t, m, "esc")
			}
			if m.systemPrompt != before || m.chat.Config().SystemPrompt != before {
				t.Errorf("prompt after (none): %q, want %q", m.systemPrompt, before)
			}
			if got := LoadSavedConfig().SystemPrompt; got != own {
				t.Errorf("saved prompt %q, want %q", got, own)
			}
		})
	}
}
