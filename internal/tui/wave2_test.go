package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/tevfik/gleann/modules/settings"
)

func TestSettingsMenuMasksSecretWhileEditing(t *testing.T) {
	m := NewSettingsModel()
	m.height = 40
	m.editing = true
	m.input = "sk-topsecret-value"

	// Move cursor to a Secret field.
	found := false
	rows := m.rows()
	for i, key := range rows {
		if key == "" {
			continue
		}
		if f := m.field(key); f.Type == settings.Secret {
			m.cursor = i
			found = true
			break
		}
	}
	if !found {
		t.Skip("no secret field found in settings registry")
	}
	view := m.View().Content
	if strings.Contains(view, "sk-topsecret-value") {
		t.Fatalf("secret input leaked plaintext in TUI view:\n%s", view)
	}
	if !strings.Contains(view, "•••") {
		t.Fatalf("expected bullet masking in secret input view:\n%s", view)
	}
}

func TestPluginModelEmptyCatalogDoesNotPanic(t *testing.T) {
	m := PluginModel{state: psMain}
	for _, r := range []rune{'i', 'u', 'm'} {
		m2, _ := m.updateMain(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = m2.(PluginModel)
	}
	m2, _ := m.updateMain(tea.KeyPressMsg{Code: tea.KeyEnter})
	_ = m2.(PluginModel)
}

func TestIndexManageModelShrunkListClampsCursor(t *testing.T) {
	m := IndexManageModel{
		indexDir: t.TempDir(),
		indexes:  nil,
		cursor:   5,
		state:    imConfirm,
	}
	m2, _ := m.updateConfirm(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m2.(IndexManageModel).state != imList {
		t.Fatalf("expected return to list on out-of-range confirm")
	}
	m.state = imStorage
	m3, _ := m.updateStorage(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m3.(IndexManageModel).state != imList {
		t.Fatalf("expected return to list on out-of-range storage confirm")
	}
}
