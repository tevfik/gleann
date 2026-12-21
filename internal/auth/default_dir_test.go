package auth

import (
	"path/filepath"
	"testing"
)

func TestDefaultDirHonorsConfigDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", dir)
	got := DefaultDir()
	want := filepath.Join(dir, "auth")
	if got != want {
		t.Fatalf("DefaultDir() = %q, want %q", got, want)
	}
}
