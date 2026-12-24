package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// The start screen fits the terminal, so the selected entry is on screen.
func TestHomeFitsTheTerminal(t *testing.T) {
	for _, h := range []int{8, 12, 20, 21, 24, 30, 50} {
		m, _ := NewHomeModel().Update(tea.WindowSizeMsg{Width: 80, Height: h})
		view := m.(HomeModel).View().Content
		if got := lipgloss.Height(strings.TrimSuffix(view, "\n")); got > h {
			t.Errorf("%d rows for a terminal of %d:\n%s", got, h, view)
		}
		if !strings.Contains(view, "Setup") || !strings.Contains(view, "Quit") {
			t.Errorf("height %d: entries are missing:\n%s", h, view)
		}
	}
}

func TestSettingsShowTheOpenAIAddress(t *testing.T) {
	cfg := &OnboardResult{Completed: true, EmbeddingProvider: "openai", LLMProvider: "openai", OpenAIBaseURL: "http://198.51.100.7:4000/v1"}
	vals := strings.Join(NewOnboardModelWithConfig(cfg).settingsMenuValues(), "\n")
	if strings.Count(vals, cfg.OpenAIBaseURL) != 2 || strings.Contains(vals, "11434") {
		t.Errorf("settings: %s", vals)
	}
}
