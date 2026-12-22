package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

func openCodeSkillPath(dir string) string {
	return filepath.Join(dir, ".opencode", "skills", "gleann-code-intelligence", "SKILL.md")
}

func openCodeAgentPath(dir string) string {
	return filepath.Join(dir, ".opencode", "agents", "gleann-explorer.md")
}

func hasIndexableSourceFiles(dir string) bool {
	found := false
	visited := 0
	const maxEntries = 2000
	skipDirs := map[string]bool{
		".git": true, ".opencode": true, "node_modules": true,
		"vendor": true, "dist": true, "build": true,
		"target": true, ".venv": true, "__pycache__": true,
	}
	skipFiles := map[string]bool{
		"agents.md": true, "opencode.json": true, "claude.md": true, "gemini.md": true,
	}
	exts := map[string]bool{
		".go": true, ".py": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
		".rs": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true,
		".java": true, ".kt": true, ".rb": true, ".php": true, ".cs": true, ".swift": true,
		".scala": true, ".sql": true, ".sh": true, ".md": true, ".txt": true,
		".yaml": true, ".yml": true, ".toml": true,
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		visited++
		if visited > maxEntries {
			return fs.SkipAll
		}
		if d.IsDir() {
			if path != dir && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if skipFiles[strings.ToLower(d.Name())] {
			return nil
		}
		if exts[strings.ToLower(filepath.Ext(d.Name()))] {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func sanitizeInstallIndexName(dir string) string {
	base := strings.ToLower(filepath.Base(dir))
	var b strings.Builder
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.':
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "-_")
	if name == "" {
		return "project"
	}
	return name
}

func bootstrapOpenCodeIndex(dir string) (string, error) {
	name := sanitizeInstallIndexName(dir)
	if err := gleann.ValidateName(name); err != nil {
		return "", err
	}
	cfg := getConfig(nil)
	applySavedConfig(&cfg, nil)
	if err := os.MkdirAll(cfg.IndexDir, 0o755); err != nil {
		return "", err
	}
	opts := indexing.BuildOptions{
		Options: indexing.Options{
			Config:    cfg,
			Mode:      indexing.ModeCode,
			NoPlugins: true,
			Stdout:    io.Discard,
			Stderr:    io.Discard,
			Progress:  embedProgress(string(gleann.SurfaceNone), name),
		},
		Name:        name,
		DocsDir:     dir,
		InstantOnly: true,
		Graph:       true,
	}
	if _, err := indexing.Build(context.Background(), opts); err != nil {
		return "", err
	}
	return name, nil
}

func writeOpenCodeFile(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if sym, target, _ := isSymlink(path); sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	return os.WriteFile(path, content, 0o644)
}

func removeOpenCodeFileAndEmptyParent(path string) {
	if sym, target, _ := isSymlink(path); sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return
	}
	_ = os.Remove(path)
	_ = os.Remove(filepath.Dir(path))
}

func installOpenCode(dir, home string) error {
	activeIdx := getActiveInstallIndex(dir)
	if activeIdx == "" && !noIndexFlag && hasIndexableSourceFiles(dir) {
		if what := broadDocsTarget(dir); what != "" {
			fmt.Printf("  • Skipped auto-indexing %s (%s); run 'gleann install --platform opencode' inside a project directory to auto-index\n", dir, what)
		} else if name, err := bootstrapOpenCodeIndex(dir); err == nil {
			activeIdx = name
			fmt.Printf("  • Built instant code + AST graph index %q (BM25 + graph, zero embedder required)\n", name)
			fmt.Printf("    Tip: upgrade to hybrid semantic vectors anytime with: gleann setup && gleann index repair %s\n", name)
		} else {
			fmt.Printf("  ⚠ Could not auto-build instant index: %v\n", err)
		}
	}

	// 1. AGENTS.md (compact routing card; full reference lives in SKILL.md)
	agentsPath := filepath.Join(dir, "AGENTS.md")
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, getOpenCodeAgentsMDContent(activeIdx)); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)

	// 2. .opencode/plugins/gleann.js — auto-loaded by OpenCode V2 at startup.
	pluginPath := filepath.Join(dir, ".opencode", "plugins", "gleann.js")
	if err := os.MkdirAll(filepath.Dir(pluginPath), 0o755); err != nil {
		return fmt.Errorf("creating plugin dir: %w", err)
	}
	if err := writeOpenCodeFile(pluginPath, []byte(openCodePlugin)); err != nil {
		return fmt.Errorf("writing plugin: %w", err)
	}
	fmt.Printf("  • %s  (auto-loaded, OpenCode V2 context/compaction/auto-sync hooks)\n", pluginPath)

	// 3. .opencode/skills/gleann-code-intelligence/SKILL.md — auto-discovered by OpenCode V2.
	skillPath := openCodeSkillPath(dir)
	if err := writeOpenCodeFile(skillPath, []byte(getOpenCodeSkillMDContent(activeIdx))); err != nil {
		return fmt.Errorf("writing SKILL.md: %w", err)
	}
	fmt.Printf("  • %s  (auto-discovered OpenCode V2 MCP-first skill)\n", skillPath)

	// 4. .opencode/agents/gleann-explorer.md — read-only subagent for exploration & impact analysis.
	agentPath := openCodeAgentPath(dir)
	if err := writeOpenCodeFile(agentPath, []byte(getOpenCodeExplorerAgentContent(activeIdx))); err != nil {
		return fmt.Errorf("writing gleann-explorer agent: %w", err)
	}
	fmt.Printf("  • %s  (auto-discovered read-only OpenCode V2 subagent)\n", agentPath)

	// 5. opencode.json — MCP server config (local stdio or remote --mcp-url).
	ocConfigPath := filepath.Join(dir, "opencode.json")
	if err := patchOpenCodeJSONWithMode(ocConfigPath, true); err != nil {
		return fmt.Errorf("patching opencode.json: %w", err)
	}
	fmt.Printf("  • %s  (mcp.servers.gleann registered)\n", ocConfigPath)

	// 6. Global ~/.config/opencode/ — skip when invoked with --project / --dir so
	// project-scoped installs never mutate global user configuration.
	if !installProjectScoped {
		globalConfigDir := filepath.Join(home, ".config", "opencode")
		_ = os.MkdirAll(globalConfigDir, 0o755)
		globalConfigPath := filepath.Join(globalConfigDir, "opencode.json")
		if err := patchOpenCodeJSONWithMode(globalConfigPath, false); err == nil {
			fmt.Printf("  • %s  (mcp.servers.gleann registered globally)\n", globalConfigPath)
		}
		globalAgentsPath := filepath.Join(globalConfigDir, "AGENTS.md")
		if err := upsertAgentsSection(os.Stdout, os.Stdout, globalAgentsPath, getOpenCodeAgentsMDContent("")); err == nil {
			fmt.Printf("  • %s  (global instructions for OpenCode agents)\n", globalAgentsPath)
		}
		_ = writeOpenCodeFile(filepath.Join(globalConfigDir, "plugins", "gleann.js"), []byte(openCodePlugin))
		_ = writeOpenCodeFile(filepath.Join(globalConfigDir, "skills", "gleann-code-intelligence", "SKILL.md"), []byte(getOpenCodeSkillMDContent("")))
		_ = writeOpenCodeFile(filepath.Join(globalConfigDir, "agents", "gleann-explorer.md"), []byte(getOpenCodeExplorerAgentContent("")))
	}

	if activeIdx == "" {
		base := strings.ToLower(filepath.Base(dir))
		if base == "" || base == "." || base == "/" {
			base = "my-project"
		}
		fmt.Printf("  Tip: build a gleann index so OpenCode can query this repository: gleann index build %s --docs . --graph\n", base)
	}

	return nil
}

func uninstallOpenCode(dir, home string) error {
	// Remove plugin file, skill file, and explorer subagent.
	removeOpenCodeFileAndEmptyParent(filepath.Join(dir, ".opencode", "plugins", "gleann.js"))
	removeOpenCodeFileAndEmptyParent(openCodeSkillPath(dir))
	removeOpenCodeFileAndEmptyParent(openCodeAgentPath(dir))

	// Deregister mcp.servers.gleann (and legacy mcp.gleann) from project opencode.json.
	removeOpenCodeMCPEntry(filepath.Join(dir, "opencode.json"))

	// Remove global OpenCode entries when uninstalling user+project scope.
	if !installProjectScoped && home != "" {
		globalConfigDir := filepath.Join(home, ".config", "opencode")
		removeOpenCodeMCPEntry(filepath.Join(globalConfigDir, "opencode.json"))
		_ = removeAgentsSection(filepath.Join(globalConfigDir, "AGENTS.md"))
		removeOpenCodeFileAndEmptyParent(filepath.Join(globalConfigDir, "plugins", "gleann.js"))
		removeOpenCodeFileAndEmptyParent(filepath.Join(globalConfigDir, "skills", "gleann-code-intelligence", "SKILL.md"))
		removeOpenCodeFileAndEmptyParent(filepath.Join(globalConfigDir, "agents", "gleann-explorer.md"))
	}

	// Remove AGENTS.md section.
	agentsPath := filepath.Join(dir, "AGENTS.md")
	return removeAgentsSection(agentsPath)
}
