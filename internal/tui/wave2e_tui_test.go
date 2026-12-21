package tui

import (
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestSettingsMenuItemsMatchValues(t *testing.T) {
	m := NewOnboardModel()
	items := settingsMenuItems()
	vals := m.settingsMenuValues()
	if len(items) != len(vals) {
		t.Fatalf("settingsMenuItems len=%d != settingsMenuValues len=%d", len(items), len(vals))
	}
	if vals[0] != "" {
		t.Errorf("vals[0] = %q, want empty string for All Settings row", vals[0])
	}
}

func TestSettingsRegistryResetAndUpdateIsolation(t *testing.T) {
	reg := Settings()
	on := true
	maxChars := 1200
	cfg := &OnboardResult{
		A2AEnabled:        &on,
		EmbeddingMaxChars: &maxChars,
		embMaxChars:       1200,
	}
	if err := reg.Set(cfg, "embedding_max_chars", -1); err != nil {
		t.Fatalf("Set embedding_max_chars=-1: %v", err)
	}
	if got := reg.Value(cfg, "embedding_max_chars"); got != -1 {
		t.Fatalf("embedding_max_chars = %v, want -1", got)
	}

	// Failed Update must not mutate caller's *bool pointer.
	_, errs := reg.Update(cfg, map[string]any{
		"a2a_enabled":          false,
		"embedding_batch_size": -99,
	})
	if len(errs) == 0 {
		t.Fatal("expected validation error for negative embedding_batch_size")
	}
	if cfg.A2AEnabled == nil || !*cfg.A2AEnabled {
		t.Fatalf("failed Update mutated A2AEnabled to %v", cfg.A2AEnabled)
	}
}

func TestOnboardPrevPhaseCoversWizardPhases(t *testing.T) {
	for _, ph := range []wizardPhase{phaseA2A, phaseEmbFetching, phaseLLMFetching, phaseCustomHFInput} {
		m := OnboardModel{phase: ph}
		if prev := m.prevPhase(); prev < 0 {
			t.Errorf("phase %d has prevPhase()=%d, want >= 0", ph, prev)
		}
	}
	_ = gleann.DefaultConfig()
}
