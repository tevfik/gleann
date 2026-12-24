package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/mcp"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
)

func cmdMCP(args []string) {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			cmdMCPInstall(args[1:])
			return
		case "help", "--help", "-h":
			printMCPUsage()
			return
		}
	}

	rejectUnknownFlags("mcp", args, mcpFlags)
	fs := flag.NewFlagSet("gleann mcp", flag.ExitOnError)
	cleanNames := fs.Bool("clean-names", false, "Strip 'gleann_' prefix from tool names for clients that namespace automatically (e.g. OpenCode)")
	llmModel := fs.String("llm-model", "", "LLM model to use for ask/batch_ask tools")
	llmProvider := fs.String("llm-provider", "", "LLM provider to use for ask/batch_ask tools")
	toolsProfile := fs.String("tools", "", "Tools profile: core (default, 12 essential tools), full, or comma-separated list")
	_ = fs.Parse(args)

	isClean := *cleanNames || os.Getenv("GLEANN_MCP_CLEAN_NAMES") == "1" || os.Getenv("GLEANN_MCP_STRIP_PREFIX") == "1"
	runMCPServer(isClean, *llmModel, *llmProvider, *toolsProfile)
}

func printMCPUsage() {
	fmt.Println(`Usage:
  gleann mcp [options]                     Start MCP server over stdio
  gleann mcp install [options]             Auto-configure MCP for AI agents & editors

Options for mcp:
  --clean-names     Strip 'gleann_' prefix from tool names for clients that namespace (OpenCode, etc.)
  --tools <profile> Tools profile: core (default, 12 tools), full (all tools), or comma-separated list
  --llm-model       LLM model to use for ask/batch_ask tools
  --llm-provider    LLM provider to use for ask/batch_ask tools

Options for install:
  --target <name>   Target platform: all, claude-code, cursor, gemini, antigravity, vscode, opencode
                    (default: all)
  --bin <path>      Explicit path to gleann binary (default: auto-detected)
  --name <name>     MCP server name in configuration (default: gleann)`)
}

func resolveMCPIndexDir(homeDir string, savedCfg *tui.OnboardResult) string {
	if envIndexDir := strings.TrimSpace(os.Getenv("GLEANN_INDEX_DIR")); envIndexDir != "" {
		return tui.ExpandPath(envIndexDir)
	}
	if savedCfg != nil && savedCfg.IndexDir != "" {
		return tui.ExpandPath(savedCfg.IndexDir)
	}
	if cfgDir, err := configpath.GetConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "indexes")
	}
	return filepath.Join(homeDir, ".gleann", "indexes")
}

func runMCPServer(cleanNames bool, flagModel, flagProvider, toolsProfile string) {
	savedCfg := tui.LoadSavedConfig()

	cfg := mcp.Config{
		EmbeddingProvider: DefaultProvider,
		EmbeddingModel:    DefaultEmbeddingModel,
		OllamaHost:        gleann.DefaultOllamaHost,
		LLMProvider:       DefaultLLMProvider,
		LLMModel:          DefaultLLMModel,
		Version:           version,
		CleanToolNames:    cleanNames,
		ToolsProfile:      toolsProfile,
	}

	homeDir, _ := os.UserHomeDir()
	cfg.IndexDir = filepath.Join(homeDir, ".gleann", "indexes")

	if savedCfg != nil {
		if savedCfg.EmbeddingProvider != "" {
			cfg.EmbeddingProvider = savedCfg.EmbeddingProvider
		}
		if savedCfg.EmbeddingModel != "" {
			cfg.EmbeddingModel = savedCfg.EmbeddingModel
		}
		if savedCfg.OllamaHost != "" {
			cfg.OllamaHost = savedCfg.OllamaHost
		}
		if savedCfg.OpenAIKey != "" {
			cfg.OpenAIAPIKey = savedCfg.OpenAIKey
		}
		cfg.OllamaAPIKey = gleann.ResolveOllamaAPIKeyFrom("", savedCfg.OllamaAPIKey)
		if savedCfg.OpenAIBaseURL != "" {
			cfg.OpenAIBaseURL = savedCfg.OpenAIBaseURL
		}
		if savedCfg.LLMProvider != "" {
			cfg.LLMProvider = savedCfg.LLMProvider
		}
		if savedCfg.LLMModel != "" {
			cfg.LLMModel = savedCfg.LLMModel
		}
		if savedCfg.IndexDir != "" {
			cfg.IndexDir = tui.ExpandPath(savedCfg.IndexDir)
		}
	}

	if envIndexDir := resolveMCPIndexDir(homeDir, savedCfg); envIndexDir != "" {
		cfg.IndexDir = envIndexDir
	}

	if envProvider := os.Getenv("GLEANN_LLM_PROVIDER"); envProvider != "" {
		cfg.LLMProvider = envProvider
	}
	if envModel := os.Getenv("GLEANN_LLM_MODEL"); envModel != "" {
		cfg.LLMModel = envModel
	}
	if flagProvider != "" {
		cfg.LLMProvider = flagProvider
	}
	if flagModel != "" {
		cfg.LLMModel = flagModel
	}

	// gleann_sync builds and queries in-process with the same effective
	// configuration `gleann index build` would use (saved backend, chunking,
	// RAG, reranker, OLLAMA_HOST, GLEANN_MMAP, cache budget, ...).
	buildCfg := getConfig(nil)
	applySavedConfig(&buildCfg, nil)
	if envIndexDir := resolveMCPIndexDir(homeDir, savedCfg); envIndexDir != "" {
		cfg.IndexDir = envIndexDir
		buildCfg.IndexDir = envIndexDir
	}
	if buildCfg.OllamaHost != "" && os.Getenv("OLLAMA_HOST") != "" {
		cfg.OllamaHost = buildCfg.OllamaHost
	}
	if buildCfg.SearcherCacheBudget > 0 {
		cfg.SearcherCacheBudget = buildCfg.SearcherCacheBudget
	}
	cfg.OpenAIBaseURL = strings.TrimRight(cfg.OpenAIBaseURL, "/")
	if buildCfg.EmbeddingProvider == "llamacpp" {
		_ = initLlamaCPPQuiet(context.Background(), &buildCfg, true)
	}
	cfg.BuildConfig = &buildCfg
	cfg.EmbeddingBaseURL = buildCfg.EmbeddingBaseURL
	cfg.EmbeddingAPIKey = buildCfg.EmbeddingAPIKey
	cfg.EmbeddingBatchSize = buildCfg.EmbeddingBatchSize
	cfg.EmbeddingQueryTimeout = buildCfg.EmbeddingQueryTimeout
	cfg.BuildPromptTemplate, cfg.QueryPromptTemplate = buildCfg.BuildPromptTemplate, buildCfg.QueryPromptTemplate
	cfg.EmbeddingConcurrency = buildCfg.EmbeddingConcurrency
	cfg.EmbeddingMaxChars = buildCfg.EmbeddingMaxChars

	server := mcp.NewServer(cfg)
	defer server.Close()
	releaseLlamaSignals()
	server.Run()
}

func cmdMCPInstall(args []string) {
	rejectUnknownFlags("mcp install", args, mcpInstallFlags)
	fs := flag.NewFlagSet("gleann mcp install", flag.ExitOnError)
	target := fs.String("target", "all", "Target platform (claude-code, cursor, gemini, antigravity, vscode, opencode, all)")
	binPath := fs.String("bin", "", "Path to gleann binary")
	serverName := fs.String("name", "gleann", "Server name in MCP config")
	_ = fs.Parse(args)

	gleannBin := *binPath
	if gleannBin == "" {
		gleannBin = resolveInstalledGleannBin()
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error determining user home directory: %v\n", err)
		exitFunc(1)
	}

	t := strings.ToLower(strings.TrimSpace(*target))
	configured := 0

	installWith := func(merge func(path, name, bin string, args []string) error, desc, path string) {
		if err := merge(path, *serverName, gleannBin, []string{"mcp"}); err != nil {
			fmt.Printf("  ✗ %s (%s): %v\n", desc, path, err)
		} else {
			fmt.Printf("  ✓ %s: %s\n", desc, path)
			configured++
		}
	}

	installTarget := func(desc, path string) { installWith(MergeMCPServerConfig, desc, path) }

	fmt.Printf("Configuring gleann MCP server (binary: %s)...\n", gleannBin)

	// Claude Code / Claude Desktop
	if t == "all" || t == "claude" || t == "claude-code" {
		installTarget("Claude Code", filepath.Join(home, ".claude.json"))
		claudeDesktopDir := filepath.Join(home, ".config", "Claude")
		if info, err := os.Stat(claudeDesktopDir); err == nil && info.IsDir() {
			installTarget("Claude Desktop", filepath.Join(claudeDesktopDir, "claude_desktop_config.json"))
		}
	}

	// Cursor
	if t == "all" || t == "cursor" {
		installTarget("Cursor (User)", filepath.Join(home, ".cursor", "mcp.json"))
		if _, err := os.Stat(".cursor"); err == nil {
			installTarget("Cursor (Workspace)", filepath.Join(".cursor", "mcp.json"))
		}
	}

	// Gemini / Antigravity
	if t == "all" || t == "gemini" || t == "antigravity" {
		installTarget("Google Antigravity / Gemini", filepath.Join(home, ".gemini", "config", "mcp_config.json"))
		antiIdeDir := filepath.Join(home, ".gemini", "antigravity-ide")
		if info, err := os.Stat(antiIdeDir); err == nil && info.IsDir() {
			installTarget("Antigravity IDE", filepath.Join(antiIdeDir, "mcp_config.json"))
		}
	}

	// VS Code / Cline / Roo Code
	if t == "all" || t == "vscode" || t == "cline" || t == "roo" {
		installWith(mergeVSCodeMCPConfig, "VS Code (Workspace)", filepath.Join(".vscode", "mcp.json"))
		rooStorageDir := filepath.Join(home, ".config", "Code", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings")
		if info, err := os.Stat(rooStorageDir); err == nil && info.IsDir() {
			installTarget("Roo Code", filepath.Join(rooStorageDir, "cline_mcp_settings.json"))
		}
	}

	// OpenCode
	if t == "all" || t == "opencode" {
		openCodeDir := filepath.Join(home, ".config", "opencode")
		_ = os.MkdirAll(openCodeDir, 0o755)
		openCodeConfigPath := filepath.Join(openCodeDir, "opencode.json")
		if err := patchOpenCodeMCPServer(openCodeConfigPath, *serverName, gleannBin, []string{"mcp", "--clean-names"}, false); err != nil {
			fmt.Printf("  ✗ OpenCode (%s): %v\n", openCodeConfigPath, err)
		} else {
			fmt.Printf("  ✓ OpenCode: %s\n", openCodeConfigPath)
			configured++
		}
		globalAgentsPath := filepath.Join(openCodeDir, "AGENTS.md")
		if err := upsertAgentsSection(os.Stdout, os.Stdout, globalAgentsPath, agentsMDSection); err == nil {
			fmt.Printf("  ✓ OpenCode (Global AGENTS.md): %s\n", globalAgentsPath)
		}
	}

	fmt.Printf("\nDone! Configured %d MCP target(s).\n", configured)
	fmt.Printf("AI agents can now connect to gleann for AST code graphs, long-term memory, and hybrid search.\n")
}

// MergeMCPServerConfig reads an MCP config file, merges the gleann server entry into "mcpServers", and writes it back.
func MergeMCPServerConfig(filePath, serverName, binPath string, args []string) error {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating directory %s: %w", dir, err)
	}

	var root map[string]any
	data, err := os.ReadFile(filePath)
	if err == nil && len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			// If file exists but is invalid JSON, preserve a backup
			_ = os.WriteFile(filePath+".bak", data, 0o644)
			root = make(map[string]any)
		}
	} else {
		root = make(map[string]any)
	}

	mcpServers, ok := root["mcpServers"].(map[string]any)
	if !ok || mcpServers == nil {
		mcpServers = make(map[string]any)
		root["mcpServers"] = mcpServers
	}

	serverEntry := map[string]any{
		"command": binPath,
		"args":    args,
	}
	mcpServers[serverName] = serverEntry
	return writeMCPConfig(filePath, root)
}

// mergeVSCodeMCPConfig writes the gleann entry of a .vscode/mcp.json. VS Code
// reads the servers from "servers", each with a "type"; an entry that older
// versions of gleann left under "mcpServers" is moved there. Everything else in
// the file stays. A file that is not plain JSON (VS Code users may have comments
// in it) is refused and left unchanged.
func mergeVSCodeMCPConfig(filePath, serverName, binPath string, args []string) error {
	root := map[string]any{}
	data, err := os.ReadFile(filePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("not plain JSON, left unchanged; add the server by hand: %w", err)
		}
		if root == nil { // the file holds only null
			root = map[string]any{}
		}
	}
	servers, ok := root["servers"].(map[string]any)
	if !ok {
		if root["servers"] != nil {
			return fmt.Errorf("\"servers\" is not an object, left unchanged")
		}
		servers = map[string]any{}
		root["servers"] = servers
	}
	entry, _ := servers[serverName].(map[string]any)
	if old, ok := root["mcpServers"].(map[string]any); ok {
		if oldEntry, ok := old[serverName].(map[string]any); ok && entry == nil {
			entry = oldEntry
		}
		delete(old, serverName)
		if len(old) == 0 {
			delete(root, "mcpServers")
		}
	}
	if entry == nil {
		entry = map[string]any{}
	}
	delete(entry, "url") // of a remote server entry
	delete(entry, "headers")
	entry["type"], entry["command"], entry["args"] = "stdio", binPath, args
	servers[serverName] = entry

	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return fmt.Errorf("creating directory %s: %w", filepath.Dir(filePath), err)
	}
	return writeMCPConfig(filePath, root)
}

// writeMCPConfig replaces filePath with root as JSON, keeping its mode.
func writeMCPConfig(filePath string, root map[string]any) error {
	dir := filepath.Dir(filePath)
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling JSON: %w", err)
	}
	out = append(out, '\n')

	perm := os.FileMode(0o600)
	if fi, serr := os.Stat(filePath); serr == nil {
		perm = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".mcp-*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, filePath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
