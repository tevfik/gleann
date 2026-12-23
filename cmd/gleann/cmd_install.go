package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/tevfik/gleann/internal/tui"
)

var installProjectScoped bool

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

// positionalPlatform returns the first bare argument, the platform's name,
// skipping flag values such as `--dir <path>`. A name that is no platform is
// returned as well, for the caller to refuse.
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
		if a != "uninstall" {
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
  --project           Write claude/gemini/copilot files into the project (cwd or
                      --dir) instead of ~/.claude, ~/.gemini and ~/.copilot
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
