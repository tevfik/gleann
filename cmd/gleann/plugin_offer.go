package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// Seams for tests: the terminal, the answers and the commands that are run.
var (
	canPrompt   = func() bool { return isInputTTY() && isOutputTTY() }
	promptInput = bufio.NewReader(os.Stdin)
	runVisible  = func(args []string) error {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}
	loadPluginRegistry = gleann.LoadPlugins
	missingPluginTools = gleann.MissingPluginTools
)

// confirm asks a yes/no question; only a typed y or yes counts.
func confirm(question string) bool {
	fmt.Printf("%s [y/N] ", question)
	line, _ := promptInput.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

// offerPluginTools names the external programs an installed plugin lacks and,
// on a terminal, runs the command that installs each one after a yes.
func offerPluginTools(name string) {
	reg, err := loadPluginRegistry()
	if err != nil {
		return
	}
	bin := gleann.PluginBinary(reg, name)
	if bin == "" {
		return
	}
	for _, t := range missingPluginTools(bin) {
		fmt.Printf("⚠  %s is not installed. %s needs it for %s.\n   %s\n", t.Name, name, t.NeededFor, t.Hint())
		if len(t.Install) == 0 || !canPrompt() || !confirm("   Run this command now?") {
			continue
		}
		if err := runVisible(t.Install); err != nil {
			fmt.Fprintf(os.Stderr, "   ✗ %v; run it yourself: %s\n", err, t.Hint())
			continue
		}
		fmt.Printf("   ✓ %s installed\n", t.Name)
	}
}

// pluginOffers says what the catalog plugins add, in the words of a user.
var pluginOffers = []struct{ name, short, adds string }{
	{"gleann-plugin-docs", "docs", "PDF, Office and scanned documents"},
	{"gleann-plugin-sound", "sound", "audio and video recordings"},
}

// offerPlugins ends the setup: it offers the plugins that are not installed
// (with their models) and names programs that installed ones lack. Without a
// terminal it only prints the commands.
func offerPlugins(ask bool) {
	reg, err := loadPluginRegistry()
	if err != nil { // damaged plugins.json: `gleann doctor` reports it
		return
	}
	have := map[string]bool{}
	for _, p := range reg.Plugins {
		have[p.Name] = true
	}
	for _, o := range pluginOffers {
		switch {
		case have[o.name]:
			offerPluginTools(o.name)
		case ask && canPrompt():
			if confirm(fmt.Sprintf("🔌 Index %s too? This installs %s and its models.", o.adds, o.name)) {
				pluginInstall([]string{o.short})
			} else {
				fmt.Printf("   Later: gleann plugin install %s\n", o.short)
			}
		default:
			fmt.Printf("🔌 To index %s: gleann plugin install %s\n", o.adds, o.short)
		}
	}
}
