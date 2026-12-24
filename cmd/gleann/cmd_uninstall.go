package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/tevfik/gleann/internal/tui"
)

// runUninstall removes the installed binary and data; a seam for tests.
var runUninstall = tui.RunUninstall

func cmdUninstall(args []string) {
	rejectUnknownFlags("uninstall", args, uninstallFlags)
	if wantsHelpIn(args, uninstallFlags) {
		printUninstallUsage()
		return
	}

	removeAll := hasFlag(args, "--all") || hasFlag(args, "--purge") || hasFlag(args, "--data")
	autoConfirm := hasFlag(args, "--yes") || hasFlag(args, "-y")

	// GLEANN_CONFIG_DIR may name any directory: show the real one, and stop
	// before the binary is removed when its data must not be deleted.
	dataDir := tui.DataDir()
	if removeAll {
		if err := tui.CheckDataDir(dataDir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "error: nothing was removed: %v\n", err)
			fmt.Fprintf(os.Stderr, "Delete what you do not need in %s by hand, then run gleann uninstall without --all.\n", dataDir)
			exitFunc(1)
			return
		}
	}

	if !autoConfirm {
		if removeAll {
			fmt.Println("⚠️  WARNING: This will permanently remove the gleann binary, shell completions,")
			fmt.Printf("   and ALL data, configuration, indexes, and long-term memory in %s.\n", dataDir)
		} else {
			fmt.Println("This will remove the gleann binary and shell completions from your system.")
			fmt.Printf("(Configuration and indexes in %s will be kept. Use --all to remove everything.)\n", dataDir)
		}
		fmt.Print("Proceed with uninstall? [y/N]: ")
		reader := bufio.NewReader(os.Stdin)
		input, _ := reader.ReadString('\n')
		input = strings.TrimSpace(strings.ToLower(input))
		if input != "y" && input != "yes" {
			fmt.Println("Uninstall cancelled.")
			return
		}
	}

	runUninstall(removeAll)
}

func printUninstallUsage() {
	fmt.Print(`Usage: gleann uninstall [flags]

Uninstall gleann binary, shell completions, and optionally configuration and data.

Flags:
  --all, --purge, --data   Remove everything: binary, completions, config & indexes (~/.gleann,
                           or GLEANN_CONFIG_DIR when it holds only gleann files)
  -y, --yes                Skip confirmation prompt
  -h, --help               Show this help message

Examples:
  gleann uninstall          # Remove binary and shell completions (keeps data)
  gleann uninstall --all    # Complete removal including ~/.gleann
`)
}
