package tui

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// A failed request leaves no empty answer behind, even when a system line was
// added after its placeholder, and keeps the answers before it.
func TestChatErrorRemovesPlaceholderBeforeSystemLine(t *testing.T) {
	m := newTestChatModel(t)
	m.messages = []chatMsg{
		{role: "user", content: "first"}, {role: "assistant", content: "answer"},
		{role: "user", content: "second"}, {role: "assistant"},
	}
	m.waiting = true
	m = chatKeys(t, m, "ctrl+m") // adds a system line
	if last := m.messages[len(m.messages)-1]; last.role != "system" {
		t.Fatalf("no system line after the placeholder: %+v", m.messages)
	}

	// The second error finds no placeholder and must not take the older answer.
	for range 2 {
		next, _ := m.Update(streamErrorMsg{err: errors.New("connection lost")})
		m = next.(ChatModel)
	}
	answers := 0
	for _, msg := range m.messages {
		if msg.role == "assistant" {
			answers++
			if msg.content != "answer" {
				t.Errorf("left an answer %q", msg.content)
			}
		}
	}
	if answers != 1 {
		t.Errorf("%d answers left, want the first one only", answers)
	}
}

// Resizing the window while a panel is open lays out the chat behind it too.
func TestChatResizeBehindOverlay(t *testing.T) {
	size := tea.WindowSizeMsg{Width: 132, Height: 51}
	next, _ := newTestChatModel(t).Update(size)
	want := next.(ChatModel)

	for name, open := range map[string]func(*ChatModel){
		"settings": func(m *ChatModel) { m.showSettings = true },
		"prompt":   func(m *ChatModel) { m.showSettings, m.editingPrompt = true, true },
		"history":  func(m *ChatModel) { m.showHistory = true },
	} {
		m := newTestChatModel(t)
		open(&m)
		next, _ := m.Update(size)
		got := next.(ChatModel)
		if got.showSettings != m.showSettings || got.editingPrompt != m.editingPrompt || got.showHistory != m.showHistory {
			t.Errorf("%s: the resize closed the panel", name)
		}
		if got.width != want.width || got.height != want.height ||
			got.viewport.Width() != want.viewport.Width() || got.viewport.Height() != want.viewport.Height() ||
			got.textarea.Width() != want.textarea.Width() {
			t.Errorf("%s: chat is %dx%d with input %d, want %dx%d with input %d", name,
				got.viewport.Width(), got.viewport.Height(), got.textarea.Width(),
				want.viewport.Width(), want.viewport.Height(), want.textarea.Width())
		}
	}
}
