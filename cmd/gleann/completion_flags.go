package main

import "github.com/tevfik/gleann/internal/tui"

// The shell completions offer the flags the commands check their arguments
// with, so a new flag is completed without a second list.
func init() {
	for name, fs := range map[string]flagSet{
		"search": searchFlags, "ask": askFlags, "chat": chatFlags, "def": defFlags, "serve": serveFlags,
		"tasks": tasksFlags, "benchmark": benchFlags, "agents": agentsFlags, "setup": setupFlags,
		"install": installFlags, "uninstall": uninstallFlags, "update": updateFlags,
		"mcp": mcpFlags, "mcp install": mcpInstallFlags, "multimodal analyze": configFlags,
	} {
		tui.CompletionFlags[name] = fs
	}
	for cmd, sets := range completionSubcommands {
		for sub, fs := range sets {
			tui.CompletionFlags[cmd+" "+sub] = fs
		}
	}
}

// completionSubcommands are the commands whose subcommands have their own flags.
var completionSubcommands = map[string]map[string]flagSet{
	"index": indexFlagSets, "graph": graphFlagSets, "memory": memoryFlagSets, "doc": docFlagSets,
	"service": serviceFlagSets, "token": tokenFlagSets, "plugin": pluginFlagSets, "config": configSubFlagSets,
}
