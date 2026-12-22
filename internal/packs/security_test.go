package packs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPack_RejectsSymlinkEscapeAndBadID(t *testing.T) {
	root := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.yaml")
	if err := os.WriteFile(secret, []byte("- secret: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	packDir := filepath.Join(root, "escape")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "pack.yaml"), []byte("id: escape\nversion: '1'\ncontent_files:\n  - data.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(packDir, "data.yaml")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	reg := New(root)
	if err := reg.Reload(); err == nil {
		t.Fatal("expected symlink escape error")
	}
	if len(reg.List()) != 0 {
		t.Fatalf("escaped pack was loaded: %+v", reg.List())
	}

	badDir := filepath.Join(root, "badid")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "pack.yaml"), []byte("id: reload\nversion: '1'\ncontent_files:\n  - items.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "items.yaml"), []byte("- slug: a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPack(badDir); err == nil {
		t.Fatal("expected reserved id 'reload' to be rejected")
	}
}
