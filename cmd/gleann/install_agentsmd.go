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
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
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
