package tui

import (
	"fmt"
	"sort"
	"strings"
)

// CompletionCommand is a command the shell completion scripts offer.
type CompletionCommand struct {
	Name, Description string
	// Subcommands are the words that can follow the command.
	Subcommands []string
	// TakesIndex: the command's first argument is an index name.
	TakesIndex bool
	// SubTakesIndex are the subcommands whose first argument is an index name.
	SubTakesIndex []string
}

// CompletionCommands is the source of the three completion scripts. A test in
// cmd/gleann compares it with the commands gleann really has. Descriptions
// must be free of quotes and colons (they are pasted into shell code).
var CompletionCommands = []CompletionCommand{
	{Name: "index", Description: "Build and manage indexes",
		Subcommands:   []string{"build", "ingest", "sync", "watch", "list", "info", "tag", "set", "storage", "compact", "repair", "rebuild", "migrate", "remove"},
		SubTakesIndex: []string{"ingest", "sync", "watch", "info", "tag", "set", "storage", "compact", "repair", "rebuild", "migrate", "remove"}},
	{Name: "search", Description: "Search an index", TakesIndex: true},
	{Name: "def", Description: "Find where a symbol is defined"},
	{Name: "doc", Description: "Read and describe indexed documents and recordings", Subcommands: []string{"list", "info", "read"}},
	{Name: "ask", Description: "Ask a question about an index", TakesIndex: true},
	{Name: "chat", Description: "Interactive chat", TakesIndex: true},
	{Name: "graph", Description: "Query the code graph",
		Subcommands: []string{"deps", "callers", "explain", "path", "query", "viz", "report", "communities", "export", "wiki", "hook", "map", "risk", "toc", "build", "stats"}},
	{Name: "memory", Description: "Long-term memory",
		Subcommands: []string{"remember", "add", "forget", "list", "search", "clear", "stats", "summarize", "prune", "compact", "context", "maintain", "export", "import", "import-graph", "reflect", "failure"}},
	{Name: "serve", Description: "Start the REST API and web UI server"},
	{Name: "token", Description: "Manage API bearer tokens", Subcommands: []string{"create", "list", "revoke", "rotate", "show"}},
	{Name: "mcp", Description: "Start the MCP server (stdio)", Subcommands: []string{"install"}},
	{Name: "multimodal", Description: "Analyze media files with a multimodal model", Subcommands: []string{"analyze"}},
	{Name: "tui", Description: "Interactive terminal menu"},
	{Name: "agents", Description: "Generate or print AGENTS.md", Subcommands: []string{"dump"}},
	{Name: "plugin", Description: "Install, update, remove and list plugins", Subcommands: []string{"list", "install", "update", "remove", "info", "models"}},
	{Name: "models", Description: "Local GGUF models", Subcommands: []string{"list", "download"}},
	{Name: "setup", Description: "Configuration wizard"},
	{Name: "config", Description: "Show and change the configuration", Subcommands: []string{"show", "path", "edit", "validate", "get", "set"}},
	{Name: "install", Description: "Install the binary or set up AI tools"},
	{Name: "uninstall", Description: "Remove gleann"},
	{Name: "update", Description: "Update gleann to the latest release"},
	{Name: "service", Description: "Manage the background service", Subcommands: []string{"install", "uninstall", "start", "stop", "restart", "status", "logs"}},
	{Name: "doctor", Description: "System health check"},
	{Name: "tasks", Description: "Background tasks of a running server"},
	{Name: "benchmark", Description: "Retrieval and token reduction benchmarks"},
	{Name: "tokens", Description: "Token savings report"},
	{Name: "completion", Description: "Print a shell completion script", Subcommands: []string{"bash", "zsh", "fish"}},
	{Name: "version", Description: "Show the version"},
	{Name: "help", Description: "Show help"},
}

// CompletionFlags holds the flags of a command ("search") or subcommand
// ("index build"); the value tells whether the flag takes a value. cmd/gleann
// fills it from the tables its commands check their flags with.
var CompletionFlags = map[string]map[string]bool{}

// completionValues are the fixed values of a flag, wherever it is used.
var completionValues = map[string]string{
	"--provider":      "ollama openai llamacpp gemini native eif bitllm",
	"--code-provider": "ollama openai llamacpp gemini native eif bitllm",
	"--doc-provider":  "ollama openai llamacpp gemini native eif bitllm",
	"--llm-provider":  "ollama openai anthropic llamacpp eif bitllm",
	"--backend":       "hnsw auto flat diskann",
	"--metric":        "l2 cosine ip",
	"--storage":       "store recompute",
	"--fusion":        "rrf convex",
}

// completionDirs and completionFiles are flags whose value is a path.
var (
	completionDirs  = []string{"--docs", "--index-dir", "--dir"}
	completionFiles = []string{"--output", "--bin", "--files", "--attach", "--image", "--tasks"}
)

// completionFlagKeys returns the keys of CompletionFlags in a fixed order.
func completionFlagKeys() []string {
	keys := make([]string, 0, len(CompletionFlags))
	for k := range CompletionFlags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// completionFlagNames returns the flags of key, all of them or only those that
// do (or do not) take a value.
func completionFlagNames(key string, keep func(takesValue bool) bool) []string {
	var names []string
	for name, takesValue := range CompletionFlags[key] {
		if strings.HasPrefix(name, "--") && (keep == nil || keep(takesValue)) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func completionValueFlags() []string {
	names := make([]string, 0, len(completionValues))
	for k := range completionValues {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// indexCommands returns the "cmd" and "cmd sub" words after which an index
// name comes.
func indexCommands() (cmds, subs []string) {
	for _, c := range CompletionCommands {
		if c.TakesIndex {
			cmds = append(cmds, c.Name)
		}
		for _, s := range c.SubTakesIndex {
			subs = append(subs, c.Name+" "+s)
		}
	}
	return cmds, subs
}

// quoteAll quotes words that contain a space, for a shell case pattern.
func quoteAll(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = `"` + w + `"`
	}
	return out
}

// completionCases writes the case branches bash and zsh share: the
// subcommands of each command and the flags of each command or subcommand.
// set formats the assignment of a word list to a variable.
func completionCases(b *strings.Builder, set func(name string, words []string) string) {
	b.WriteString("    case \"$cmd\" in\n")
	for _, c := range CompletionCommands {
		if len(c.Subcommands) > 0 {
			fmt.Fprintf(b, "        %s) %s ;;\n", c.Name, set("subs", c.Subcommands))
		}
	}
	b.WriteString("    esac\n    case \"$cmd $sub\" in\n")
	keys := completionFlagKeys()
	for _, k := range keys {
		if strings.Contains(k, " ") {
			fmt.Fprintf(b, "        \"%s\") %s ;;\n", k, set("flags", completionFlagNames(k, nil)))
		}
	}
	for _, k := range keys {
		if !strings.Contains(k, " ") {
			fmt.Fprintf(b, "        \"%s \"*) %s ;;\n", k, set("flags", completionFlagNames(k, nil)))
		}
	}
	b.WriteString("    esac\n")
}

// BashCompletion returns the bash completion script content.
func BashCompletion() string {
	var b strings.Builder
	names := make([]string, len(CompletionCommands))
	for i, c := range CompletionCommands {
		names[i] = c.Name
	}
	b.WriteString(`# gleann bash completion
# Install: source <(gleann completion bash)
# Or: copy to ~/.local/share/bash-completion/completions/gleann

_gleann_indexes() {
    local index_dir="${GLEANN_INDEX_DIR:-$HOME/.gleann/indexes}"
    if [[ -d "$index_dir" ]]; then
        find "$index_dir" -mindepth 1 -maxdepth 1 -type d -exec basename {} \; 2>/dev/null | grep -v "^[-.]"
    fi
}

_gleann() {
    local cur prev words cword
    if type _init_completion &>/dev/null; then
        _init_completion || return
    else
        COMPREPLY=()
        cur="${COMP_WORDS[COMP_CWORD]}"
        prev="${COMP_WORDS[COMP_CWORD-1]}"
        words=("${COMP_WORDS[@]}")
        cword=$COMP_CWORD
    fi

`)
	fmt.Fprintf(&b, "    if [[ $cword -eq 1 ]]; then\n        COMPREPLY=($(compgen -W \"%s\" -- \"$cur\"))\n        return\n    fi\n\n", strings.Join(names, " "))
	b.WriteString("    case \"$prev\" in\n        --index) COMPREPLY=($(compgen -W \"$(_gleann_indexes)\" -- \"$cur\")); return ;;\n")
	for _, f := range completionValueFlags() {
		fmt.Fprintf(&b, "        %s) COMPREPLY=($(compgen -W \"%s\" -- \"$cur\")); return ;;\n", f, completionValues[f])
	}
	fmt.Fprintf(&b, "        %s) COMPREPLY=($(compgen -d -- \"$cur\")); return ;;\n", strings.Join(completionDirs, "|"))
	fmt.Fprintf(&b, "        %s) COMPREPLY=($(compgen -f -- \"$cur\")); return ;;\n    esac\n\n", strings.Join(completionFiles, "|"))
	b.WriteString("    local cmd=\"${words[1]}\" sub=\"\" subs=\"\" flags=\"\"\n    [[ $cword -gt 2 ]] && sub=\"${words[2]}\"\n")
	completionCases(&b, func(name string, words []string) string {
		return fmt.Sprintf(`%s="%s"`, name, strings.Join(words, " "))
	})
	cmds, subs := indexCommands()
	fmt.Fprintf(&b, `
    if [[ "$cur" == -* ]]; then
        COMPREPLY=($(compgen -W "$flags --help" -- "$cur"))
    elif [[ $cword -eq 2 && -n "$subs" ]]; then
        COMPREPLY=($(compgen -W "$subs" -- "$cur"))
    elif [[ $cword -eq 2 ]]; then
        case "$cmd" in
            %s) COMPREPLY=($(compgen -W "$(_gleann_indexes)" -- "$cur")) ;;
        esac
    elif [[ $cword -eq 3 ]]; then
        case "$cmd $sub" in
            %s) COMPREPLY=($(compgen -W "$(_gleann_indexes)" -- "$cur")) ;;
        esac
    fi
}

complete -F _gleann gleann
`, strings.Join(cmds, "|"), strings.Join(quoteAll(subs), "|"))
	return b.String()
}

// ZshCompletion returns the zsh completion script content.
func ZshCompletion() string {
	var b strings.Builder
	b.WriteString(`#compdef gleann
# gleann zsh completion

_gleann_indexes() {
    local -a names
    names=("${GLEANN_INDEX_DIR:-$HOME/.gleann/indexes}"/*(N/:t))
    compadd -a names
}

_gleann() {
    local -a commands subs flags
    local cmd="$words[2]" sub="" prev="$words[CURRENT-1]"
    (( CURRENT > 3 )) && sub="$words[3]"
    if (( CURRENT == 2 )); then
        commands=(
`)
	for _, c := range CompletionCommands {
		fmt.Fprintf(&b, "            '%s:%s'\n", c.Name, c.Description)
	}
	b.WriteString("        )\n        _describe 'command' commands\n        return\n    fi\n\n    case \"$prev\" in\n        --index) _gleann_indexes; return ;;\n")
	for _, f := range completionValueFlags() {
		fmt.Fprintf(&b, "        %s) compadd -- %s; return ;;\n", f, completionValues[f])
	}
	fmt.Fprintf(&b, "        %s) _files -/; return ;;\n", strings.Join(completionDirs, "|"))
	fmt.Fprintf(&b, "        %s) _files; return ;;\n    esac\n\n", strings.Join(completionFiles, "|"))
	completionCases(&b, func(name string, words []string) string {
		return fmt.Sprintf("%s=(%s)", name, strings.Join(words, " "))
	})
	cmds, subs := indexCommands()
	fmt.Fprintf(&b, `
    if [[ "$words[CURRENT]" == -* ]]; then
        compadd -- $flags --help
    elif (( CURRENT == 3 && $#subs > 0 )); then
        compadd -- $subs
    elif (( CURRENT == 3 )); then
        case "$cmd" in
            %s) _gleann_indexes ;;
            *) _files ;;
        esac
    elif (( CURRENT == 4 )); then
        case "$cmd $sub" in
            %s) _gleann_indexes ;;
            *) _files ;;
        esac
    else
        _files
    fi
}

# Loaded from fpath the file is the function body; sourced, it registers itself.
if [[ "$funcstack[1]" == "_gleann" ]]; then
    _gleann "$@"
else
    compdef _gleann gleann
fi
`, strings.Join(cmds, "|"), strings.Join(quoteAll(subs), "|"))
	return b.String()
}

// FishCompletion returns the fish completion script content.
func FishCompletion() string {
	var b strings.Builder
	b.WriteString(`# gleann fish completion

# __gleann_at a b: the words after "gleann" start with a b.
function __gleann_at
    set -l words (commandline -opc)
    test (count $words) -gt (count $argv); or return 1
    for i in (seq (count $argv))
        test "$words[(math $i + 1)]" = "$argv[$i]"; or return 1
    end
end

# __gleann_next a b: the words after "gleann" are exactly a b.
function __gleann_next
    test (count (commandline -opc)) -eq (math (count $argv) + 1); and __gleann_at $argv
end

function __gleann_indexes
    set -l dir "$HOME/.gleann/indexes"
    set -q GLEANN_INDEX_DIR; and set dir "$GLEANN_INDEX_DIR"
    test -d "$dir"; and find "$dir" -mindepth 1 -maxdepth 1 -type d -exec basename {} \;
end

# Commands
`)
	for _, c := range CompletionCommands {
		fmt.Fprintf(&b, "complete -c gleann -n __fish_use_subcommand -f -a %s -d '%s'\n", c.Name, c.Description)
	}
	b.WriteString("\n# Subcommands and index names\n")
	for _, c := range CompletionCommands {
		if len(c.Subcommands) > 0 {
			fmt.Fprintf(&b, "complete -c gleann -n '__gleann_next %s' -f -a '%s'\n", c.Name, strings.Join(c.Subcommands, " "))
		}
		if c.TakesIndex {
			fmt.Fprintf(&b, "complete -c gleann -n '__gleann_next %s' -f -a '(__gleann_indexes)'\n", c.Name)
		}
		for _, s := range c.SubTakesIndex {
			fmt.Fprintf(&b, "complete -c gleann -n '__gleann_next %s %s' -f -a '(__gleann_indexes)'\n", c.Name, s)
		}
	}
	b.WriteString("\n# Flags\ncomplete -c gleann -l help -d 'Show help'\n")
	for _, k := range completionFlagKeys() {
		for _, takesValue := range []bool{false, true} {
			names := completionFlagNames(k, func(v bool) bool { return v == takesValue })
			opt := ""
			if takesValue {
				opt = " -r"
			}
			if len(names) > 0 {
				fmt.Fprintf(&b, "for f in %s\n    complete -c gleann -n '__gleann_at %s' -l $f%s\nend\n",
					strings.ReplaceAll(strings.Join(names, " "), "--", ""), k, opt)
			}
		}
	}
	return b.String()
}
