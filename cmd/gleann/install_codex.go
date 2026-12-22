package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const codexHooksContent = `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "command": "if [ -f GRAPH_REPORT.md ]; then echo '[gleann] GRAPH_REPORT.md exists. Check god nodes before exploring files.' >&2; fi"
      }
    ]
  }
}
`

func installCodex(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)

	codexDir := filepath.Join(dir, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		return fmt.Errorf("creating .codex: %w", err)
	}
	hooksPath := filepath.Join(codexDir, "hooks.json")
	if err := writeJSONIfAbsent(hooksPath, codexHooksContent); err != nil {
		return fmt.Errorf("writing hooks.json: %w", err)
	}
	fmt.Printf("  • %s\n", hooksPath)
	return nil
}

func uninstallCodex(dir, home string) error {
	removeCodexGleannHook(filepath.Join(dir, ".codex", "hooks.json"))
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// removeCodexGleannHook removes only gleann's GRAPH_REPORT.md PreToolUse hook
// entry from .codex/hooks.json, deleting the file only if nothing else remains.
func removeCodexGleannHook(path string) {
	if sym, target, _ := isSymlink(path); sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return
	}
	rawHooks, ok := root["hooks"]
	if !ok {
		return
	}
	var hooks map[string]json.RawMessage
	if err := json.Unmarshal(rawHooks, &hooks); err != nil {
		return
	}
	rawPre, ok := hooks["PreToolUse"]
	if !ok {
		return
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(rawPre, &entries); err != nil {
		return
	}
	var kept []json.RawMessage
	removed := false
	for _, e := range entries {
		if strings.Contains(string(e), "[gleann] GRAPH_REPORT.md") {
			removed = true
			continue
		}
		kept = append(kept, e)
	}
	if !removed {
		return
	}
	if len(kept) == 0 {
		delete(hooks, "PreToolUse")
	} else {
		b, err := json.Marshal(kept)
		if err != nil {
			return
		}
		hooks["PreToolUse"] = b
	}
	if len(hooks) == 0 {
		delete(root, "hooks")
	} else {
		b, err := json.Marshal(hooks)
		if err != nil {
			return
		}
		root["hooks"] = b
	}
	if len(root) == 0 {
		_ = os.Remove(path)
		return
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, append(out, '\n'), 0o644)
}
