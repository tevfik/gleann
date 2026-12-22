package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func getClaudeMDSection(indexName string) string {
	return buildClaudeMDSection(indexName)
}

const (
	claudeSectionStart = "<!-- gleann: Code Intelligence & Search -->"
	claudeSectionEnd   = "<!-- /gleann -->"
)

// gleannHookMarker ends every hook command gleann writes, as a shell comment.
// Install and uninstall treat a hook whose command contains it as
// gleann-owned. It is specific enough that a user does not type it by accident
// (the earlier "[gleann]" echo prefix is not an ownership mark).
const gleannHookMarker = "# gleann-managed-hook"

// claudeHookTimeoutSeconds bounds the SessionStart hook (Claude Code's own
// default is 60 s).
const claudeHookTimeoutSeconds = 10

// claudeHookScript runs once per session (SessionStart): a one-line hint when
// a GRAPH_REPORT.md exists, then the memory window of the current repository
// (`gleann memory context` defaults to the detected repo scope plus global
// blocks), cut at 2000 bytes on a character boundary (--max-bytes) and
// omitted when empty. Stdout of a SessionStart hook becomes session context.
// Marker v1 cut with `head -c 2000`, which can split a multi-byte character;
// v1 hooks still carry the marker, so install replaces and uninstall removes
// them.
const claudeHookScript = `if [ -f GRAPH_REPORT.md ]; then echo "[gleann] GRAPH_REPORT.md found: read it for the repository overview."; fi; ctx=$(gleann memory context --max-bytes 2000 2>/dev/null); if [ -n "$ctx" ] && [ "$ctx" != "(empty memory context)" ]; then printf '[gleann] memory:\n%s\n' "$ctx"; fi ` + gleannHookMarker + ` v2`

// legacyClaudeHookCommands are the exact hook commands older gleann
// installers wrote. They carry no ownership marker, so they are matched by
// equality, never by substring: a user's own hook that mentions gleann stays.
var legacyClaudeHookCommands = []string{
	// gleann v1.0 - v1.20, PreToolUse on Glob|Grep|Read|LS.
	`if [ -f "GRAPH_REPORT.md" ]; then echo "[gleann] GRAPH_REPORT.md found — read it before searching source files." >&2; fi; gleann memory list 2>/dev/null | head -20 >&2`,
	// gleann release with a `memory list --json` PreToolUse hook (2000-byte cut).
	`if [ -f "GRAPH_REPORT.md" ]; then echo "[gleann] GRAPH_REPORT.md exists — read it before searching source files." >&2; fi; MC=$(gleann memory list --json 2>/dev/null | head -c 2000); if [ -n "$MC" ]; then echo "[gleann memory] $MC" >&2; fi`,
	// Unmarked first form of the SessionStart hook of this version.
	`if [ -f GRAPH_REPORT.md ]; then echo "[gleann] GRAPH_REPORT.md found: read it for the repository overview."; fi; ctx=$(gleann memory context 2>/dev/null | head -c 2000); if [ -n "$ctx" ] && [ "$ctx" != "(empty memory context)" ]; then printf '[gleann] memory:\n%s\n' "$ctx"; fi`,
}

// claudeHookEvents are the Claude Code events gleann hooks may live under: the
// current one and the one older installers used.
var claudeHookEvents = []string{"SessionStart", "PreToolUse"}

func isGleannHookCommand(cmd string) bool {
	if strings.Contains(cmd, gleannHookMarker) {
		return true
	}
	for _, l := range legacyClaudeHookCommands {
		if cmd == l {
			return true
		}
	}
	return false
}

func shortHookCommand(cmd string) string {
	r := []rune(cmd)
	if len(r) > 70 {
		return string(r[:70]) + "..."
	}
	return cmd
}

// claudeMCPBlock is the MCP part of the Claude section; the tool names are
// checked against the server's default profile by a test.
const claudeMCPBlock = `When the gleann MCP server is configured, prefer its tools over shell commands:
- ` + "`gleann_search`" + ` — hybrid semantic + lexical search over code and docs; ` + "`gleann_def`" + ` — go-to-definition for a symbol name; ` + "`gleann_read`" + ` — read a file by ` + "`path`" + ` in a compact mode (map/signatures/lines/task); it also returns the extracted text of indexed PDFs, scans, office files and audio/video recordings, which no other tool can read
- ` + "`gleann_doc_info`" + ` — what an indexed document is (type, how its text was obtained, pages, size) and a list of the documents and recordings of an index; ` + "`gleann_sync`" + ` with ` + "`files`" + ` converts a document that is not indexed yet
- ` + "`gleann_impact`" + ` — blast radius (transitive callers, affected files) before changing a symbol; ` + "`gleann_graph_neighbors`" + ` — direct callers and callees of a symbol (FQN or partial name)
- ` + "`gleann_sync`" + ` — refresh the index after editing code
- ` + "`memory_context`" + ` (load at session start), ` + "`memory_search`" + `, ` + "`memory_remember`" + `, ` + "`memory_forget`" + `, ` + "`memory_failure_add`" + ` — persistent memory
`

// buildClaudeMDSection renders the CLAUDE.md section. With an index name (a
// project-level install) the commands name it; without one (user-level) the
// text applies only to projects that have a gleann index.
func buildClaudeMDSection(indexName string) string {
	var sb strings.Builder
	sb.WriteString("\n" + claudeSectionStart + "\n")
	sb.WriteString("## gleann code intelligence\n\n")
	idx := indexName
	if idx == "" {
		sb.WriteString("When the current project has a gleann index — e.g. its AGENTS.md/CLAUDE.md names one, or\n")
		sb.WriteString("`gleann index list` shows it — use gleann before searching source files. Otherwise ignore\n")
		sb.WriteString("this section. Below, `<index>` is that index's name.\n\n")
		idx = "<index>"
	} else {
		sb.WriteString(fmt.Sprintf("This project is indexed in gleann under index name `%s`.\n\n", idx))
	}
	sb.WriteString(claudeMCPBlock)
	sb.WriteString("\nCLI fallback:\n")
	sb.WriteString(fmt.Sprintf("- `gleann search %s <query>` — semantic search\n", idx))
	sb.WriteString(fmt.Sprintf("- `gleann graph map --index %s` — compact repo map (top symbols by PageRank), to stdout\n", idx))
	sb.WriteString(fmt.Sprintf("- `gleann graph explain <fqn> --index %s` — callers, callees, blast radius (<fqn> is a fully qualified name)\n", idx))
	sb.WriteString(fmt.Sprintf("- `gleann graph callers <fqn> --index %s` / `gleann graph deps <fqn> --index %s` — who calls it / what it calls\n", idx, idx))
	sb.WriteString(fmt.Sprintf("- `gleann graph query <pattern> --index %s` — find FQNs matching a pattern (the FQNs explain/callers/deps need), then the BFS neighbourhood of the first match\n", idx))
	sb.WriteString(fmt.Sprintf("- `gleann graph path <from> <to> --index %s` — shortest dependency path\n", idx))
	sb.WriteString(fmt.Sprintf("- `gleann index sync %s` — run after editing code so the index follows\n\n", idx))
	sb.WriteString(fmt.Sprintf("If a `GRAPH_REPORT.md` exists you may read it; `gleann graph report --index %s` writes one\n", idx))
	sb.WriteString("(communities, god nodes; `--output <path>` chooses the file).\n")
	sb.WriteString(claudeSectionEnd + "\n")
	return sb.String()
}

// installClaude writes the project-level CLAUDE.md into dir.
func installClaude(dir, home string) error {
	return installClaudeAt(filepath.Join(dir, "CLAUDE.md"), home, getClaudeMDSection(getActiveInstallIndex(dir)))
}

// installClaudeUser writes the user-level ~/.claude/CLAUDE.md.
func installClaudeUser(home string) error {
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		return fmt.Errorf("creating ~/.claude: %w", err)
	}
	return installClaudeAt(filepath.Join(home, ".claude", "CLAUDE.md"), home, getClaudeMDSection(""))
}

func installClaudeAt(claudePath, home string, content string) error {
	// 1. CLAUDE.md
	if err := upsertSection(os.Stdout, os.Stdout, claudePath, content, "<!-- gleann: Code Intelligence", claudeSectionEnd); err != nil {
		return fmt.Errorf("writing CLAUDE.md: %w", err)
	}
	fmt.Printf("  • %s\n", claudePath)

	// 2. ~/.claude/settings.json — SessionStart hook (skip when --project / --dir scoped).
	if installProjectScoped {
		return nil
	}
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		return fmt.Errorf("creating ~/.claude: %w", err)
	}
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := patchClaudeSettings(settingsPath); err != nil {
		return fmt.Errorf("patching ~/.claude/settings.json: %w", err)
	}
	fmt.Printf("  • %s  (SessionStart hook)\n", settingsPath)
	return nil
}

// removeGleannClaudeHooks drops every gleann-owned hook command from the
// PreToolUse and SessionStart lists. Entries that still hold foreign hooks
// are kept; entries left empty are dropped, and so is an emptied event.
// It returns one description per removed hook command.
func removeGleannClaudeHooks(hooks map[string]interface{}) []string {
	var removed []string
	for _, event := range claudeHookEvents {
		entries, ok := hooks[event].([]interface{})
		if !ok {
			continue
		}
		var kept []interface{}
		for _, e := range entries {
			m, ok := e.(map[string]interface{})
			if !ok {
				kept = append(kept, e)
				continue
			}
			inner, ok := m["hooks"].([]interface{})
			if !ok {
				kept = append(kept, e)
				continue
			}
			var keptInner []interface{}
			for _, h := range inner {
				if hm, ok := h.(map[string]interface{}); ok {
					if cmd, _ := hm["command"].(string); isGleannHookCommand(cmd) {
						removed = append(removed, fmt.Sprintf("%s: %s", event, shortHookCommand(cmd)))
						continue
					}
				}
				keptInner = append(keptInner, h)
			}
			if len(keptInner) == len(inner) {
				kept = append(kept, e)
			} else if len(keptInner) > 0 {
				m["hooks"] = keptInner
				kept = append(kept, m)
			}
		}
		if len(kept) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = kept
		}
	}
	return removed
}

func patchClaudeSettings(path string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}

	var settings map[string]interface{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("invalid JSON in %s: %w", path, err)
		}
	} else {
		settings = make(map[string]interface{})
	}
	if settings == nil {
		settings = make(map[string]interface{})
	}

	hooks, _ := settings["hooks"].(map[string]interface{})
	if hooks == nil {
		hooks = make(map[string]interface{})
	}

	// Already exactly right: one current SessionStart hook, nothing legacy.
	if claudeHookCurrent(hooks) {
		fmt.Printf("  (gleann hook already in %s)\n", path)
		return nil
	}

	for _, r := range removeGleannClaudeHooks(hooks) {
		fmt.Printf("  - removed gleann hook (%s)\n", r)
	}
	sessionStart, _ := hooks["SessionStart"].([]interface{})
	hooks["SessionStart"] = append(sessionStart, map[string]interface{}{
		"hooks": []interface{}{
			map[string]interface{}{
				"type":    "command",
				"command": claudeHookScript,
				"timeout": claudeHookTimeoutSeconds,
			},
		},
	})
	settings["hooks"] = hooks

	out, err := marshalKeepingOrder(data, settings)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o600)
}

// claudeHookCurrent reports whether hooks already hold exactly one gleann
// hook: the current SessionStart one, with its timeout, and nothing else of
// gleann's in either event.
func claudeHookCurrent(hooks map[string]interface{}) bool {
	n, ok := 0, false
	for _, event := range claudeHookEvents {
		entries, _ := hooks[event].([]interface{})
		for _, e := range entries {
			m, _ := e.(map[string]interface{})
			inner, _ := m["hooks"].([]interface{})
			for _, h := range inner {
				hm, _ := h.(map[string]interface{})
				if cmd, _ := hm["command"].(string); isGleannHookCommand(cmd) {
					n++
					t, _ := hm["timeout"].(float64)
					ok = event == "SessionStart" && cmd == claudeHookScript && t == claudeHookTimeoutSeconds
				}
			}
		}
	}
	return n == 1 && ok
}

func uninstallClaude(dir, home string) error {
	return uninstallClaudeAt(filepath.Join(dir, "CLAUDE.md"), home)
}

func uninstallClaudeUser(home string) error {
	return uninstallClaudeAt(filepath.Join(home, ".claude", "CLAUDE.md"), home)
}

func uninstallClaudeAt(claudePath, home string) error {
	if err := removeMarkedSection(claudePath, "<!-- gleann: Code Intelligence", claudeSectionEnd); err != nil {
		return err
	}
	// Remove every gleann hook from ~/.claude/settings.json (skip when --project / --dir scoped).
	if !installProjectScoped {
		settingsPath := filepath.Join(home, ".claude", "settings.json")
		if sym, target, _ := isSymlink(settingsPath); sym && !followSymlinkFlag {
			fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", settingsPath, target)
		} else if data, err := os.ReadFile(settingsPath); err == nil {
			var settings map[string]interface{}
			if json.Unmarshal(data, &settings) == nil && settings != nil {
				if hooks, ok := settings["hooks"].(map[string]interface{}); ok {
					removed := removeGleannClaudeHooks(hooks)
					for _, r := range removed {
						fmt.Printf("  - removed gleann hook (%s)\n", r)
					}
					if len(removed) > 0 {
						settings["hooks"] = hooks
						if out, err := marshalKeepingOrder(data, settings); err == nil {
							_ = os.WriteFile(settingsPath, append(out, '\n'), 0o600)
						}
					}
				}
			}
		}
	}
	return nil
}
