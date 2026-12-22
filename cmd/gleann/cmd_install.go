package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Platform represents a supported AI coding platform.
type Platform struct {
	Name        string
	Description string
	// Detect returns true when this platform is present in dir or the user home.
	Detect func(dir, home string) bool
	// Install writes integration files into dir.
	Install func(dir, home string) error
	// Uninstall removes integration files from dir.
	Uninstall func(dir, home string) error
	// InstallUser / UninstallUser are optional. Platforms with a user-level
	// instructions file (~/.claude/CLAUDE.md, ~/.gemini/GEMINI.md) use them
	// by default; --project or an explicit --dir selects Install/Uninstall.
	InstallUser   func(home string) error
	UninstallUser func(home string) error
}

var platforms = []Platform{
	{
		Name:        "agents",
		Description: "Universal AGENTS.md instructions for AI coding agents",
		Detect: func(dir, home string) bool {
			return false // on-demand or explicit target
		},
		Install: func(dir, home string) error {
			agentsPath := filepath.Join(dir, "AGENTS.md")
			content := getAgentsMDContent(getActiveInstallIndex(dir))
			if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
				return err
			}
			fmt.Printf("  • %s\n", agentsPath)
			return nil
		},
		Uninstall: func(dir, home string) error {
			return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
		},
	},
	{
		Name:        "opencode",
		Description: "OpenCode V2 (compaction plugin + skill + MCP config)",
		Detect: func(dir, home string) bool {
			if _, err := os.Stat(filepath.Join(dir, ".opencode")); err == nil {
				return true
			}
			if _, err := os.Stat(filepath.Join(dir, "opencode.json")); err == nil {
				return true
			}
			if _, err := os.Stat(filepath.Join(home, ".config", "opencode")); err == nil {
				return true
			}
			_, err := os.Stat(filepath.Join(home, ".opencode"))
			return err == nil
		},
		Install:   installOpenCode,
		Uninstall: uninstallOpenCode,
	},
	{
		Name:        "claude",
		Description: "Claude Code (CLAUDE.md + SessionStart hook in ~/.claude/settings.json)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(home, ".claude"))
			if err == nil {
				return true
			}
			_, err = os.Stat(filepath.Join(dir, "CLAUDE.md"))
			return err == nil
		},
		Install:       installClaude,
		Uninstall:     uninstallClaude,
		InstallUser:   installClaudeUser,
		UninstallUser: uninstallClaudeUser,
	},
	{
		Name:        "cursor",
		Description: "Cursor IDE (.cursor/rules/gleann.mdc + MCP config)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".cursor"))
			return err == nil
		},
		Install:   installCursor,
		Uninstall: uninstallCursor,
	},
	{
		Name:        "codex",
		Description: "OpenAI Codex CLI (AGENTS.md + .codex/hooks.json)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".codex"))
			return err == nil
		},
		Install:   installCodex,
		Uninstall: uninstallCodex,
	},
	{
		Name:        "gemini",
		Description: "Gemini CLI (GEMINI.md + .gemini/settings.json hook)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".gemini"))
			if err == nil {
				return true
			}
			_, err = os.Stat(filepath.Join(home, ".gemini"))
			return err == nil
		},
		Install:       installGemini,
		Uninstall:     uninstallGemini,
		InstallUser:   installGeminiUser,
		UninstallUser: uninstallGeminiUser,
	},
	{
		Name:        "claw",
		Description: "OpenClaw (~/.openclaw/skills/gleann/SKILL.md + AGENTS.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(home, ".openclaw"))
			return err == nil
		},
		Install:   installClaw,
		Uninstall: uninstallClaw,
	},
	{
		Name:        "aider",
		Description: "Aider (AGENTS.md + .aider.conf.yml hint)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".aider.conf.yml"))
			if err == nil {
				return true
			}
			_, err = os.Stat(filepath.Join(dir, ".aider"))
			return err == nil
		},
		Install:   installAider,
		Uninstall: uninstallAider,
	},
	{
		Name:        "copilot",
		Description: "GitHub Copilot CLI (~/.copilot/skills/gleann/SKILL.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(home, ".copilot"))
			return err == nil
		},
		Install:   installCopilot,
		Uninstall: uninstallCopilot,
	},
	{
		Name:        "windsurf",
		Description: "Windsurf IDE (.windsurf/rules/gleann.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".windsurf"))
			return err == nil
		},
		Install:   installWindsurf,
		Uninstall: uninstallWindsurf,
	},
	{
		Name:        "cline",
		Description: "Cline / Roo Code (.clinerules + MCP config)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".clinerules"))
			if err == nil {
				return true
			}
			_, err = os.Stat(filepath.Join(dir, ".cline"))
			return err == nil
		},
		Install:   installCline,
		Uninstall: uninstallCline,
	},
	{
		Name:        "amp",
		Description: "Amp (AGENTS.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".amp"))
			return err == nil
		},
		Install:   installAmp,
		Uninstall: uninstallAmp,
	},
	{
		Name:        "kiro",
		Description: "Kiro IDE (.kiro/rules/gleann.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".kiro"))
			return err == nil
		},
		Install:   installKiro,
		Uninstall: uninstallKiro,
	},
	{
		Name:        "amazonq",
		Description: "Amazon Q Developer (AGENTS.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".amazonq"))
			if err == nil {
				return true
			}
			_, err = os.Stat(filepath.Join(home, ".amazonq"))
			return err == nil
		},
		Install:   installAmazonQ,
		Uninstall: uninstallAmazonQ,
	},
	{
		Name:        "continue",
		Description: "Continue (AGENTS.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".continue"))
			if err == nil {
				return true
			}
			_, err = os.Stat(filepath.Join(home, ".continue"))
			return err == nil
		},
		Install:   installContinue,
		Uninstall: uninstallContinue,
	},
	{
		Name:        "zed",
		Description: "Zed IDE (~/.config/zed/settings.json MCP)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(home, ".config", "zed"))
			return err == nil
		},
		Install:   installZed,
		Uninstall: uninstallZed,
	},
	{
		Name:        "neovim",
		Description: "Neovim (AGENTS.md + MCP via avante/codecompanion)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(home, ".config", "nvim"))
			return err == nil
		},
		Install:   installNeovim,
		Uninstall: uninstallNeovim,
	},
	{
		Name:        "jetbrains",
		Description: "JetBrains IDEs (AGENTS.md + .junie/guidelines.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".idea"))
			return err == nil
		},
		Install:   installJetBrains,
		Uninstall: uninstallJetBrains,
	},
}

var installProjectScoped bool

func platformByName(name string) *Platform {
	for i := range platforms {
		if platforms[i].Name == name {
			return &platforms[i]
		}
	}
	return nil
}

// cmdInstall implements `gleann install [--platform <name>] [--dir <path>] [uninstall] [--list]`
func cmdInstall(args []string) {
	rejectUnknownFlags("install", args, installFlags)
	if wantsHelpIn(args, installFlags) {
		printInstallUsage()
		return
	}

	// Binary installation directly from CLI
	if hasFlag(args, "--user") || hasFlag(args, "--system") || (len(args) > 0 && (args[0] == "binary" || args[0] == "user" || args[0] == "system")) {
		installPath := "~/.local/bin"
		if hasFlag(args, "--system") || (len(args) > 0 && args[0] == "system") {
			installPath = "/usr/local/bin"
		}
		tui.RunInstall(&tui.OnboardResult{
			InstallPath:        installPath,
			InstallCompletions: true,
			MCPEnabled:         true,
		})
		return
	}

	dirFlag := getFlag(args, "--dir")
	indexFlag := getFlag(args, "--index")
	mcpURLFlag = strings.TrimSpace(getFlag(args, "--mcp-url"))
	defer func() { mcpURLFlag = "" }()
	followSymlinkFlag = hasFlag(args, "--follow-symlink")
	defer func() { followSymlinkFlag = false }()
	noIndexFlag = hasFlag(args, "--no-index")
	defer func() { noIndexFlag = false }()
	installProjectScoped = hasFlag(args, "--project") || hasFlag(args, "--dir")
	defer func() { installProjectScoped = false }()

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: cannot determine home directory: %v\n", err)
		exitFunc(1)
	}

	targetDir, err := resolveTargetDirectory(dirFlag, indexFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: cannot determine target directory: %v\n", err)
		exitFunc(1)
	}
	dir := targetDir

	resolvedIndex := resolveIndexNameForDir(dir, indexFlag)
	activeInstallIndex = resolvedIndex
	defer func() { activeInstallIndex = "" }()

	// gleann install --list
	if hasFlag(args, "--list") {
		fmt.Println("Supported platforms:")
		for _, p := range platforms {
			detected := ""
			if p.Detect(dir, home) {
				detected = "  ✓ detected"
			}
			fmt.Printf("  %-12s  %s%s\n", p.Name, p.Description, detected)
		}
		return
	}

	// Determine subcommand (install / uninstall), skipping flag values so
	// `--dir uninstall` does not trigger uninstall mode.
	uninstalling := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--dir" || a == "--platform" || a == "--index" || a == "--mcp-url" {
			i++
			continue
		}
		if a == "uninstall" {
			uninstalling = true
			break
		}
	}

	platformName := getFlag(args, "--platform")
	if platformName == "" {
		// `gleann install claude` is shorthand for `--platform claude`.
		platformName = positionalPlatform(args)
	}

	// User-level platforms (claude, gemini) install globally unless the
	// caller asks for a project (--project) or names a directory (--dir).
	projectScope := hasFlag(args, "--project") || hasFlag(args, "--dir")

	// Auto-detect if no platform specified.
	var targets []*Platform
	if platformName != "" {
		p := platformByName(platformName)
		if p == nil {
			fmt.Fprintf(os.Stderr, "error: unknown platform %q\n", platformName)
			fmt.Fprintln(os.Stderr, "Run `gleann install --list` to see supported platforms.")
			exitFunc(1)
		}
		targets = []*Platform{p}
	} else {
		for i := range platforms {
			if platforms[i].Detect(dir, home) {
				targets = append(targets, &platforms[i])
			}
		}
		if len(targets) == 0 {
			fmt.Println("No supported AI platform detected in this directory.")
			fmt.Println("Specify one with: gleann install --platform <name>")
			fmt.Println("Run `gleann install --list` to see all supported platforms.")
			return
		}
	}

	if !uninstalling {
		if resolvedIndex != "" {
			fmt.Printf("Target directory: %s (index: %q)\n", dir, resolvedIndex)
		} else {
			fmt.Printf("Target directory: %s\n", dir)
			if dirFlag == "" && indexFlag == "" {
				fmt.Printf("ℹ️  No index found matching %s (using <name> placeholder). You can build an index with: gleann index build <name> --docs %s\n", dir, dir)
			}
		}
	} else {
		fmt.Printf("Target directory: %s\n", dir)
	}

	var failed int
	for _, p := range targets {
		if uninstalling {
			fmt.Printf("🗑️  Uninstalling gleann from %s...\n", p.Name)
			var err error
			if p.UninstallUser != nil && !projectScope {
				err = p.UninstallUser(home)
			} else {
				err = p.Uninstall(dir, home)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "  error: %v\n", err)
				failed++
			} else {
				fmt.Printf("  ✓ Done\n")
			}
		} else {
			fmt.Printf("🔧 Installing gleann for %s...\n", p.Name)
			var err error
			if p.InstallUser != nil && !projectScope {
				err = p.InstallUser(home)
			} else {
				err = p.Install(dir, home)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "  error: %v\n", err)
				failed++
			} else {
				fmt.Printf("  ✓ Done\n")
			}
		}
	}
	if failed > 0 {
		exitFunc(1)
	}
}

// positionalPlatform returns the first bare argument that names a platform,
// skipping flag values such as `--dir <path>`.
func positionalPlatform(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--dir" || a == "--platform" || a == "--index" || a == "--mcp-url" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		if platformByName(a) != nil {
			return a
		}
	}
	return ""
}

func printInstallUsage() {
	fmt.Print(`Usage: gleann install [flags] [uninstall]

Install gleann binary & completions, or configure integration for AI coding platforms.

Binary Installation:
  gleann install --user            Install binary to ~/.local/bin + completions
  gleann install --system          Install binary to /usr/local/bin (requires sudo)

AI Platform Integration:
  gleann install                   Auto-detect & install all present platforms
  gleann install --platform <name> Install for a specific platform
  gleann install <name>            Same as --platform <name>
  gleann install uninstall         Remove platform integration files
  gleann install --list            List supported platforms and auto-detection status

Flags:
  --user              Install binary to ~/.local/bin (user-only)
  --system            Install binary to /usr/local/bin (system-wide)
  --platform <name>   Target a specific AI platform (default: auto-detect)
  --index <name>      Target a specific gleann index name
  --dir <path>        Target directory for platform integration (default: git root or cwd)
  --project           Write claude/gemini files into the project (cwd or --dir)
                      instead of ~/.claude and ~/.gemini
  --follow-symlink    Allow modifying files that are symlinks
  --no-index          Skip automatic instant code/graph index bootstrap on opencode install
  --mcp-url <url>     Register a shared HTTP /mcp endpoint (type: remote) for OpenCode instead of spawning stdio processes
  --list              List supported platforms

Supported platforms:
`)
	for _, p := range platforms {
		fmt.Printf("  %-12s  %s\n", p.Name, p.Description)
	}
}

var (
	followSymlinkFlag  bool
	noIndexFlag        bool
	mcpURLFlag         string
	activeInstallIndex string
)

func isSymlink(path string) (bool, string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return true, target, err
	}
	return false, "", nil
}

func getGitToplevel() (string, error) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	top := strings.TrimSpace(string(out))
	if top == "" {
		return "", fmt.Errorf("empty git toplevel")
	}
	return top, nil
}

func resolveTargetDirectory(explicitDir, explicitIndex string) (string, error) {
	if explicitDir != "" {
		return filepath.Abs(explicitDir)
	}

	if explicitIndex != "" {
		cfg := getConfig(nil)
		applySavedConfig(&cfg, nil)
		if meta, err := gleann.GetIndexMeta(cfg.IndexDir, explicitIndex); err == nil && meta.SourceDir != "" {
			if _, statErr := os.Stat(meta.SourceDir); statErr == nil {
				return filepath.Abs(meta.SourceDir)
			}
		}
	}

	if gitTop, err := getGitToplevel(); err == nil && gitTop != "" {
		return filepath.Abs(gitTop)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Abs(cwd)
}

func resolveIndexNameForDir(dir, explicitIndex string) string {
	if explicitIndex != "" {
		return explicitIndex
	}
	if envIdx := os.Getenv("GLEANN_INDEX"); envIdx != "" {
		return envIdx
	}

	cfg := getConfig(nil)
	applySavedConfig(&cfg, nil)
	indexes, err := gleann.ListIndexes(cfg.IndexDir)
	if err != nil || len(indexes) == 0 {
		return ""
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}
	absDir = filepath.Clean(absDir)
	if realDir, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = filepath.Clean(realDir)
	}

	// 1. Exact SourceDir match (require absolute SourceDir to prevent relative '.' matching process cwd)
	for _, idx := range indexes {
		src := strings.TrimSpace(idx.SourceDir)
		if src == "" || !filepath.IsAbs(src) {
			continue
		}
		cleanSrc := filepath.Clean(src)
		if realSrc, err := filepath.EvalSymlinks(cleanSrc); err == nil {
			cleanSrc = filepath.Clean(realSrc)
		}
		if cleanSrc == absDir {
			return idx.Name
		}
	}

	// 2. Directory contains or is contained in SourceDir (require absolute SourceDir)
	for _, idx := range indexes {
		src := strings.TrimSpace(idx.SourceDir)
		if src == "" || !filepath.IsAbs(src) {
			continue
		}
		cleanSrc := filepath.Clean(src)
		if realSrc, err := filepath.EvalSymlinks(cleanSrc); err == nil {
			cleanSrc = filepath.Clean(realSrc)
		}
		rel, err1 := filepath.Rel(cleanSrc, absDir)
		if err1 == nil && !strings.HasPrefix(rel, "..") {
			return idx.Name
		}
		rel2, err2 := filepath.Rel(absDir, cleanSrc)
		if err2 == nil && !strings.HasPrefix(rel2, "..") {
			return idx.Name
		}
	}

	// 3. Name matches base directory
	dirBase := strings.ToLower(filepath.Base(absDir))
	for _, idx := range indexes {
		if strings.EqualFold(idx.Name, dirBase) {
			return idx.Name
		}
	}

	return ""
}

func getActiveInstallIndex(dir string) string {
	if activeInstallIndex != "" {
		return activeInstallIndex
	}
	return resolveIndexNameForDir(dir, "")
}

func getClaudeMDSection(indexName string) string {
	return buildClaudeMDSection(indexName)
}

func getGeminiMDSection(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	return strings.ReplaceAll(geminiMDSection, "<name>", idx)
}

func getCursorRulesContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	return strings.ReplaceAll(cursorRulesContent, "<name>", idx)
}

func getSkillMDContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	res := strings.ReplaceAll(skillMDContent, "@@MEMORY_TOOLS@@\n", mcpMemoryToolLines())
	res = strings.ReplaceAll(res, "@@MCP_TOOLS@@", mcpToolList()+"\n\n"+mcpFullProfileNote)
	res = strings.ReplaceAll(res, "<name>", idx)
	res = strings.ReplaceAll(res, "<index>", idx)
	res = strings.ReplaceAll(res, "<index-name>", idx)
	return res
}

// ─── Shared content helpers ───────────────────────────────────────────────────

var agentsMDSection = getAgentsMDContent("")

const skillMDContent = `# gleann: Code Intelligence, Search & Memory

## When to use
Always call ` + "`memory_context`" + ` (MCP) or ` + "`gleann memory list`" + ` at session start to recall
persistent facts about this codebase.  Use gleann graph tools before exploring source code.

## Session start checklist
1. ` + "`memory_context`" + ` — load compiled memory window (all tiers)
2. ` + "`gleann graph map --index <name>`" + ` — compact repo map (or read ` + "`GRAPH_REPORT.md`" + ` if one exists)
3. ` + "`gleann index list`" + ` — check available indexes

## Long-term memory

### Tiers
| Tier | Lifetime | Use for |
|------|----------|---------|
| **short** | session | current task, transient notes |
| **medium** | days/sprints | active decisions, sprint goals |
| **long** | permanent | architecture, conventions, team |

### MCP tools
` + "```" + `
@@MEMORY_TOOLS@@
` + "```" + `

### CLI equivalents
` + "```bash" + `
gleann memory remember "fact"               # store in long-term (default)
gleann memory remember "fact" --tag "arch"  # with tag
gleann memory add short "current task: ..."
gleann memory add medium "sprint goal: ..."
gleann memory search "architecture"
gleann memory list --tier long
gleann memory forget "outdated fact"
gleann memory stats
` + "```" + `

### Rotation & housekeeping
` + "```bash" + `
gleann memory summarize --last            # compress last conversation → memory
gleann memory summarize --last --extract  # also extract individual facts
gleann memory prune --age 90d             # remove entries older than 90 days
gleann memory clear --tier short          # wipe session-tier blocks
` + "```" + `

Enable background sleep-time consolidation (Letta-inspired):
` + "```bash" + `
export GLEANN_SLEEPTIME_ENABLED=1
export GLEANN_SLEEPTIME_INTERVAL=30m   # default
gleann serve                           # engine runs in background
` + "```" + `

## Knowledge graph

### Search
` + "```bash" + `
gleann search <index> "query string"              # semantic search
gleann search idx1,idx2 "query"                   # multi-index (comma-separated)
gleann search --all "query"                       # across all indexes
gleann search <index> "query" --rerank            # + cross-encoder reranking
gleann ask    <index> "natural language Q"        # RAG-powered Q&A
gleann index watch <name> --docs ./src/           # auto-sync on file changes
` + "```" + `

### Graph traversal
` + "```bash" + `
gleann graph map      --index <name>                 # compact repo map (stdout)
gleann graph explain  <fqn> --index <name>           # callers, callees, blast radius
gleann graph callers  <fqn> --index <name>           # who calls it
gleann graph deps     <fqn> --index <name>           # what it calls
gleann graph query    <pattern> --index <name>       # find FQNs by pattern, then BFS neighbourhood of the first match
gleann graph path     <from> <to> --index <name>     # shortest dependency path
gleann graph report   --index <name> [--output <path>] # Markdown report (read GRAPH_REPORT.md if one exists)
gleann graph viz      --index <name>                 # interactive HTML graph
` + "```" + `

### OpenAI-compatible proxy
` + "```python" + `
# gleann serve → exposes /v1/chat/completions
from openai import OpenAI
client = OpenAI(base_url="http://localhost:8080/v1", api_key=os.environ["GLEANN_API_TOKEN"])  # gleann token create x
r = client.chat.completions.create(
    model="gleann/<index-name>",
    messages=[{"role": "user", "content": "How does auth work?"}]
)
` + "```" + `

### A2A (Agent-to-Agent) HTTP API
` + "```bash" + `
# gleann serve also exposes the Google A2A protocol
curl -X POST http://localhost:8080/a2a/v1/message:send \
  -H 'Content-Type: application/json' \
  -d '{"message":{"role":"user","parts":[{"text":"explain validateToken"}]}}'
` + "```" + `

### MCP tools (default profile)
@@MCP_TOOLS@@

`

// appendOrCreateFile appends content to a file, creating it if absent.
// It avoids duplicate sections by checking for the sentinel. Status lines
// (including the symlink-skip warning) go to stdout, as `gleann install`
// and friends have always printed them.
func appendOrCreateFile(path, content, sentinel string) error {
	return appendOrCreateFileTo(os.Stdout, os.Stdout, path, content, sentinel)
}

// appendOrCreateFileTo is appendOrCreateFile with explicit status sinks:
// info receives the informational "already configured" notice, warn the
// symlink-skip warning. Callers running under --quiet pass io.Discard for
// info and os.Stderr for warn, so the warning survives on stderr while
// informational stdout stays empty.
func appendOrCreateFileTo(info, warn io.Writer, path, content, sentinel string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Fprintf(warn, "  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	existing, err := os.ReadFile(path)
	if err == nil && strings.Contains(string(existing), sentinel) {
		fmt.Fprintf(info, "  (already configured in %s)\n", filepath.Base(path))
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(content)
	return err
}

// removeSection removes the gleann section from a file identified by start/end sentinels.
func removeSection(path, startSentinel, endSentinel string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // file doesn't exist — nothing to do
	}
	s := string(data)
	start := strings.Index(s, startSentinel)
	if start < 0 {
		return nil // not present
	}
	end := strings.Index(s[start:], endSentinel)
	if end < 0 {
		// Remove from start to end of file.
		s = s[:start]
	} else {
		s = s[:start] + s[start+end+len(endSentinel):]
	}
	return writeAfterSectionRemoval(path, s)
}

// ─── OpenCode ─────────────────────────────────────────────────────────────────

const openCodePlugin = `// gleann plugin for OpenCode V2 (>= 2.0.0)
// Auto-generated by: gleann install --platform opencode
// Docs: https://opencode.ai/docs/build/plugins/server/
import fs from "fs";
import os from "os";
import path from "path";
import { spawn, spawnSync } from "child_process";
import { Plugin } from "@opencode/plugin";

const INDEX_CACHE_TTL_MS = 60_000;
const GRAPH_MAP_TTL_MS = 60_000;
const FAILURE_HINT_TTL_MS = 30_000;
const FAILURE_REMINDER_WINDOW_MS = 10 * 60_000;
const SYNC_DEBOUNCE_MS = 3_000;
const MUTATING_TOOLS = new Set(["edit", "write", "patch", "apply_patch", "multiedit"]);
const SHELL_TOOLS = new Set(["bash", "shell", "terminal", "run_command"]);
const SKIP_SYNC_SEGMENTS = new Set([".git", ".opencode"]);

const indexCache = new Map();
const graphMapCache = new Map();
const failureHintCache = new Map();
const binCache = new Map();

function normalizePath(p) {
  if (!p) return "";
  const resolved = path.resolve(p);
  try {
    return fs.realpathSync(resolved);
  } catch (_) {
    return resolved;
  }
}

function isWithin(parentDir, childDir) {
  const rel = path.relative(parentDir, childDir);
  return rel === "" || (!rel.startsWith("..") && !path.isAbsolute(rel));
}

function resolveGleannBin(projectDir) {
  const envBin = (process.env.GLEANN_BIN || "").trim();
  if (envBin) return envBin;

  const key = normalizePath(projectDir || process.cwd());
  if (binCache.has(key)) return binCache.get(key);

  const candidates = [];
  const cfgPaths = [];
  if (projectDir) cfgPaths.push(path.join(projectDir, "opencode.json"));
  cfgPaths.push(path.join(os.homedir(), ".config", "opencode", "opencode.json"));
  for (const cfgPath of cfgPaths) {
    try {
      if (!fs.existsSync(cfgPath)) continue;
      const cfg = JSON.parse(fs.readFileSync(cfgPath, "utf8"));
      const cmd0 = cfg?.mcp?.servers?.gleann?.command?.[0];
      if (typeof cmd0 === "string" && path.isAbsolute(cmd0)) {
        candidates.push(cmd0);
      }
    } catch (_) { /* ignore malformed config */ }
  }

  const exe = process.platform === "win32" ? "gleann.exe" : "gleann";
  candidates.push(
    path.join(os.homedir(), ".local", "bin", exe),
    path.join("/usr/local/bin", exe),
    path.join("/opt/homebrew/bin", exe)
  );

  let found = "gleann";
  for (const c of candidates) {
    try {
      if (c && fs.existsSync(c)) {
        found = c;
        break;
      }
    } catch (_) {}
  }
  binCache.set(key, found);
  return found;
}

function isRelevantEditEvent(event, projectDir) {
  const rawPath = event?.input?.path || event?.input?.filePath || event?.input?.file || "";
  if (!rawPath || typeof rawPath !== "string") {
    return true; // e.g. apply_patch without a single path field
  }
  if (!projectDir) return true;
  const root = normalizePath(projectDir);
  const abs = path.isAbsolute(rawPath) ? rawPath : path.join(projectDir, rawPath);
  const target = normalizePath(abs);
  if (!isWithin(root, target)) return false;
  const rel = path.relative(root, target);
  const segments = rel.split(path.sep);
  return !segments.some((s) => SKIP_SYNC_SEGMENTS.has(s));
}

function resolveProjectIndex(projectDir) {
  const key = normalizePath(projectDir || process.cwd());
  const now = Date.now();
  const cached = indexCache.get(key);
  if (cached && now - cached.ts < INDEX_CACHE_TTL_MS) {
    return cached.value;
  }

  let value = null;
  try {
    const r = spawnSync(
      resolveGleannBin(projectDir),
      ["index", "list", "--json"],
      { encoding: "utf8", timeout: 3000 }
    );
    if (r.status === 0 && r.stdout.trim()) {
      const list = JSON.parse(r.stdout);
      if (Array.isArray(list) && list.length > 0) {
        const envIdx = (process.env.GLEANN_INDEX || "").trim();
        let match = null;
        if (envIdx) {
          match = list.find((it) => it && it.name === envIdx) || null;
        }
        if (!match) {
          for (const it of list) {
            if (!it || !it.source_dir || !path.isAbsolute(it.source_dir)) continue;
            if (normalizePath(it.source_dir) === key) {
              match = it;
              break;
            }
          }
        }
        if (!match) {
          for (const it of list) {
            if (!it || !it.source_dir || !path.isAbsolute(it.source_dir)) continue;
            const src = normalizePath(it.source_dir);
            if (isWithin(src, key) || isWithin(key, src)) {
              match = it;
              break;
            }
          }
        }
        if (!match) {
          const base = path.basename(key).toLowerCase();
          match = list.find((it) => it && String(it.name || "").toLowerCase() === base) || null;
        }
        if (match && match.name) {
          value = {
            name: String(match.name),
            sourceDir: String(match.source_dir || ""),
            hasGraph: Boolean(match.has_graph),
            numPassages: Number(match.num_passages || 0),
          };
        }
      }
    }
  } catch (_) { /* gleann not installed or unavailable — stay silent */ }

  indexCache.set(key, { ts: now, value });
  return value;
}

function getGraphMap(indexName, projectDir) {
  if (!indexName) return "";
  const now = Date.now();
  const cached = graphMapCache.get(indexName);
  if (cached && now - cached.ts < GRAPH_MAP_TTL_MS) {
    return cached.value;
  }

  let value = "";
  try {
    const r = spawnSync(
      resolveGleannBin(projectDir),
      ["graph", "map", "--index", indexName],
      { encoding: "utf8", timeout: 3000 }
    );
    if (r.status === 0 && r.stdout.trim()) {
      value = r.stdout.trim().slice(0, 2000);
    }
  } catch (_) { /* graph map unavailable — skip */ }

  graphMapCache.set(indexName, { ts: now, value });
  return value;
}

function getActiveContextHint(projectDir) {
  const idx = resolveProjectIndex(projectDir);
  if (!idx) return "";
  const graphNote = idx.hasGraph ? "AST graph enabled" : "no AST graph";
  return (
    "gleann index \"" + idx.name + "\" is active (" + graphNote + "). " +
    "Prefer direct native gleann MCP tools: " +
    "gleann_def (symbol declaration), " +
    "gleann_graph_neighbors (direct callers/callees), " +
    "gleann_impact (refactor blast radius), " +
    "gleann_search (conceptual/cross-file search), " +
    "gleann_read (mode=signatures|map|task|lines), " +
    "gleann_doc_info (indexed docs), " +
    "gleann_memory_context (project memory). " +
    "Use built-in grep/glob for exact literal/regex lookups."
  );
}

function isShellTool(toolName) {
  return SHELL_TOOLS.has(String(toolName || "").toLowerCase());
}

function extractCommandText(event) {
  const raw =
    event?.input?.command ||
    event?.input?.cmd ||
    event?.args?.command ||
    event?.args?.cmd ||
    "";
  return typeof raw === "string" ? raw.trim() : "";
}

function primaryCommandToken(cmd) {
  const parts = String(cmd || "").trim().split(/\s+/);
  for (const part of parts) {
    if (!part) continue;
    if (/^[A-Za-z_][A-Za-z0-9_]*=/.test(part)) continue;
    return part.toLowerCase();
  }
  return "";
}

function isFailedShellEvent(event) {
  if (event?.status === "error" || event?.status === "failed") return true;
  if (typeof event?.result?.metadata?.exit === "number" && event.result.metadata.exit !== 0) return true;
  if (typeof event?.result?.exitCode === "number" && event.result.exitCode !== 0) return true;
  return false;
}

function getFailureHint(command, projectDir) {
  const cmd = String(command || "").trim();
  if (!cmd) return "";
  const cacheKey = normalizePath(projectDir || process.cwd()) + "\0" + cmd.slice(0, 120);
  const now = Date.now();
  const cached = failureHintCache.get(cacheKey);
  if (cached && now - cached.ts < FAILURE_HINT_TTL_MS) {
    return cached.value;
  }

  let value = "";
  try {
    const r = spawnSync(
      resolveGleannBin(projectDir),
      ["memory", "context", "--scope", ".", "--command", cmd, "--max-bytes", "1500"],
      { cwd: projectDir || process.cwd(), encoding: "utf8", timeout: 3000 }
    );
    if (r.status === 0 && r.stdout && r.stdout.trim()) {
      const out = r.stdout.trim();
      const xmlMatch = out.match(/<failure_memory>([\s\S]*?)<\/failure_memory>/i);
      if (xmlMatch && xmlMatch[1] && xmlMatch[1].trim()) {
        value = xmlMatch[1].trim().slice(0, 1200);
      } else {
        const m = out.match(/(#+\s*.*failure.*|known failures?|previous failure|fix:)/i);
        if (m && typeof m.index === "number") {
          value = out.slice(m.index, m.index + 1200).trim();
        }
      }
    }
  } catch (_) { /* gleann unavailable — skip silently */ }

  failureHintCache.set(cacheKey, { ts: now, value });
  return value;
}

function getGleannCompactionContext(projectDir) {
  const idx = resolveProjectIndex(projectDir);
  const parts = [];
  const reportPath = projectDir
    ? path.join(projectDir, "GRAPH_REPORT.md")
    : "GRAPH_REPORT.md";

  // ── Knowledge graph summary (GRAPH_REPORT.md or graph map fallback) ─────
  if (fs.existsSync(reportPath)) {
    const content = fs.readFileSync(reportPath, "utf8");
    // First 2000 chars covers the summary + god nodes section
    parts.push("## gleann Knowledge Graph\n\n" + content.slice(0, 2000));
  } else if (idx && idx.hasGraph) {
    const graphMap = getGraphMap(idx.name, projectDir);
    if (graphMap) {
      parts.push("## gleann Knowledge Graph (" + idx.name + ")\n\n" + graphMap);
    }
  }

  // ── Repo-scoped long-term memory (never leak other repos' blocks) ───────
  let memoryAdded = false;
  try {
    const r = spawnSync(
      resolveGleannBin(projectDir),
      ["memory", "context", "--scope", ".", "--max-bytes", "2000"],
      { cwd: projectDir || process.cwd(), encoding: "utf8", timeout: 3000 }
    );
    if (r.status === 0 && r.stdout.trim() && !r.stdout.includes("(empty memory context)")) {
      parts.push("## gleann Memory (repo-scoped)\n\n" + r.stdout.trim());
      memoryAdded = true;
    }
  } catch (_) { /* fall back below */ }

  if (!memoryAdded) {
    try {
      const r = spawnSync(
        resolveGleannBin(projectDir),
        ["memory", "list", "--scope", ".", "--json"],
        { cwd: projectDir || process.cwd(), encoding: "utf8", timeout: 3000 }
      );
      if (r.status === 0 && r.stdout.trim()) {
        const blocks = JSON.parse(r.stdout);
        if (blocks && blocks.length > 0) {
          const lines = blocks
            .map((b) => "- [" + b.tier + "] " + b.content)
            .join("\n");
          parts.push(
            "## gleann Memory (" + blocks.length + " blocks)\n\n" + lines
          );
        }
      }
    } catch (_) { /* gleann not installed or memory empty — silently skip */ }
  }

  return parts.join("\n\n");
}

// OpenCode V2 plugin: context routing hint, compaction summary with graph map
// fallback, and debounced background index sync after file-mutating tools.
export default Plugin.define({
  id: "gleann",
  async setup(ctx) {
    const projectDir = ctx.location?.directory || ctx.directory || ctx.worktree || "";
    // Deduplicate when both global (~/.config/opencode/plugins/gleann.js) and
    // project (.opencode/plugins/gleann.js) copies are loaded for the same workspace.
    const activeKey = normalizePath(projectDir || process.cwd());
    const activeSet = (globalThis.__gleannOpenCodeActive ||= new Set());
    if (activeSet.has(activeKey)) return () => {};
    activeSet.add(activeKey);

    const injectedHintBySession = new Map();
    const lastFailedCmdBySession = new Map();
    const failureHintTurnsBySession = new Map();
    const setBounded = (m, k, v, max = 64) => {
      if (m.has(k)) m.delete(k);
      m.set(k, v);
      while (m.size > max) {
        const oldest = m.keys().next().value;
        if (oldest === undefined) break;
        m.delete(oldest);
      }
    };
    let syncTimer = null;
    let syncing = false;
    let resyncPending = false;
    let disposed = false;

    function runBackgroundSync(indexName) {
      if (disposed || !indexName) return;
      if (syncing) {
        resyncPending = true;
        return;
      }
      syncing = true;
      try {
        const child = spawn(resolveGleannBin(projectDir), ["index", "sync", indexName, "--quiet"], {
          stdio: "ignore",
          detached: false,
        });
        const done = () => {
          syncing = false;
          if (!disposed && resyncPending) {
            resyncPending = false;
            runBackgroundSync(indexName);
          }
        };
        child.on("error", done);
        child.on("exit", done);
      } catch (_) {
        syncing = false;
      }
    }

    function scheduleSync() {
      const idx = resolveProjectIndex(projectDir);
      if (!idx || disposed) return;
      if (syncTimer) clearTimeout(syncTimer);
      syncTimer = setTimeout(() => {
        syncTimer = null;
        runBackgroundSync(idx.name);
      }, SYNC_DEBOUNCE_MS);
    }

    // 1. Lightweight live index & native tool-name awareness.
    // Prefer keyed session instructions (prompt-cache friendly, survives
    // compaction and reverts); fall back to event.system.push when unavailable.
    await ctx.session.hook("context", async (event) => {
      try {
        const sessionID = event?.sessionID;
        if (sessionID) {
          const remaining = failureHintTurnsBySession.get(sessionID);
          if (remaining !== undefined) {
            if (remaining > 1) {
              setBounded(failureHintTurnsBySession, sessionID, remaining - 1);
            } else {
              failureHintTurnsBySession.delete(sessionID);
              if (typeof ctx.session?.instructions?.entry?.delete === "function") {
                await ctx.session.instructions.entry.delete({ sessionID, key: "gleann-failure-hint" });
              }
            }
          }
        }
        const hint = getActiveContextHint(projectDir);
        if (!hint) return;
        if (sessionID && typeof ctx.session?.instructions?.entry?.put === "function") {
          if (injectedHintBySession.get(sessionID) !== hint) {
            await ctx.session.instructions.entry.put({
              sessionID,
              key: "gleann",
              value: hint,
            });
            injectedHintBySession.set(sessionID, hint);
            if (injectedHintBySession.size > 64) {
              const oldest = injectedHintBySession.keys().next().value;
              if (oldest !== undefined) injectedHintBySession.delete(oldest);
            }
          }
          return;
        }
        if (Array.isArray(event?.system)) {
          event.system.push({ type: "text", text: hint });
        }
      } catch (_) { /* never disrupt session turns */ }
    });

    // 2. Preserve repo-scoped knowledge graph (GRAPH_REPORT.md or graph map) and memory on compaction.
    await ctx.session.hook("compaction", (event) => {
      try {
        const context = getGleannCompactionContext(projectDir);
        if (context && Array.isArray(event?.system)) {
          event.system.push({ type: "text", text: context });
        }
      } catch (_) { /* never disrupt compaction */ }
    });

    // 3. Debounced incremental sync after file edits + automatic failure-memory loop for shell tools.
    if (typeof ctx.tool?.hook === "function") {
      await ctx.tool.hook("execute.after", async (event) => {
        try {
          const toolName = String(event?.tool || "").toLowerCase();
          if (event?.status === "completed" && MUTATING_TOOLS.has(toolName) && isRelevantEditEvent(event, projectDir)) {
            scheduleSync();
          }

          if (!isShellTool(toolName)) return;
          const sessionID = event?.sessionID;
          const cmd = extractCommandText(event);
          if (!cmd) return;

          if (isFailedShellEvent(event)) {
            if (sessionID) {
              setBounded(lastFailedCmdBySession, sessionID, { cmd, ts: Date.now() });
            }
            const failureHint = getFailureHint(cmd, projectDir);
            if (failureHint && sessionID && typeof ctx.session?.instructions?.entry?.put === "function") {
              const bt = String.fromCharCode(96);
              await ctx.session.instructions.entry.put({
                sessionID,
                key: "gleann-failure-hint",
                value: "Past failure memory matching " + bt + cmd.slice(0, 120) + bt + ":\n" + failureHint,
              });
              setBounded(failureHintTurnsBySession, sessionID, 2);
            }
          } else if (event?.status === "completed" && sessionID) {
            const prev = lastFailedCmdBySession.get(sessionID);
            if (prev && Date.now() - prev.ts <= FAILURE_REMINDER_WINDOW_MS) {
              const curTok = primaryCommandToken(cmd);
              const prevTok = primaryCommandToken(prev.cmd);
              if (curTok !== "" && curTok === prevTok) {
                lastFailedCmdBySession.delete(sessionID);
                if (typeof ctx.session?.instructions?.entry?.put === "function") {
                  const bt = String.fromCharCode(96);
                  await ctx.session.instructions.entry.put({
                    sessionID,
                    key: "gleann-failure-hint",
                    value:
                      "Command " + bt + cmd.slice(0, 120) + bt + " succeeded after earlier failure " +
                      bt + prev.cmd.slice(0, 120) + bt +
                      ". If the fix is reusable, record it with gleann_memory_failure_add.",
                  });
                  setBounded(failureHintTurnsBySession, sessionID, 2);
                }
              }
            } else if (prev) {
              lastFailedCmdBySession.delete(sessionID);
            }
          }
        } catch (_) { /* never disrupt tool execution */ }
      });
    }

    // 4. Register native OpenCode V2 slash commands when supported.
    if (typeof ctx.command?.transform === "function") {
      await ctx.command.transform((editor) => {
        const bt = String.fromCharCode(96);
        editor.add({
          name: "gleann-impact",
          description: "Analyze AST callers and refactor blast radius for a symbol via gleann",
          execute: async ({ sessionID, prompt, delivery }) => {
            const target = (prompt?.text || "").trim();
            const text = target
              ? "Use gleann_def and gleann_impact to analyze the declaration, direct callers, and blast radius of " + bt + target + bt + "."
              : "Ask which symbol I want to analyze, then use gleann_def and gleann_impact.";
            await ctx.session.prompt({ ...prompt, sessionID, text, delivery });
          },
        });
        editor.add({
          name: "gleann-map",
          description: "Show a compact PageRank architecture map of the current gleann index",
          execute: async ({ sessionID, prompt, delivery }) => {
            const idx = resolveProjectIndex(projectDir);
            const map = idx && idx.hasGraph ? getGraphMap(idx.name, projectDir) : "";
            const text = map
              ? "Here is the current gleann PageRank repo map for index " + bt + idx.name + bt + ":\n\n" + map + "\n\nSummarize the main architectural entry points concisely."
              : "No AST graph index was found for this workspace. Explain that " + bt + "gleann install --platform opencode" + bt + " or " + bt + "gleann graph build" + bt + " enables the repo map.";
            await ctx.session.prompt({ ...prompt, sessionID, text, delivery });
          },
        });
        editor.add({
          name: "gleann-remember",
          description: "Save a durable architecture decision or convention to gleann long-term memory",
          execute: async ({ sessionID, prompt, delivery }) => {
            const fact = (prompt?.text || "").trim();
            const text = fact
              ? "Save this durable project fact to gleann long-term memory using gleann_memory_remember (deduplicate with gleann_memory_search first): " + fact
              : "Ask what architectural decision or convention should be saved to gleann memory.";
            await ctx.session.prompt({ ...prompt, sessionID, text, delivery });
          },
        });
        editor.add({
          name: "gleann-sync",
          description: "Incrementally sync the current gleann index and AST code graph",
          execute: async ({ sessionID, prompt, delivery }) => {
            const idx = resolveProjectIndex(projectDir);
            const text = idx
              ? "Call gleann_sync for index " + bt + idx.name + bt + " and report the updated status briefly."
              : "No gleann index is configured for this workspace. Explain how to run " + bt + "gleann install --platform opencode" + bt + " or " + bt + "gleann index build" + bt + ".";
            await ctx.session.prompt({ ...prompt, sessionID, text, delivery });
          },
        });
      });
    }

    // 5. Non-blocking startup Merkle sync so edits made outside OpenCode
    // (e.g. git pull or another editor) are picked up automatically.
    const startupIdx = resolveProjectIndex(projectDir);
    if (startupIdx) {
      runBackgroundSync(startupIdx.name);
    }

    return () => {
      disposed = true;
      activeSet.delete(activeKey);
      injectedHintBySession.clear();
      lastFailedCmdBySession.clear();
      if (syncTimer) {
        clearTimeout(syncTimer);
        syncTimer = null;
      }
    };
  },
});
`

const openCodeSkillFrontmatter = `---
name: gleann-code-intelligence
description: >-
  Local code intelligence, hybrid semantic + lexical search, dependency graph
  impact analysis, and persistent memory via Gleann MCP and CLI. Use when
  exploring an indexed codebase or before refactoring a symbol.
---

`

const openCodeSkillBody = `# gleann: OpenCode V2 Code Intelligence (MCP-first)

This repository uses index **` + "`<name>`" + `** when indexed in gleann.

` + "`gleann install --platform opencode`" + ` registers ` + "`gleann mcp --clean-names`" + ` with ` + "`\"codemode\": false`" + `, exposing all 12 tools directly as native OpenCode tools (` + "`gleann_def`" + `, ` + "`gleann_search`" + `, ` + "`gleann_impact`" + `, ` + "`gleann_memory_context`" + `, ...).
*(If you manually enable ` + "`\"codemode\": true`" + `, OpenCode exposes the same tools in ` + "`execute`" + ` as ` + "`tools.gleann.<name>`" + ` without the ` + "`gleann_`" + ` prefix.)*

| Task | Use this tool | Notes |
|------|---------------|-------|
| Exact literal, regex, or filename glob | Built-in ` + "`grep`" + ` / ` + "`glob`" + ` | Faster and exact — do **not** call ` + "`gleann_search`" + ` |
| Known symbol declaration (` + "`file:line`" + ` + sig) | ` + "`gleann_def`" + ` (` + "`symbol`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| Direct callers & callees (1-hop AST) | ` + "`gleann_graph_neighbors`" + ` (` + "`node_fqn`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| Transitive refactor blast radius | ` + "`gleann_impact`" + ` (` + "`symbol`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| Conceptual / cross-file behavior | ` + "`gleann_search`" + ` (` + "`query`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| File outline or function body | ` + "`gleann_read`" + ` (` + "`path`" + `, ` + "`mode`" + `) | Use ` + "`mode: \"signatures\"`" + ` for outline, ` + "`mode: \"lines\", lines: \"100:180\"`" + ` for full body |
| Indexed PDF/DOCX/audio metadata | ` + "`gleann_doc_info`" + ` (` + "`path`" + `) | Lists converted documents and extracted text status |
| Refresh index after edits | ` + "`gleann_sync`" + ` (` + "`index: \"<name>\"`" + `) | Plugin also auto-syncs at startup and after edits |
| Recall session memory & past fixes | ` + "`gleann_memory_context`" + ` / ` + "`gleann_memory_search`" + ` | Also ` + "`gleann_memory_remember`" + `, ` + "`gleann_memory_failure_add`" + `, ` + "`gleann_memory_forget`" + ` |

## Subagent
- ` + "`@gleann-explorer`" + ` — read-only subagent (` + "`.opencode/agents/gleann-explorer.md`" + `) for architecture exploration and refactor blast-radius reports without modifying files or filling the main context window.

## Slash commands (registered by the OpenCode V2 plugin)
- ` + "`/gleann-impact <symbol>`" + ` — AST callers and blast radius
- ` + "`/gleann-map`" + ` — compact PageRank repo map
- ` + "`/gleann-remember <fact>`" + ` — save a durable project decision or convention
- ` + "`/gleann-sync`" + ` — incrementally sync the index and AST graph

## Workflow
1. For architecture/conventions, call ` + "`gleann_memory_context`" + `.
2. For symbol lookup or blast radius, call ` + "`gleann_def`" + `, ` + "`gleann_graph_neighbors`" + `, or ` + "`gleann_impact`" + ` directly instead of grepping every reference.
3. For conceptual questions across layers, call ` + "`gleann_search`" + `, then ` + "`gleann_read`" + ` (` + "`mode: \"lines\"`" + ` for exact bodies) on top hits.
4. For exact strings, env vars, or file paths, use built-in ` + "`grep`" + ` / ` + "`glob`" + `.
5. Use the ` + "`gleann`" + ` CLI only as a fallback when MCP is unavailable.

## Default MCP profile tools
@@MCP_TOOLS@@

`

func getOpenCodeSkillMDContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	res := strings.ReplaceAll(openCodeSkillBody, "@@MCP_TOOLS@@", mcpToolList()+"\n\n"+mcpFullProfileNote)
	res = strings.ReplaceAll(res, "<name>", idx)
	return openCodeSkillFrontmatter + res
}

func openCodeSkillPath(dir string) string {
	return filepath.Join(dir, ".opencode", "skills", "gleann-code-intelligence", "SKILL.md")
}

func openCodeAgentPath(dir string) string {
	return filepath.Join(dir, ".opencode", "agents", "gleann-explorer.md")
}

func getOpenCodeExplorerAgentContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	return fmt.Sprintf(`---
description: Read-only codebase explorer and refactor impact analyst powered by gleann AST graph and hybrid search
mode: subagent
permissions:
  - action: edit
    resource: "*"
    effect: deny
  - action: shell
    resource: "*"
    effect: deny
---
You are a read-only codebase explorer powered by gleann (active index: %s).

## Rules
- Never modify files or run shell commands.
- Use gleann_def, gleann_graph_neighbors, gleann_impact, gleann_search, gleann_read (mode="signatures"|"map"|"lines"), and gleann_memory_context to investigate code and architecture.
- Use built-in grep/glob only for exact literal strings or filenames.
- Return concise findings with exact file:line references, direct/transitive callers, and refactor blast radius.
`, idx)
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

func getOpenCodeAgentsMDContent(indexName string) string {
	idxLine := "When this repository is indexed in [gleann](https://github.com/tevfik/gleann), load the `gleann-code-intelligence` skill for full tool details."
	if indexName != "" {
		idxLine = fmt.Sprintf("This project is indexed in [gleann](https://github.com/tevfik/gleann) under index **`%s`**. See the `gleann-code-intelligence` skill for full details.", indexName)
	}
	return fmt.Sprintf(`<!-- gleann:agents -->
## gleann Code Intelligence & Memory

%s

- Exact literal / regex / glob → built-in `+"`grep`"+` / `+"`glob`"+`.
- Symbol declaration (`+"`file:line`"+` + sig) → `+"`gleann_def`"+`.
- Direct callers / callees or blast radius → `+"`gleann_graph_neighbors`"+` / `+"`gleann_impact`"+`.
- Conceptual or cross-file search → `+"`gleann_search`"+`, then `+"`gleann_read`"+` (`+"`mode=\"lines\"`"+` for bodies).
- Indexed PDF/DOCX/audio → `+"`gleann_doc_info`"+` / `+"`gleann_read`"+`.
- After editing files → `+"`gleann_sync`"+` (auto-synced by plugin too).
- Memory → `+"`gleann_memory_context`"+` (start), `+"`gleann_memory_search`"+`, `+"`gleann_memory_remember`"+`, `+"`gleann_memory_failure_add`"+`, `+"`gleann_memory_forget`"+`.
- Subagent: `+"`@gleann-explorer`"+` (read-only exploration & impact). Commands: `+"`/gleann-impact`"+`, `+"`/gleann-map`"+`, `+"`/gleann-remember`"+`, `+"`/gleann-sync`"+`.
<!-- /gleann:agents -->
`, idxLine)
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

func patchOpenCodeJSON(path string) error {
	return patchOpenCodeJSONWithMode(path, true)
}

func patchOpenCodeJSONWithMode(path string, defaultCodemodeFalse bool) error {
	if mcpURLFlag != "" {
		return patchOpenCodeRemoteMCPServer(path, "gleann", mcpURLFlag, defaultCodemodeFalse)
	}
	return patchOpenCodeMCPServer(path, "gleann", resolveInstalledGleannBin(), []string{"mcp", "--clean-names"}, defaultCodemodeFalse)
}

func patchOpenCodeRemoteMCPServer(path, serverName, mcpURL string, defaultCodemodeFalse bool) error {
	if serverName == "" {
		serverName = "gleann"
	}
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	var config map[string]interface{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("invalid JSON in %s: %w", path, err)
		}
	} else {
		config = map[string]interface{}{
			"$schema": "https://opencode.ai/config.json",
		}
	}
	mcpSection, _ := config["mcp"].(map[string]interface{})
	if mcpSection == nil {
		mcpSection = make(map[string]interface{})
	}
	servers, _ := mcpSection["servers"].(map[string]interface{})
	if servers == nil {
		servers = make(map[string]interface{})
	}
	delete(mcpSection, serverName)

	entry := map[string]interface{}{
		"type": "remote",
		"url":  mcpURL,
	}
	if prev, ok := servers[serverName].(map[string]interface{}); ok {
		if headers, ok := prev["headers"]; ok {
			entry["headers"] = headers
		}
		if cm, ok := prev["codemode"]; ok {
			entry["codemode"] = cm
		}
	}
	if defaultCodemodeFalse {
		if _, hasCM := entry["codemode"]; !hasCM {
			entry["codemode"] = false
		}
	}
	hasAuth := false
	if hdrs, ok := entry["headers"].(map[string]interface{}); ok {
		for k := range hdrs {
			if strings.EqualFold(k, "Authorization") {
				hasAuth = true
				break
			}
		}
	}
	if !hasAuth {
		fmt.Printf("  Tip: if the remote server requires auth, add \"headers\": {\"Authorization\": \"Bearer <token>\"} (token from: gleann token show)\n")
	}
	servers[serverName] = entry
	mcpSection["servers"] = servers
	config["mcp"] = mcpSection

	out, err := marshalKeepingOrder(data, config)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func patchOpenCodeMCPServer(path, serverName, binPath string, args []string, defaultCodemodeFalse bool) error {
	if serverName == "" {
		serverName = "gleann"
	}
	if binPath == "" {
		binPath = resolveInstalledGleannBin()
	}
	if len(args) == 0 {
		args = []string{"mcp", "--clean-names"}
	}
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}

	// Read or initialise config.
	var config map[string]interface{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("invalid JSON in %s: %w", path, err)
		}
	} else {
		// New file — start with $schema
		config = map[string]interface{}{
			"$schema": "https://opencode.ai/config.json",
		}
	}

	// Clean up any legacy gleann entry under "plugins" from old installs.
	if serverName == "gleann" {
		if plugins, ok := config["plugins"].(map[string]interface{}); ok {
			delete(plugins, "gleann")
			if len(plugins) == 0 {
				delete(config, "plugins")
			} else {
				config["plugins"] = plugins
			}
		}
	}

	// Ensure mcp key exists.
	mcpSection, _ := config["mcp"].(map[string]interface{})
	if mcpSection == nil {
		mcpSection = make(map[string]interface{})
	}

	// In OpenCode V2, servers are defined under mcp.servers.<name>.
	servers, _ := mcpSection["servers"].(map[string]interface{})
	if servers == nil {
		servers = make(map[string]interface{})
		if legacy, ok := mcpSection[serverName].(map[string]interface{}); ok {
			servers[serverName] = legacy
		}
	}
	delete(mcpSection, serverName) // purge legacy flat key to prevent OpenCode V2 validation warnings

	// Check if already registered.
	if existing, exists := servers[serverName]; exists {
		// Switching back from remote (--mcp-url) to local stdio must replace the
		// entry cleanly rather than appending "command" onto a remote object.
		if exMap, ok := existing.(map[string]interface{}); ok && exMap["type"] == "remote" {
			cmdSlice := make([]interface{}, 0, 1+len(args))
			cmdSlice = append(cmdSlice, binPath)
			for _, a := range args {
				cmdSlice = append(cmdSlice, a)
			}
			entry := map[string]interface{}{
				"type":    "local",
				"command": cmdSlice,
			}
			if cm, ok := exMap["codemode"]; ok {
				entry["codemode"] = cm
			} else if defaultCodemodeFalse {
				entry["codemode"] = false
			}
			servers[serverName] = entry
			mcpSection["servers"] = servers
			config["mcp"] = mcpSection
			out, err := marshalKeepingOrder(data, config)
			if err != nil {
				return err
			}
			return os.WriteFile(path, append(out, '\n'), 0o644)
		}
		// Ensure --clean-names is in command args, and heal any stale ephemeral runtime paths.
		if exMap, ok := existing.(map[string]interface{}); ok {
			cmdList, _ := exMap["command"].([]interface{})
			hasClean := false
			updatedCmd := false
			for i, arg := range cmdList {
				if str, ok := arg.(string); ok && i == 0 {
					if strings.Contains(str, ".gleann/runtime") || strings.Contains(str, "/tmp") {
						cmdList[0] = binPath
						updatedCmd = true
					}
				}
				if arg == "--clean-names" {
					hasClean = true
				}
			}
			if !hasClean {
				cmdList = append(cmdList, "--clean-names")
				updatedCmd = true
			}
			// OpenCode V2 MCP servers connect automatically and use "disabled" rather than "enabled".
			if _, hasEnabled := exMap["enabled"]; hasEnabled {
				delete(exMap, "enabled")
				updatedCmd = true
			}
			// Default project installs to direct native tools (codemode: false) for
			// higher tool adoption and lower latency, while preserving any explicit user setting.
			if defaultCodemodeFalse {
				if _, hasCodemode := exMap["codemode"]; !hasCodemode {
					exMap["codemode"] = false
					updatedCmd = true
				}
			}
			if updatedCmd {
				exMap["command"] = cmdList
				servers[serverName] = exMap
				mcpSection["servers"] = servers
				config["mcp"] = mcpSection
				out, err := marshalKeepingOrder(data, config)
				if err == nil {
					_ = os.WriteFile(path, append(out, '\n'), 0o644)
				}
			}
		}
		mcpSection["servers"] = servers
		config["mcp"] = mcpSection
		fmt.Printf("  (gleann mcp already in %s)\n", filepath.Base(path))
		return nil
	}

	cmdSlice := make([]interface{}, 0, 1+len(args))
	cmdSlice = append(cmdSlice, binPath)
	for _, a := range args {
		cmdSlice = append(cmdSlice, a)
	}
	entry := map[string]interface{}{
		"type":    "local",
		"command": cmdSlice,
	}
	if defaultCodemodeFalse {
		entry["codemode"] = false
	}
	servers[serverName] = entry
	mcpSection["servers"] = servers
	config["mcp"] = mcpSection

	out, err := marshalKeepingOrder(data, config)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func removeOpenCodeMCPEntry(ocConfigPath string) {
	if sym, target, _ := isSymlink(ocConfigPath); sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", ocConfigPath, target)
		return
	}
	data, err := os.ReadFile(ocConfigPath)
	if err != nil {
		return
	}
	var config map[string]interface{}
	if json.Unmarshal(data, &config) != nil {
		return
	}
	mcpSection, ok := config["mcp"].(map[string]interface{})
	if !ok {
		return
	}
	delete(mcpSection, "gleann")
	if servers, ok := mcpSection["servers"].(map[string]interface{}); ok {
		delete(servers, "gleann")
		if len(servers) == 0 {
			delete(mcpSection, "servers")
		}
	}
	if len(mcpSection) == 0 {
		delete(config, "mcp")
	} else {
		config["mcp"] = mcpSection
	}
	if out, err := marshalKeepingOrder(data, config); err == nil {
		_ = os.WriteFile(ocConfigPath, append(out, '\n'), 0o644)
	}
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

// ─── Claude Code ──────────────────────────────────────────────────────────────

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

// ─── Codex ────────────────────────────────────────────────────────────────────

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

// ─── Gemini CLI ───────────────────────────────────────────────────────────────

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

// ─── OpenClaw ─────────────────────────────────────────────────────────────────

func installClaw(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)

	if !installProjectScoped {
		skillDir := filepath.Join(home, ".openclaw", "skills", "gleann")
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			return fmt.Errorf("creating skill dir: %w", err)
		}
		skillPath := filepath.Join(skillDir, "SKILL.md")
		skillContent := getSkillMDContent(getActiveInstallIndex(dir))
		if err := os.WriteFile(skillPath, []byte(skillContent), 0o644); err != nil {
			return fmt.Errorf("writing SKILL.md: %w", err)
		}
		fmt.Printf("  • %s\n", skillPath)
	}
	return nil
}

func uninstallClaw(dir, home string) error {
	if !installProjectScoped {
		skillPath := filepath.Join(home, ".openclaw", "skills", "gleann", "SKILL.md")
		_ = os.Remove(skillPath)
	}
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── Aider ────────────────────────────────────────────────────────────────────

func installAider(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)
	return nil
}

func uninstallAider(dir, home string) error {
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── GitHub Copilot CLI ───────────────────────────────────────────────────────

func installCopilot(dir, home string) error {
	skillDir := filepath.Join(home, ".copilot", "skills", "gleann")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return fmt.Errorf("creating skill dir: %w", err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte(getSkillMDContent("")), 0o644); err != nil {
		return fmt.Errorf("writing SKILL.md: %w", err)
	}
	fmt.Printf("  • %s\n", skillPath)
	return nil
}

func uninstallCopilot(dir, home string) error {
	if err := os.Remove(filepath.Join(home, ".copilot", "skills", "gleann", "SKILL.md")); err != nil && !os.IsNotExist(err) {
		return err
	}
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

// ─── Cline / Roo Code ────────────────────────────────────────────────────────

func installCline(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)

	mcpPath := filepath.Join(dir, ".cline", "mcp.json")
	clineMCP := `{
  "mcpServers": {
    "gleann": {
      "command": "gleann",
      "args": ["mcp"]
    }
  }
}
`
	clineDir := filepath.Join(dir, ".cline")
	if err := os.MkdirAll(clineDir, 0o755); err != nil {
		return fmt.Errorf("creating .cline: %w", err)
	}
	if err := writeJSONIfAbsent(mcpPath, clineMCP); err != nil {
		return fmt.Errorf("writing mcp.json: %w", err)
	}
	fmt.Printf("  • %s\n", mcpPath)
	return nil
}

func uninstallCline(dir, home string) error {
	removeMCPServerFromJSON(filepath.Join(dir, ".cline", "mcp.json"), "mcpServers", "gleann")
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── Amp ──────────────────────────────────────────────────────────────────────

func installAmp(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)
	return nil
}

func uninstallAmp(dir, home string) error {
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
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

// ─── Amazon Q ─────────────────────────────────────────────────────────────────

func installAmazonQ(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)
	return nil
}

func uninstallAmazonQ(dir, home string) error {
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── Continue ─────────────────────────────────────────────────────────────────

func installContinue(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)
	return nil
}

func uninstallContinue(dir, home string) error {
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── Zed ──────────────────────────────────────────────────────────────────────

func installZed(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)
	return nil
}

func uninstallZed(dir, home string) error {
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── Neovim ───────────────────────────────────────────────────────────────────

func installNeovim(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)
	return nil
}

func uninstallNeovim(dir, home string) error {
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── JetBrains ────────────────────────────────────────────────────────────────

func installJetBrains(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)

	// Junie guidelines.md
	junieDir := filepath.Join(dir, ".junie")
	if err := os.MkdirAll(junieDir, 0o755); err != nil {
		return fmt.Errorf("creating .junie: %w", err)
	}
	guidelinesPath := filepath.Join(junieDir, "guidelines.md")
	if err := upsertAgentsSection(os.Stdout, os.Stdout, guidelinesPath, content); err != nil {
		return fmt.Errorf("writing guidelines.md: %w", err)
	}
	fmt.Printf("  • %s\n", guidelinesPath)
	return nil
}

func uninstallJetBrains(dir, home string) error {
	_ = removeAgentsSection(filepath.Join(dir, ".junie", "guidelines.md"))
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// removeMCPServerFromJSON removes only serverName from the top-level mapKey
// object in path, deleting the file only if no other servers or top-level keys
// remain. User-owned entries are preserved.
func removeMCPServerFromJSON(path, mapKey, serverName string) {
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
	rawMap, ok := root[mapKey]
	if !ok {
		return
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(rawMap, &servers); err != nil {
		return
	}
	if _, exists := servers[serverName]; !exists {
		return
	}
	delete(servers, serverName)
	if len(servers) == 0 {
		delete(root, mapKey)
	} else {
		b, err := json.Marshal(servers)
		if err != nil {
			return
		}
		root[mapKey] = b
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

// ─── Helpers ──────────────────────────────────────────────────────────────────

// writeJSONIfAbsent writes content to path only if the file does not already exist.
func writeJSONIfAbsent(path, content string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("  (already exists: %s)\n", filepath.Base(path))
		return nil
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
