package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/autosetup"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// cmdSetup is the unified setup command for Gleann.
// It handles the interactive TUI wizard by default.
// Use `gleann setup --auto` for zero-friction onboarding (detect → confirm → index).
func cmdSetup(args []string) {
	if wantsHelpIn(args, setupFlags) {
		printSetupUsage()
		return
	}
	rejectUnknownFlags("setup", args, setupFlags)
	// ── Check if user wants zero-friction onboarding ───────────────────
	if hasFlag(args, "--auto") || hasFlag(args, "--quick") {
		runAutoSetup(args)
		return
	}

	// ── Backward compatibility checks ──────────────────────────────────
	if hasFlag(args, "--check") {
		if tui.CheckSetup() {
			exitFunc(0)
		}
		exitFunc(1)
	}

	if hasFlag(args, "--bootstrap") {
		host := getFlag(args, "--host")
		codeModel := getFlag(args, "--code-model")
		if codeModel == "" {
			codeModel = getFlag(args, "--code-embedding-model")
		}
		codeProvider := getFlag(args, "--code-provider")
		if codeProvider == "" {
			codeProvider = getFlag(args, "--code-embedding-provider")
		}
		docModel := getFlag(args, "--doc-model")
		if docModel == "" {
			docModel = getFlag(args, "--docs-model")
		}
		if docModel == "" {
			docModel = getFlag(args, "--doc-embedding-model")
		}
		docProvider := getFlag(args, "--doc-provider")
		if docProvider == "" {
			docProvider = getFlag(args, "--docs-provider")
		}
		if docProvider == "" {
			docProvider = getFlag(args, "--doc-embedding-provider")
		}
		_, err := tui.Bootstrap(tui.BootstrapOptions{
			OllamaHost:   host,
			OllamaAPIKey: getFlag(args, "--ollama-api-key"),
			Provider:     getFlag(args, "--provider"),
			Model:        getFlag(args, "--model"),
			LLMProvider:  getFlag(args, "--llm-provider"),
			LLMModel:     getFlag(args, "--llm-model"),
			CodeModel:    codeModel,
			DocModel:     docModel,
			CodeProvider: codeProvider,
			DocProvider:  docProvider,
			Force:        hasFlag(args, "--force"),
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		return
	}

	// ── Interactive TUI wizard (default) ───────────────────────────────
	for {
		result, openPlugins, err := tui.RunOnboardWithPlugins()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		if result == nil {
			fmt.Println("Setup cancelled.")
			return
		}
		if openPlugins {
			// Save config so far, then open plugin manager.
			if result.Completed {
				if err := tui.SaveSetup(*result); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: could not save config: %v\n", err)
				}
			}
			tui.RunPlugins()
			continue // return to setup after plugins
		}
		if result.Uninstall {
			tui.RunInstall(result)
			return
		}
		if err := tui.SaveSetup(*result); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save config: %v\n", err)
		}
		fmt.Println("✅ Configuration saved to ~/.gleann/config.json")
		tui.PrintSetupResult(os.Stdout, *result)
		tui.RunInstall(result)
		offerPlugins(true)
		return
	}
}

// runAutoSetup is the zero-friction unified onboarding logic.
func runAutoSetup(args []string) {
	fmt.Println("gleann setup --auto — zero to working in 90 seconds")
	fmt.Println()

	autoConfirm := hasFlag(args, "--yes") || hasFlag(args, "-y")

	// ── Step 1: Detect configuration ───────────────────────────────────
	ollamaHost := getFlag(args, "--host")
	ollamaKey := getFlag(args, "--ollama-api-key")
	autosetup.SetOllamaAPIKey(ollamaKey)
	dc := autosetup.DetectAll(ollamaHost, true) // prefer smaller models
	dc.OllamaAPIKey = ollamaKey

	codeModel := getFlag(args, "--code-model")
	if codeModel == "" {
		codeModel = getFlag(args, "--code-embedding-model")
	}
	docModel := getFlag(args, "--doc-model")
	if docModel == "" {
		docModel = getFlag(args, "--docs-model")
	}
	if docModel == "" {
		docModel = getFlag(args, "--doc-embedding-model")
	}
	if codeModel != "" {
		dc.CodeEmbeddingModel = codeModel
	}
	if docModel != "" {
		dc.DocEmbeddingModel = docModel
	}
	if v := getFlag(args, "--model"); v != "" {
		dc.EmbeddingModel = v
	}
	if v := getFlag(args, "--llm-model"); v != "" {
		dc.LLMModel = v
	}

	if !dc.OllamaRunning {
		fmt.Println("⚠  Ollama is not running. Start it with: ollama serve")
		fmt.Println("   Then retry: gleann setup --auto")
		fmt.Println()
		fmt.Println("   Don't have Ollama? Install: https://ollama.com/download")
		// T1: no background download — show the same actionable guidance
		// the other first-run paths persist as setup_notice.
		fmt.Println(autosetup.NoOllamaGuidance())
		exitFunc(1)
	}

	// ── Step 2: Show detected config and ask for confirmation ──────────
	fmt.Print(autosetup.FormatDetectedConfig(dc))
	fmt.Println()

	if !autoConfirm {
		// Saving the config and pulling models needs an explicit yes: only
		// a typed "y" or "yes" counts. EOF, an empty line or a closed stdin
		// (CI, pipes, agents) mean no.
		fmt.Print("Type y to accept and download any missing models → ")
		reader := bufio.NewReader(os.Stdin)
		input, _ := reader.ReadString('\n')
		input = strings.TrimSpace(strings.ToLower(input))

		switch input {
		case "y", "yes":
			// Continue
		case "e", "a":
			fmt.Println("Run 'gleann setup' for the full advanced wizard.")
			exitFunc(0)
		case "":
			fmt.Println()
			fmt.Println("No confirmation received (empty answer or non-interactive stdin): nothing was saved or downloaded.")
			fmt.Println("Re-run and type y, or pass --yes (-y) to confirm non-interactively.")
			exitFunc(1)
		default:
			fmt.Println("Cancelled.")
			exitFunc(0)
		}
	}

	// ── Step 3: Save configuration ─────────────────────────────────────
	if err := autosetup.ApplyDetectedConfig(dc); err != nil {
		fmt.Fprintf(os.Stderr, "error saving config: %v\n", err)
		exitFunc(1)
	}
	fmt.Println("✓ Configuration saved")

	// ── Step 4: Ensure models are available ────────────────────────────
	fmt.Println("\nChecking models...")
	pulled, err := autosetup.EnsureModels(dc.OllamaHost, false, dc.EmbeddingModel, dc.LLMModel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		fmt.Println("You can manually install models with: ollama pull <model-name>")
		exitFunc(1)
	}
	if len(pulled) > 0 {
		fmt.Printf("✓ Pulled %d model(s)\n", len(pulled))
	} else {
		fmt.Println("✓ All models available")
	}

	// ── Step 5: Build index for current directory ──────────────────────
	docsDir := getFlag(args, "--docs")
	if docsDir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		docsDir = cwd
	}
	docsDir = tui.ExpandPath(docsDir)
	absDir, err := filepath.Abs(docsDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}
	if why := broadDocsTarget(absDir); why != "" {
		fmt.Fprintf(os.Stderr, "error: refusing to auto-index %s (%s); pass --docs <project-dir>\n", absDir, why)
		exitFunc(2)
	}

	indexName := getFlag(args, "--name")
	if indexName == "" {
		indexName = filepath.Base(absDir)
		indexName = strings.ToLower(indexName)
		indexName = strings.NewReplacer(" ", "-", ".", "-").Replace(indexName)
	}
	buildGraph := hasFlag(args, "--graph")

	fmt.Printf("\nBuilding index %q from %s...\n", indexName, absDir)

	config := getConfig(args)
	applySavedConfig(&config, args)
	applyRAGIngestionEnv(config)

	existing, _ := gleann.ListIndexes(config.IndexDir)
	for _, m := range existing {
		if m.Name == indexName {
			fmt.Printf("Index %q already exists (%d passages). Skipping build.\n", indexName, m.NumPassages)
			printNextSteps(indexName)
			return
		}
	}

	if err := initLlamaCPPQuiet(context.Background(), &config, hasFlag(args, "--quiet")); err != nil {
		fmt.Fprintf(os.Stderr, "error initializing llamacpp: %v\n", err)
		exitFunc(1)
	}

	start := time.Now()
	opts := indexing.BuildOptions{
		Options:     stdOptions(config, IndexModeAll, false, hasFlag(args, "--include-submodules")),
		Name:        indexName,
		DocsDir:     absDir,
		Graph:       buildGraph,
		GraphReport: buildGraph,
	}
	res, err := indexing.Build(context.Background(), opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error building index: %v\n", err)
		exitFunc(1)
	}
	elapsed := time.Since(start)
	fmt.Printf("  ✅ Done — %d passages indexed in %s\n", res.Chunks, elapsed.Round(time.Millisecond))

	agentsPath := filepath.Join(absDir, "AGENTS.md")
	content := getAgentsMDContent(indexName)
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err == nil {
		fmt.Printf("  🤖 AGENTS.md automatically generated/updated in %s\n", agentsPath)
	}

	fmt.Println()
	printNextSteps(indexName)
}

func printNextSteps(indexName string) {
	fmt.Println("━━━ What's next? ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
	fmt.Println()
	fmt.Println("  Connect to an AI editor:")
	fmt.Println("    gleann install            # Auto-detect & configure your IDE")
	fmt.Println()
	fmt.Println("  Start the server (background):")
	fmt.Println("    gleann service start      # Runs on 127.0.0.1:8081")
	fmt.Println("    gleann service install    # Auto-start on login")
	fmt.Println()
	fmt.Println("  Use the MCP server (for Claude Code, Cursor, etc.):")
	fmt.Println("    gleann mcp                # Starts MCP on stdio")
	fmt.Println()
	fmt.Println("  Interactive chat:")
	fmt.Printf("    gleann chat %s\n", indexName)
	fmt.Println()
	fmt.Println("  Customize settings:")
	fmt.Println("    gleann setup              # Full configuration wizard")
	fmt.Println("    gleann doctor             # Health check")
	fmt.Println()
	offerPlugins(false)
}

// printSetupUsage prints the help of `gleann setup`.
func printSetupUsage() {
	fmt.Println(`Usage: gleann setup [flags]

Interactive onboarding wizard (models, providers, first index).

Flags:
  --auto               Zero-friction onboarding: detect, confirm, index the current directory
  --quick              Alias for --auto
  --check              Exit 0 when setup is complete, 1 otherwise
  --bootstrap          Write a default configuration without the wizard (detects Ollama;
                       honours --model, --provider, --llm-model, --llm-provider,
                       --code-model, --code-provider, --doc-model, --doc-provider,
                       --host, --ollama-api-key)
  --force              With --bootstrap: replace a completed configuration
                       (otherwise it is refused; the old file is kept as config.json.bak)
  --yes, -y            Confirm without asking (with --auto): save the config and download missing models. Without it, only a typed y or yes confirms; EOF or an empty answer exits 1
  --docs <dir>         Directory to index (with --auto; default: current directory)
  --name <name>        Index name (with --auto; default: the directory name)
  --graph              Also build the code graph (with --auto)
  --include-submodules Also index Git submodule directories (with --auto)
  --host <url>         Ollama server URL
  --ollama-api-key <k> Optional Ollama API key
  --model, --provider, --code-model, --doc-model, --index-dir ...
                       Embedding settings shared with gleann index build
                       (--bootstrap and --auto read the model, provider and host ones)
  -h, --help           Show this help message`)
}
