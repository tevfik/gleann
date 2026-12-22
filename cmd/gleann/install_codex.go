package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// codexSessionHook prints the report hint; Codex adds the plain stdout of a
// SessionStart hook to the context.
func codexSessionHook() map[string]interface{} {
	return map[string]interface{}{
		"type":           "command",
		"command":        `if [ -f GRAPH_REPORT.md ]; then echo "` + reportHintText + `"; fi ` + gleannHookMarker,
		"commandWindows": `powershell -NoProfile -Command "if (Test-Path GRAPH_REPORT.md) { '` + reportHintText + `' }"`,
		"timeout":        10,
	}
}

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
	if err := addSessionStartHook(hooksPath, codexSessionHook(), removeLegacyCodexHooks); err != nil {
		return fmt.Errorf("writing hooks.json: %w", err)
	}
	fmt.Printf("  • %s  (SessionStart hook; Codex asks you to trust it once, see /hooks)\n", hooksPath)
	return nil
}

func uninstallCodex(dir, home string) error {
	if err := removeSessionStartHook(filepath.Join(dir, ".codex", "hooks.json"), removeLegacyCodexHooks); err != nil {
		return err
	}
	return removeSharedAgentsSection(dir)
}
