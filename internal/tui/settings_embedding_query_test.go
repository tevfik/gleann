package tui

import (
	"strings"
	"testing"
)

func TestSettingsEmbeddingQueryTimeout(t *testing.T) {
	t.Setenv("GLEANN_EMBEDDING_QUERY_TIMEOUT", "")
	reg := Settings()
	f, ok := reg.Field("embedding_query_timeout")
	if !ok {
		t.Fatal("the registry (TUI and web UI) must list embedding_query_timeout")
	}
	if f.Group != groupEmbedding || f.Default != "10s" {
		t.Errorf("group %q default %v", f.Group, f.Default)
	}
	if !strings.Contains(f.Help, "GLEANN_EMBEDDING_QUERY_TIMEOUT") {
		t.Errorf("help does not name the variable: %s", f.Help)
	}
	settingsHome(t)
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"soon", "0", "0s", "-5s", "10"} {
		if err := reg.Set(c, "embedding_query_timeout", bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if _, errs := reg.Update(c, map[string]any{"embedding_query_timeout": " 30s "}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if got := reg.Display(c, "embedding_query_timeout"); got != "30s" {
		t.Fatalf("shows %q", got)
	}
	t.Setenv("GLEANN_EMBEDDING_QUERY_TIMEOUT", "5s")
	if p := f.Placeholder(c); !strings.Contains(p, "overridden by") {
		t.Fatalf("placeholder %q does not show the override", p)
	}
}
