package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Codex and Gemini CLI read the same hook layout as Claude Code: an event
// holds matcher groups, and a group holds the commands in its own "hooks"
// list. Both run gleann's hook once per session, because the text of a
// tool-use hook that allows the call never reaches the model.

// reportHintText is what the session hooks add to the context.
const reportHintText = "[gleann] GRAPH_REPORT.md found: read it for the repository overview."

// addSessionStartHook makes handler the one gleann hook in the settings file
// at path and keeps everything else in it. removeLegacy drops entries written
// in a format older versions used and describes what it removed.
func addSessionStartHook(path string, handler map[string]interface{}, removeLegacy func(hooks map[string]interface{}) []string) error {
	if skipSymlink(os.Stdout, path) {
		return nil
	}
	data, root, err := readJSONObject(path)
	if err != nil {
		return err
	}
	hooks, err := jsonChildObject(path, root, "hooks")
	if err != nil {
		return err
	}
	removed := removeLegacy(hooks)
	if len(removed) == 0 && sessionStartHookCurrent(hooks, handler) {
		fmt.Printf("  (gleann hook already in %s)\n", path)
		return nil
	}
	removed = append(removed, removeGleannClaudeHooks(hooks)...)
	for _, r := range removed {
		fmt.Printf("  - removed gleann hook (%s)\n", r)
	}
	start, ok := hooks["SessionStart"].([]interface{})
	if !ok && hooks["SessionStart"] != nil {
		return fmt.Errorf("\"SessionStart\" in %s is not a list (left unchanged)", path)
	}
	hooks["SessionStart"] = append(start, map[string]interface{}{"hooks": []interface{}{handler}})
	root["hooks"] = hooks
	return writeJSONObject(path, data, root)
}

// sessionStartHookCurrent reports whether the only gleann hook is a
// SessionStart one that runs the commands of handler.
func sessionStartHookCurrent(hooks, handler map[string]interface{}) bool {
	n, current := 0, false
	for _, event := range claudeHookEvents {
		entries, _ := hooks[event].([]interface{})
		for _, e := range entries {
			m, _ := e.(map[string]interface{})
			inner, _ := m["hooks"].([]interface{})
			for _, h := range inner {
				hm, _ := h.(map[string]interface{})
				if cmd, _ := hm["command"].(string); isGleannHookCommand(cmd) {
					n++
					current = event == "SessionStart" && cmd == handler["command"] && hm["commandWindows"] == handler["commandWindows"]
				}
			}
		}
	}
	return n == 1 && current
}

// removeSessionStartHook removes every gleann hook from path, including the
// older formats, and deletes the file if nothing else is left in it. A file
// without a gleann hook is not rewritten.
func removeSessionStartHook(path string, removeLegacy func(hooks map[string]interface{}) []string) error {
	if skipSymlink(os.Stdout, path) {
		return nil
	}
	data, root, err := readJSONObject(path)
	if err != nil {
		fmt.Printf("  ⚠ %v\n", err)
		return nil
	}
	hooks, ok := root["hooks"].(map[string]interface{})
	if !ok {
		return nil
	}
	removed := append(removeLegacy(hooks), removeGleannClaudeHooks(hooks)...)
	if len(removed) == 0 {
		return nil
	}
	for _, r := range removed {
		fmt.Printf("  - removed gleann hook (%s)\n", r)
	}
	if len(hooks) == 0 {
		delete(root, "hooks")
	}
	return writeJSONOrRemove(path, data, root)
}

// removeLegacyCodexHooks drops the PreToolUse entry older versions
// wrote. It had the command next to the matcher instead of in a "hooks"
// list, so Codex never ran it.
func removeLegacyCodexHooks(hooks map[string]interface{}) []string {
	entries, ok := hooks["PreToolUse"].([]interface{})
	if !ok {
		return nil
	}
	var removed []string
	var kept []interface{}
	for _, e := range entries {
		m, _ := e.(map[string]interface{})
		if cmd, _ := m["command"].(string); strings.Contains(cmd, "[gleann] GRAPH_REPORT.md") {
			removed = append(removed, "PreToolUse: "+shortHookCommand(cmd))
			continue
		}
		kept = append(kept, e)
	}
	if len(kept) == 0 {
		delete(hooks, "PreToolUse")
	} else {
		hooks["PreToolUse"] = kept
	}
	return removed
}

// removeLegacyGeminiHooks drops the "gleann" key older versions wrote directly
// under "hooks". Gemini CLI takes that key for an unknown event.
func removeLegacyGeminiHooks(hooks map[string]interface{}) []string {
	if _, ok := hooks["gleann"]; !ok {
		return nil
	}
	delete(hooks, "gleann")
	return []string{"gleann: old format"}
}

// codexHasGleannHook reports whether dir's Codex hooks hold a gleann hook.
func codexHasGleannHook(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, ".codex", "hooks.json"))
	return err == nil && (strings.Contains(string(data), gleannHookMarker) || strings.Contains(string(data), "[gleann] GRAPH_REPORT.md"))
}
