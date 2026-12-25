package main

import (
	"fmt"
	"maps"
	"os"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/tevfik/gleann/internal/editdist"
	"github.com/tevfik/gleann/internal/tui"
	_ "github.com/tevfik/gleann/pkg/backends"
	"github.com/tevfik/gleann/pkg/gleann"
)

// version is set at build time via -ldflags "-X main.version=..."
var version = "dev"

// resolveVersion returns the effective version of the binary.
// When v is "dev", it falls back to debug.ReadBuildInfo().Main.Version
// (e.g. for binaries installed via 'go install ...@vX').
// Local builds ('(devel)' or empty) stay "dev".
func resolveVersion(v string, readInfo func() (*debug.BuildInfo, bool)) string {
	if v != "dev" || readInfo == nil {
		return v
	}
	info, ok := readInfo()
	if !ok || info == nil {
		return v
	}
	mv := info.Main.Version
	if mv == "" || mv == "(devel)" {
		return v
	}
	return mv
}

func init() {
	version = resolveVersion(version, debug.ReadBuildInfo)
	tui.BuildVersion = version
}

func main() {
	gleann.CurrentVersion = version
	defer cleanupLlamaCPP()
	defer gleann.StopStartedPlugins(signalStopGrace) // what a server left running
	if len(os.Args) < 2 {
		printUsage()
		return
	}

	cmd := os.Args[1]
	args := os.Args[2:]
	if cmd == "help" && len(args) > 0 && !strings.HasPrefix(args[0], "-") && args[0] != "help" {
		cmd, args = args[0], append(slices.Clone(args[1:]), "--help") // help search = search --help
	}

	// Switches removed in v1.20 are ignored with a one-line notice.
	gleann.NoticeRemovedEnv(os.Stderr)

	if !configExemptCommands[cmd] {
		requireValidConfig()
	}

	switch cmd {
	case "index":
		cmdIndex(args)
	case "search":
		cmdSearch(args)
	case "def":
		cmdDef(args)
	case "doc":
		cmdDoc(args)
	case "ask":
		cmdAsk(args)
	case "serve":
		cmdServe(args)
	case "token":
		cmdToken(args)
	case "graph":
		cmdGraph(args)
	case "chat":
		cmdChat(args)
	case "memory":
		cmdMemory(args)
	case "mcp":
		cmdMCP(args)
	case "multimodal":
		cmdMultimodal(args)
	case "tui":
		if wantsHelpIn(args, flagSet{}) {
			fmt.Println("Usage: gleann tui\n\nInteractive terminal menu: chat, settings, indexes and plugins. Needs a terminal.")
			return
		}
		rejectUnknownFlags("tui", args, flagSet{})
		cmdTUI()
	case "agents":
		cmdAgents(args)
	case "install":
		cmdInstall(args)
	case "uninstall":
		cmdUninstall(args)
	case "plugin", "plugins":
		cmdPlugin(args)
	case "setup":
		cmdSetup(args)
	case "quickstart", "go":
		fmt.Fprintln(os.Stderr, "Warning: 'gleann go' and 'gleann quickstart' are deprecated.")
		fmt.Fprintln(os.Stderr, "Please use 'gleann setup --auto' for zero-friction onboarding.")
		exitFunc(1)
	case "service":
		cmdService(args)
	case "doctor":
		if wantsHelpIn(args, flagSet{}) {
			fmt.Println("Usage: gleann doctor\n\nCheck configuration, Ollama/provider connectivity, index health, disk space, and plugins.")
			return
		}
		rejectUnknownFlags("doctor", args, flagSet{})
		cmdDoctor()
	case "models":
		cmdModels(args)
	case "tasks":
		cmdTasks(args)
	case "benchmark", "bench":
		cmdBenchmark(args)
	case "tokens":
		cmdTokens(args)
	case "config":
		cmdConfig(args)
	case "completion":
		cmdCompletion(args)
	case "version", "--version", "-v":
		if wantsHelpIn(args, flagSet{}) {
			fmt.Println("Usage: gleann version\n\nPrint the version.")
			return
		}
		rejectUnknownFlags("version", args, flagSet{})
		fmt.Printf("gleann %s\n", version)
	case "update", "upgrade", "self-update":
		cmdUpdate(args)
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		if hint := commandHint(cmd); hint != "" {
			fmt.Fprintf(os.Stderr, "Did you mean \"gleann %s\"?\n", hint)
		}
		fmt.Fprintln(os.Stderr, "Run 'gleann help' for the list of commands.")
		exitFunc(1)
	}
}

// commandHint returns the command a mistyped or shortened one stands for: a
// name close to it, or a subcommand people type without its group.
func commandHint(cmd string) string {
	if sub, ok := map[string]string{
		"build": "index build", "sync": "index sync", "rebuild": "index rebuild", "watch": "index watch",
		"list": "index list", "remove": "index remove", "delete": "index remove",
		"callers": "graph callers", "deps": "graph deps", "explain": "graph explain",
		"remember": "memory remember", "query": "search", "find": "search", "docs": "doc", "server": "serve",
	}[cmd]; ok {
		return sub
	}
	return editdist.Closest(cmd, commandNames, 2)
}

// unknownSubcommand reports a subcommand that does not exist: with the one that
// was probably meant, or else with the usage of the group. It exits.
func unknownSubcommand(message, group, sub string, sets map[string]flagSet, usage func()) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", message, sub)
	hint := map[string]string{
		"index delete": "remove", "index rm": "remove", "index show": "info", "index stats": "info", "index ls": "list",
		"index create": "build", "index add": "build", "index update": "sync",
		"graph dependencies": "deps", "graph impact": "explain", "graph clusters": "communities", "graph hotspots": "risk",
		"memory delete": "forget", "memory remove": "forget", "memory ls": "list",
	}[group+" "+sub]
	if hint == "" {
		hint = editdist.Closest(sub, slices.Sorted(maps.Keys(sets)), 2)
	}
	if hint == "" {
		usage()
	} else {
		fmt.Fprintf(os.Stderr, "Did you mean \"gleann %s %s\"?\nRun 'gleann %s help' for the list.\n", group, hint, group)
	}
	exitFunc(1)
}

// commandNames are the commands of main.
var commandNames = []string{"index", "search", "def", "doc", "ask", "serve", "token", "graph", "chat", "memory", "mcp",
	"multimodal", "tui", "agents", "install", "uninstall", "plugin", "setup", "service", "doctor", "models", "tasks",
	"benchmark", "tokens", "config", "completion", "version", "update", "help"}

func printUsage() {
	fmt.Println(`gleann — High-Performance AI Search, Code Intelligence & Governance

Usage:
  gleann <command> [arguments] [flags]

Core Commands:
  search    [name] <query>     Semantic vector search across an index
  def       <symbol>           Find where a symbol is defined (Go-to-Definition)
  doc       list|info|read     Read and describe indexed PDFs, scans, office files and recordings
  ask       <name> <question>  RAG question-answering with LLM synthesis
  chat      [name]             Interactive terminal chat session
  serve     [--addr 127.0.0.1:8081]  Start REST API & Web UI server (loopback by default)
  token     create|list|revoke|rotate|show   Manage API bearer tokens
  mcp                          Start MCP server (stdio transport for AI agents)
  benchmark [--index <i>]      Run retrieval & token reduction benchmarks

Index Management & Governance:
  index build <name> --docs <dir> [--graph] [--multimodal-model <m>]
                               Index documents or code (optionally with AST graph)
  index sync [name]            Bring an index up to date after files changed
  index rebuild <name>         Build an index again from its directory
  index storage [<name>] [--set store|recompute]
                               Show or switch how vectors are kept (store = fast search, recompute = small index)
  index list [--tag <t>] [--mcp]  List indexes with stats, tags, and MCP status
  index tag  <name> --add/--remove <tag>   Assign governance tags (e.g. work, private)
  index set  <name> [--mcp=true|false] [--desc "..."]
                               Configure MCP visibility and semantic description
  index watch <name> --docs <dir>  Auto-sync and rebuild index on file changes
  index remove <name>          Delete an index and all associated data

Code Intelligence (AST Graph):
  graph deps    <fqn> --index <name>  Show downstream dependencies of a symbol
  graph callers <fqn> --index <name>  Show callers / upstream references
  graph explain <fqn> --index <name>  Full symbol context and blast radius
  graph viz           --index <name>  Generate interactive HTML graph visualization
  graph report        --index <name>  Export comprehensive GRAPH_REPORT.md

Long-term Memory Engine:
  memory remember <text>       Store persistent facts into hierarchical memory
  memory search   <query>      Retrieve relevant memories across all tiers
  memory list [--tier <tier>]  Browse stored memories (short, medium, long)
  memory stats                 Show memory database statistics

Service & Setup:
  setup [--auto]               Interactive setup wizard (or zero-config auto)
  doctor                       System health and dependencies check
  models [list|download <id>]  Local GGUF models (llamacpp/eif) to download
  update    [--check]          Update gleann to the latest GitHub release (plugins: gleann plugin update)
  agents [dump]                Generate or dump AGENTS.md for AI coding agents
  service install|start|status Manage Gleann as a background system service
  install [--user|--system]    Install the binary, or set up MCP/editor integrations (see: gleann install --help)
  uninstall [--all]            Remove the gleann binary, completions, and optionally config/data

Examples:
  # 1. Index source code with call graph
  gleann index build core --docs ./src --graph

  # 2. Tag index and expose to MCP AI agents
  gleann index tag core --add backend --add work
  gleann index set core --mcp=true --desc "Core API server"

  # 3. Search and Ask
  gleann search core "rate limiting middleware" --rerank
  gleann ask core "Explain error handling patterns"

  # 4. Long-term memory
  gleann memory remember "Database migrations run via golang-migrate"
  gleann memory search "migration"

  # 5. Run Web UI and MCP server
  gleann serve
  gleann mcp

Run 'gleann <command> --help' for detailed subcommand flags and options.`)
}
