package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func getGeminiMDSection(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	return strings.ReplaceAll(geminiMDSection, "<name>", idx)
}

const geminiMDSection = `
<!-- gleann -->
## gleann code intelligence

When the current project has a gleann index (its GEMINI.md/AGENTS.md names one, or
` + "`gleann index list`" + ` shows it), use gleann before searching source files. Otherwise ignore
this section. Below, ` + "`<name>`" + ` is that index's name.
- ` + "`gleann search <name> <query>`" + ` — semantic search
- ` + "`gleann graph map --index <name>`" + ` — compact repo map
- ` + "`gleann graph explain <fqn> --index <name>`" + ` — callers, callees, blast radius (fully qualified name)
- ` + "`gleann graph query <pattern> --index <name>`" + ` — find FQNs matching a pattern, then the BFS neighbourhood of the first match
- ` + "`gleann index sync <name>`" + ` — run after editing code
- If a GRAPH_REPORT.md exists you may read it.
<!-- /gleann -->
`

// geminiHookCommand prints the report hint as the JSON object Gemini CLI
// expects on stdout; plain text there would be a parse failure. Gemini CLI
// runs hooks with bash, and with PowerShell on Windows.
func geminiHookCommand(goos string) string {
	out := `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"` + reportHintText + `"}}`
	if goos == "windows" {
		return `if (Test-Path GRAPH_REPORT.md) { '` + out + `' } else { '{}' } ` + gleannHookMarker
	}
	return `if [ -f GRAPH_REPORT.md ]; then echo '` + out + `'; else echo '{}'; fi ` + gleannHookMarker
}

// installGemini writes the project-level GEMINI.md and .gemini/ into dir.
func installGemini(dir, home string) error {
	return installGeminiAt(filepath.Join(dir, "GEMINI.md"), filepath.Join(dir, ".gemini"), getGeminiMDSection(getActiveInstallIndex(dir)))
}

// installGeminiUser writes the user-level ~/.gemini/GEMINI.md and settings.
func installGeminiUser(home string) error {
	geminiDir := filepath.Join(home, ".gemini")
	return installGeminiAt(filepath.Join(geminiDir, "GEMINI.md"), geminiDir, getGeminiMDSection(""))
}

func installGeminiAt(geminiMDPath, geminiDir, content string) error {
	if err := os.MkdirAll(geminiDir, 0o755); err != nil {
		return fmt.Errorf("creating .gemini: %w", err)
	}
	// GEMINI.md
	if err := upsertSection(os.Stdout, os.Stdout, geminiMDPath, content, "<!-- gleann -->", "<!-- /gleann -->"); err != nil {
		return fmt.Errorf("writing GEMINI.md: %w", err)
	}
	fmt.Printf("  • %s\n", geminiMDPath)

	// .gemini/settings.json
	if err := os.MkdirAll(geminiDir, 0o755); err != nil {
		return fmt.Errorf("creating .gemini: %w", err)
	}
	settingsPath := filepath.Join(geminiDir, "settings.json")
	if err := patchGeminiSettings(settingsPath); err != nil {
		return fmt.Errorf("patching .gemini/settings.json: %w", err)
	}
	fmt.Printf("  • %s  (SessionStart hook)\n", settingsPath)
	return nil
}

func patchGeminiSettings(path string) error {
	return addSessionStartHook(path, map[string]interface{}{
		"name":    "gleann",
		"type":    "command",
		"command": geminiHookCommand(runtime.GOOS),
		"timeout": 10000, // milliseconds
	}, removeLegacyGeminiHooks)
}

func uninstallGemini(dir, home string) error {
	return uninstallGeminiAt(filepath.Join(dir, "GEMINI.md"), filepath.Join(dir, ".gemini"))
}

func uninstallGeminiUser(home string) error {
	geminiDir := filepath.Join(home, ".gemini")
	return uninstallGeminiAt(filepath.Join(geminiDir, "GEMINI.md"), geminiDir)
}

func uninstallGeminiAt(geminiMDPath, geminiDir string) error {
	_ = removeMarkedSection(geminiMDPath, "<!-- gleann -->", "<!-- /gleann -->")
	return removeSessionStartHook(filepath.Join(geminiDir, "settings.json"), removeLegacyGeminiHooks)
}
