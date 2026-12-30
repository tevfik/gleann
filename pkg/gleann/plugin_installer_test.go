package gleann

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallPlugin(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)

	pluginDir := filepath.Join(tempHome, ".gleann", "plugins", "test-plugin")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := UninstallPlugin("test-plugin")
	if err != nil {
		t.Fatalf("UninstallPlugin failed: %v", err)
	}

	if _, err := os.Stat(pluginDir); !os.IsNotExist(err) {
		t.Fatalf("expected plugin dir to be removed")
	}
}

func TestRepoName(t *testing.T) {
	tests := []struct {
		url      string
		expected string
	}{
		{"https://github.com/tevfik/gleann.git", "gleann"},
		{"https://github.com/tevfik/gleann-plugin-docs", "gleann-plugin-docs"},
		{"invalid/url/", ""},
	}

	for _, tt := range tests {
		actual := repoName(tt.url)
		if actual != tt.expected {
			t.Errorf("repoName(%q) = %q, want %q", tt.url, actual, tt.expected)
		}
	}
}

func TestUninstallPluginReportsAFailedRegistryWrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", "")
	dir := filepath.Join(home, ".gleann", "plugins", "p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(home, ".gleann", "plugins.json")
	if err := os.WriteFile(reg, []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := UninstallPlugin("p"); err == nil {
		t.Error("a registry that cannot be read must be an error")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("nothing may be removed then: %v", err)
	}

	if err := os.WriteFile(reg, []byte(`{"plugins":[{"name":"p"}]}`), 0o444); err != nil {
		t.Fatal(err)
	}
	if f, err := os.OpenFile(reg, os.O_WRONLY, 0); err == nil {
		_ = f.Close()
		t.Skip("this user may write read-only files")
	}
	if _, err := UninstallPlugin("p"); err == nil || !strings.Contains(err.Error(), "not its entry") {
		t.Errorf("a failed write must be reported: %v", err)
	}
}
