package main

import (
	"fmt"
	"os"
	"path/filepath"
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
		Description: "OpenAI Codex CLI (AGENTS.md + SessionStart hook in .codex/hooks.json)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(dir, ".codex"))
			return err == nil
		},
		Install:   installCodex,
		Uninstall: uninstallCodex,
	},
	{
		Name:        "gemini",
		Description: "Gemini CLI (GEMINI.md + SessionStart hook in .gemini/settings.json)",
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
		Description: "GitHub Copilot CLI (~/.copilot/skills/gleann/SKILL.md, or .github/skills with --project)",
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
		Description: "Cline / Roo Code (AGENTS.md + .cline/mcp.json)",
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
		Description: "Zed IDE (AGENTS.md)",
		Detect: func(dir, home string) bool {
			_, err := os.Stat(filepath.Join(home, ".config", "zed"))
			return err == nil
		},
		Install:   installZed,
		Uninstall: uninstallZed,
	},
	{
		Name:        "neovim",
		Description: "Neovim (AGENTS.md)",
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

func platformByName(name string) *Platform {
	for i := range platforms {
		if platforms[i].Name == name {
			return &platforms[i]
		}
	}
	return nil
}
