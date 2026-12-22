package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// ── Free-text model entry ─────────────────────────────────────

// isModelSelectPhase reports whether phase shows a model list with the
// free-text "Other model" field.
func isModelSelectPhase(p wizardPhase) bool {
	switch p {
	case phaseEmbModel, phaseCodeEmbModel, phaseDocEmbModel, phaseLLMModel, phaseRerankModel:
		return true
	}
	return false
}

// modelListPos returns the length of the current model list and its cursor.
func (m OnboardModel) modelListPos() (n, cursor int) {
	switch m.phase {
	case phaseEmbModel:
		return len(m.embModels), m.embModelIdx
	case phaseCodeEmbModel:
		return len(m.codeModelOptions()), m.codeEmbModelIdx
	case phaseDocEmbModel:
		return len(m.docModelOptions()), m.docEmbModelIdx
	case phaseLLMModel:
		return len(m.llmModels), m.llmModelIdx
	case phaseRerankModel:
		return len(m.rerankModels), m.rerankModelIdx
	}
	return 0, 0
}

// handleModelInputKey handles the "Custom…" row below a model list. Moving
// down past the last model selects it; while it is selected, typing edits the
// field, up returns to the list and enter uses the typed name. Every other
// key is left to the list (handled=false), which works as before.
func (m OnboardModel) handleModelInputKey(msg tea.KeyPressMsg) (OnboardModel, tea.Cmd, bool) {
	if m.modelInputPhase != m.phase {
		m.modelInput.SetValue("")
		m.modelInput.Blur()
		m.onCustom = false
		m.modelInputPhase = m.phase
	}
	key := msg.String()
	n, cursor := m.modelListPos()
	if !m.onCustom {
		if (key == "down" || key == "j") && cursor >= n-1 {
			m.onCustom = true
			return m, m.modelInput.Focus(), true
		}
		return m, nil, false
	}
	switch key {
	case "up":
		if n > 0 {
			m.onCustom = false
			m.modelInput.Blur()
		}
		return m, nil, true
	case "down":
		return m, nil, true
	case "tab", "shift+tab":
		m.onCustom = false // the filter toggle resets the cursor to the top
		m.modelInput.Blur()
		return m, nil, false
	case "enter":
		typed := strings.TrimSpace(m.modelInput.Value())
		if typed == "" {
			return m, nil, true // nothing to use yet
		}
		m.useTypedModel(typed)
		m.onCustom = false
		m.modelInput.Blur()
		return m, nil, false // the list's own enter confirms the now-selected entry
	}
	var cmd tea.Cmd
	m.modelInput, cmd = m.modelInput.Update(msg)
	return m, cmd, true
}

// useTypedModel makes the typed name the highlighted entry of the current list.
func (m *OnboardModel) useTypedModel(name string) {
	switch m.phase {
	case phaseEmbModel:
		m.embModels, m.embModelIdx = selectModel(m.embModels, name, m.embIsLocal())
		m.embAllModels, _ = selectModel(m.embAllModels, name, m.embIsLocal())
	case phaseLLMModel:
		m.llmModels, m.llmModelIdx = selectModel(m.llmModels, name, m.llmIsLocal())
		m.llmAllModels, _ = selectModel(m.llmAllModels, name, m.llmIsLocal())
	case phaseRerankModel:
		m.rerankModels, m.rerankModelIdx = selectModel(m.rerankModels, name, false)
		m.rerankAllModels, _ = selectModel(m.rerankAllModels, name, false)
	case phaseCodeEmbModel:
		m.codeEmbeddingModel = name
		m.syncCodeEmbModelIdx()
	case phaseDocEmbModel:
		m.docEmbeddingModel = name
		m.syncDocEmbModelIdx()
	}
}
