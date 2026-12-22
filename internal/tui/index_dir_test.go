package tui

import (
	"path/filepath"
	"testing"
)

// GLEANN_INDEX_DIR wins over the saved index_dir, as in the command line.
func TestEffectiveIndexDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", "")
	t.Setenv("GLEANN_INDEX_DIR", "")
	saved := &OnboardResult{IndexDir: filepath.Join(home, "saved"), Completed: true}
	if err := SaveConfig(*saved); err != nil {
		t.Fatal(err)
	}

	if got := EffectiveIndexDir(nil); got != DefaultIndexDir() {
		t.Errorf("nothing set: %q", got)
	}
	if got := loadConfig().IndexDir; got != saved.IndexDir {
		t.Errorf("saved only: %q, want %q", got, saved.IndexDir)
	}
	t.Setenv("GLEANN_INDEX_DIR", "~/env")
	if got, want := loadConfig().IndexDir, filepath.Join(home, "env"); got != want {
		t.Errorf("variable and saved: %q, want %q", got, want)
	}
}
