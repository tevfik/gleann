package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenCodePluginHasSingletonGuardAndNoStickyHint(t *testing.T) {
	if !strings.Contains(openCodePlugin, "globalThis.__gleannOpenCodeActive") {
		t.Fatal("openCodePlugin missing singleton dedup guard")
	}
	if !strings.Contains(openCodePlugin, "activeSet.delete(activeKey)") {
		t.Fatal("openCodePlugin missing dispose cleanup for singleton set")
	}
	if !strings.Contains(openCodePlugin, "primaryCommandToken") {
		t.Fatal("openCodePlugin should scope recovery reminder to matching command family")
	}
	if !strings.Contains(openCodePlugin, "failureHintTurnsBySession") {
		t.Fatal("openCodePlugin should auto-clear failure hint after one turn")
	}
	if !strings.Contains(openCodePlugin, "gleann_memory_failure_add") {
		t.Fatal("openCodePlugin should suggest gleann_memory_failure_add on matching recovery")
	}
}

func TestOpenCodeRemoteAndLocalSwitch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "opencode.json")

	// 1. Write remote config with custom Authorization header.
	seed := `{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "gleann": {
        "type": "remote",
        "url": "http://127.0.0.1:8081/mcp",
        "headers": {
          "Authorization": "Bearer gl_custom"
        },
        "codemode": true
      }
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	// Re-running remote install preserves headers and codemode.
	if err := patchOpenCodeRemoteMCPServer(cfgPath, "gleann", "http://127.0.0.1:9090/mcp", true); err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	raw, _ := os.ReadFile(cfgPath)
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	entry := cfg["mcp"].(map[string]any)["servers"].(map[string]any)["gleann"].(map[string]any)
	if entry["url"] != "http://127.0.0.1:9090/mcp" {
		t.Fatalf("url = %v", entry["url"])
	}
	if entry["codemode"] != true {
		t.Fatalf("expected explicit codemode=true preserved, got %v", entry["codemode"])
	}
	hdrs, _ := entry["headers"].(map[string]any)
	if hdrs["Authorization"] != "Bearer gl_custom" {
		t.Fatalf("expected Authorization header preserved, got %v", entry["headers"])
	}

	// Switching back to local replaces remote cleanly (no leftover url field).
	if err := patchOpenCodeMCPServer(cfgPath, "gleann", "/usr/local/bin/gleann", []string{"mcp", "--clean-names"}, true); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(cfgPath)
	cfg = nil
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	entry = cfg["mcp"].(map[string]any)["servers"].(map[string]any)["gleann"].(map[string]any)
	if entry["type"] != "local" {
		t.Fatalf("expected type=local after switch, got %v", entry["type"])
	}
	if _, hasURL := entry["url"]; hasURL {
		t.Fatalf("expected url removed after switching to local: %v", entry)
	}
	cmds, _ := entry["command"].([]any)
	if len(cmds) != 3 || cmds[0] != "/usr/local/bin/gleann" || cmds[1] != "mcp" || cmds[2] != "--clean-names" {
		t.Fatalf("unexpected local command after switch: %v", cmds)
	}
}

func TestResolveRepoScopeAliasDoesNotHijackLogicalScope(t *testing.T) {
	dir := t.TempDir()
	docsDir := filepath.Join(dir, "docs")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	if got := resolveRepoScopeAlias("docs"); got != "docs" {
		t.Fatalf("resolveRepoScopeAlias(docs) = %q, want %q", got, "docs")
	}
	if got := resolveRepoScopeAlias("./docs"); got == "./docs" {
		t.Fatalf("expected path-like ./docs to resolve via DetectRepoScopeAt, got %q", got)
	}
}
