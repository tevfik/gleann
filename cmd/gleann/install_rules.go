package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func getCursorRulesContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	return strings.ReplaceAll(cursorRulesContent, "<name>", idx)
}

// ─── Cursor ───────────────────────────────────────────────────────────────────

const cursorRulesContent = `---
alwaysApply: true
---
# gleann: Code Intelligence

This project uses gleann for AI-powered codebase navigation.

## Before exploring source files

1. Get the repo overview: ` + "`gleann graph map --index <name>`" + ` (compact, to stdout).
   If a GRAPH_REPORT.md exists you may read it (` + "`gleann graph report --index <name>`" + ` writes one).

2. Key commands:
   - ` + "`gleann graph explain <fqn> --index <name>`" + ` — callers, callees, blast radius (fully qualified name)
   - ` + "`gleann graph callers <fqn> --index <name>`" + ` / ` + "`gleann graph deps <fqn> --index <name>`" + `
   - ` + "`gleann graph query <pattern> --index <name>`" + ` — find FQNs matching a pattern, then the BFS neighbourhood of the first match
   - ` + "`gleann index sync <name>`" + ` — run after editing code
   - ` + "`gleann graph path <from> <to> --index <name>`" + ` — dependency path
   - ` + "`gleann search <name> <query>`" + ` — semantic search
   - ` + "`gleann ask <name> <question>`" + ` — RAG-powered Q&A

## MCP integration

Add to ` + "`.cursor/mcp.json`" + `:
` + "```json" + `
{
  "mcpServers": {
    "gleann": { "type": "stdio", "command": "gleann", "args": ["mcp"] }
  }
}
` + "```" + `
`

func installCursor(dir, home string) error {
	rulesDir := filepath.Join(dir, ".cursor", "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		return fmt.Errorf("creating .cursor/rules: %w", err)
	}
	rulesPath := filepath.Join(rulesDir, "gleann.mdc")
	content := getCursorRulesContent(getActiveInstallIndex(dir))
	if err := os.WriteFile(rulesPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("writing rules file: %w", err)
	}
	fmt.Printf("  • %s  (alwaysApply: true)\n", rulesPath)

	// Write .cursor/mcp.json with correct Cursor MCP format.
	mcpPath := filepath.Join(dir, ".cursor", "mcp.json")
	cursorMCP := `{
  "mcpServers": {
    "gleann": {
      "command": "gleann",
      "args": ["mcp"]
    }
  }
}
`
	if err := writeJSONIfAbsent(mcpPath, cursorMCP); err != nil {
		return fmt.Errorf("writing mcp.json: %w", err)
	}
	fmt.Printf("  • %s\n", mcpPath)
	return nil
}

func uninstallCursor(dir, home string) error {
	_ = os.Remove(filepath.Join(dir, ".cursor", "rules", "gleann.mdc"))
	removeMCPServerFromJSON(filepath.Join(dir, ".cursor", "mcp.json"), "mcpServers", "gleann")
	return nil
}

// ─── Windsurf ─────────────────────────────────────────────────────────────────

func installWindsurf(dir, home string) error {
	rulesDir := filepath.Join(dir, ".windsurf", "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		return fmt.Errorf("creating .windsurf/rules: %w", err)
	}
	rulesPath := filepath.Join(rulesDir, "gleann.md")
	content := getCursorRulesContent(getActiveInstallIndex(dir))
	if err := os.WriteFile(rulesPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("writing rules: %w", err)
	}
	fmt.Printf("  • %s\n", rulesPath)
	return nil
}

func uninstallWindsurf(dir, home string) error {
	if err := os.Remove(filepath.Join(dir, ".windsurf", "rules", "gleann.md")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ─── Kiro ─────────────────────────────────────────────────────────────────────

func installKiro(dir, home string) error {
	rulesDir := filepath.Join(dir, ".kiro", "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		return fmt.Errorf("creating .kiro/rules: %w", err)
	}
	rulesPath := filepath.Join(rulesDir, "gleann.md")
	content := getCursorRulesContent(getActiveInstallIndex(dir))
	if err := os.WriteFile(rulesPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("writing rules: %w", err)
	}
	fmt.Printf("  • %s\n", rulesPath)
	return nil
}

func uninstallKiro(dir, home string) error {
	if err := os.Remove(filepath.Join(dir, ".kiro", "rules", "gleann.md")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
