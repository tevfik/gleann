package tui

import (
	"errors"
	"testing"
)

// A model list that arrives after esc must not reopen the step the user left.
func TestOnboardLateModelListIsDropped(t *testing.T) {
	list := []ModelInfo{{Name: "bge-m3"}}

	t.Run("menu", func(t *testing.T) {
		for _, tc := range []struct {
			item wizardPhase
			msg  modelsFetchedMsg
		}{
			{phaseEmbModel, modelsFetchedMsg{models: list}},
			{phaseLLMModel, modelsFetchedMsg{models: list, forLLM: true}},
			{phaseRerankModel, modelsFetchedMsg{models: list, forReranker: true}},
		} {
			m := NewOnboardModelWithConfig(&OnboardResult{EmbeddingProvider: "ollama", LLMProvider: "ollama", RerankEnabled: true})
			m = menuAt(t, m, tc.item)
			late := tc.msg
			late.fetchID = m.fetchID
			m, _ = step(t, m, "esc")
			if m = feed(t, m, late); m.phase != phaseMenu {
				t.Errorf("%v: the late list opened phase %v", tc.item, m.phase)
			}

			// Opening the entry again waits for its own list.
			m = menuAt(t, m, tc.item)
			waiting := m.phase
			if m = feed(t, m, late); m.phase != waiting {
				t.Errorf("%v: the old list was taken for the new one", tc.item)
			}
			own := tc.msg
			own.fetchID = m.fetchID
			if m = feed(t, m, own); m.phase != tc.item {
				t.Errorf("%v: the step's own list was not shown, phase %v", tc.item, m.phase)
			}
		}
	})

	t.Run("wizard", func(t *testing.T) {
		m := NewOnboardModel()
		m.phase = phaseEmbOllamaKey
		m, _ = step(t, m, "enter")
		late := modelsFetchedMsg{models: list, fetchID: m.fetchID}
		m, _ = step(t, m, "esc")
		left := m.phase
		if m = feed(t, m, late); m.phase != left {
			t.Errorf("the late list moved setup from phase %v to %v", left, m.phase)
		}
	})
}

// The requests carry the ID of the step that asked.
func TestOnboardFetchesCarryTheirID(t *testing.T) {
	m := NewOnboardModel()
	m.embHostInput.SetValue("http://127.0.0.1:1")
	m.llmHostInput.SetValue("http://127.0.0.1:1")
	m.fetchID = 7
	for i, msg := range []any{m.fetchEmbModels()(), m.fetchLLMModels()(), m.fetchRerankModels()()} {
		if got := msg.(modelsFetchedMsg).fetchID; got != 7 {
			t.Errorf("request %d has ID %d, want 7", i, got)
		}
	}
}

// A failed fetch opens the list that was asked for, not the main embedding one.
func TestOnboardFailedFetchKeepsTheAskedList(t *testing.T) {
	for _, phase := range []wizardPhase{phaseCodeEmbModel, phaseDocEmbModel} {
		m := NewOnboardModelWithConfig(&OnboardResult{EmbeddingProvider: "ollama", EmbeddingModel: "bge-m3"})
		m = menuAt(t, m, phase)
		m = feed(t, m, modelsFetchedMsg{err: errors.New("connection refused"), fetchID: m.fetchID})
		if m.phase != phase || m.fetchErr == "" {
			t.Errorf("phase %v, error %q; want phase %v with the error", m.phase, m.fetchErr, phase)
		}
	}
}

// Leaving the code model's fetch must not redirect the next embedding list.
func TestOnboardEmbModelAfterLeavingCodeModelFetch(t *testing.T) {
	m := NewOnboardModelWithConfig(&OnboardResult{EmbeddingProvider: "ollama", EmbeddingModel: "bge-m3"})
	m, _ = step(t, menuAt(t, m, phaseCodeEmbModel), "esc")
	m = menuAt(t, m, phaseEmbModel)
	m = feed(t, m, modelsFetchedMsg{models: models("bge-m3"), fetchID: m.fetchID})
	if m.phase != phaseEmbModel {
		t.Errorf("the embedding model entry opened phase %v", m.phase)
	}
}
