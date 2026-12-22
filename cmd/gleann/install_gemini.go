package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

const geminiHook = `if [ -f GRAPH_REPORT.md ]; then echo '[gleann] GRAPH_REPORT.md found — review it before searching.' >&2; fi`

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
	fmt.Printf("  • %s  (BeforeTool hook added)\n", settingsPath)
	return nil
}

func patchGeminiSettings(path string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}

	var settings map[string]interface{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("invalid JSON: %w", err)
		}
	} else {
		settings = make(map[string]interface{})
	}

	hooks, _ := settings["hooks"].(map[string]interface{})
	if hooks == nil {
		hooks = make(map[string]interface{})
	}
	if hooks["gleann"] != nil {
		fmt.Printf("  (gleann hook already in %s)\n", path)
		return nil
	}
	hooks["gleann"] = map[string]interface{}{
		"event":   "BeforeTool",
		"matcher": "read_file|list_files|search_files",
		"command": geminiHook,
	}
	settings["hooks"] = hooks

	out, err := marshalKeepingOrder(data, settings)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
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
	settingsPath := filepath.Join(geminiDir, "settings.json")
	if sym, target, _ := isSymlink(settingsPath); sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", settingsPath, target)
	} else if data, err := os.ReadFile(settingsPath); err == nil {
		var settings map[string]interface{}
		if json.Unmarshal(data, &settings) == nil {
			if hooks, ok := settings["hooks"].(map[string]interface{}); ok {
				delete(hooks, "gleann")
				settings["hooks"] = hooks
				if out, err := marshalKeepingOrder(data, settings); err == nil {
					_ = os.WriteFile(settingsPath, append(out, '\n'), 0o644)
				}
			}
		}
	}
	return nil
}
