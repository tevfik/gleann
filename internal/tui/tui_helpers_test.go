package tui

import (
	"testing"
	"time"
)

// ── timeAgo ───────────────────────────────────────────────────

func TestTimeAgo(t *testing.T) {
	tests := []struct {
		name string
		t    time.Time
		want string
	}{
		{"zero", time.Time{}, ""},
		{"just now", time.Now().Add(-30 * time.Second), "just now"},
		{"minutes", time.Now().Add(-15 * time.Minute), "15m ago"},
		{"hours", time.Now().Add(-5 * time.Hour), "5h ago"},
		{"days", time.Now().Add(-3 * 24 * time.Hour), "3d ago"},
		{"old", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), "Jan 1, 2020"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := timeAgo(tt.t)
			if got != tt.want {
				t.Errorf("timeAgo() = %q, want %q", got, tt.want)
			}
		})
	}
}

// ── findClosestFloat ──────────────────────────────────────────

// ── findClosestInt ────────────────────────────────────────────

// ── intAbs ────────────────────────────────────────────────────

// ── capitalize ────────────────────────────────────────────────

// ── parseGitHubURL ────────────────────────────────────────────

// ── pluginOwner ───────────────────────────────────────────────

// ── pluginStatus String/Badge ─────────────────────────────────

// ── settingsMenuItems ─────────────────────────────────────────

// ── Logo / SmallLogo ──────────────────────────────────────────

// ── DefaultIndexDir / DefaultModelsDir / configPath ───────────

func TestConfigPath(t *testing.T) {
	path := configPath()
	if path == "" {
		t.Fatal("expected non-empty")
	}
}

// ── pickPreferred ─────────────────────────────────────────────

// ── pickBestModels ────────────────────────────────────────────

// ── jsonUnmarshal / jsonMarshalIndent ─────────────────────────

// ── ExpandPath ────────────────────────────────────────────────
