package main

import (
	"fmt"
	"os"
	"path/filepath"
)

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
	return removeSharedAgentsSection(dir)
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
	clineDir := filepath.Join(dir, ".cline")
	if err := os.MkdirAll(clineDir, 0o755); err != nil {
		return fmt.Errorf("creating .cline: %w", err)
	}
	if err := addMCPServer(mcpPath); err != nil {
		return fmt.Errorf("writing mcp.json: %w", err)
	}
	fmt.Printf("  • %s\n", mcpPath)
	return nil
}

func uninstallCline(dir, home string) error {
	removeMCPServerFromJSON(filepath.Join(dir, ".cline", "mcp.json"), "mcpServers", "gleann")
	return removeSharedAgentsSection(dir)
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
	return removeSharedAgentsSection(dir)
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
	return removeSharedAgentsSection(dir)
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
	return removeSharedAgentsSection(dir)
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
	return removeSharedAgentsSection(dir)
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
	return removeSharedAgentsSection(dir)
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
	return removeSharedAgentsSection(dir)
}
