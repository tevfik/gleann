package main

import (
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
)

func TestResolveMCPIndexDir(t *testing.T) {
	home := t.TempDir()
	saved := &tui.OnboardResult{IndexDir: filepath.Join(home, "saved-indexes")}

	t.Setenv("GLEANN_INDEX_DIR", "")
	t.Setenv("GLEANN_CONFIG_DIR", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got, want := resolveMCPIndexDir(home, nil), filepath.Join(home, ".gleann", "indexes"); got != want {
		t.Fatalf("default index dir = %q, want %q", got, want)
	}
	cfgDir := filepath.Join(home, "custom-cfg")
	t.Setenv("GLEANN_CONFIG_DIR", cfgDir)
	if got, want := resolveMCPIndexDir(home, nil), filepath.Join(cfgDir, "indexes"); got != want {
		t.Fatalf("GLEANN_CONFIG_DIR index dir = %q, want %q", got, want)
	}
	if got, want := resolveMCPIndexDir(home, saved), saved.IndexDir; got != want {
		t.Fatalf("saved index dir = %q, want %q", got, want)
	}

	envDir := filepath.Join(home, "env-indexes")
	t.Setenv("GLEANN_INDEX_DIR", envDir)
	if got := resolveMCPIndexDir(home, saved); got != envDir {
		t.Fatalf("env index dir = %q, want %q", got, envDir)
	}
}
