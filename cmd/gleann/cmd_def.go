package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// defKinds are the symbol kinds the code chunkers and the definition search
// give a symbol; which of them occur depends on the language.
var defKinds = []string{
	"function", "method", "struct", "class", "interface", "type", "enum", "trait", "impl", "protocol",
	"constructor", "property", "object", "macro", "module", "namespace", "component", "declaration",
	"const", "var", "val", "symbol",
}

func printDefUsage() {
	fmt.Println(`Usage: gleann def [<index>] <symbol> [options]

Find where a symbol is defined (Go-to-Definition, no whole-file dumps).

Arguments:
  <symbol>               Symbol name or identifier (e.g. TokenManager, calculateMetrics)

Options:
  --index <name>         Index name to search (default: the index of this directory, or the only one)
  -k <N>                 Maximum number of definitions to return (default: 5, or up to 20 with exactly that name)
  --kind <kind>          Filter by symbol kind (function, method, struct, class, interface, type)
  --json                 Output raw JSON response
  -h, --help             Show this help message

Examples:
  gleann def TokenManager
  gleann def calculateMetrics --kind function
  gleann def Engine --json`)
}

func cmdDef(args []string) {
	rejectUnknownFlags("def", args, defFlags)
	if len(args) < 1 || wantsHelpIn(args, defFlags) {
		printDefUsage()
		if wantsHelpIn(args, defFlags) {
			return
		}
		exitFunc(1)
	}

	var symbol string
	indexName := getFlag(args, "--index")
	kind := getFlag(args, "--kind")
	asJSON := hasFlag(args, "--json")
	topK := 0

	if n, ok := numberFlag(args, "-k", 1); ok {
		topK = n
	} else if args[len(args)-1] == "-k" {
		fmt.Fprintln(os.Stderr, "error: -k needs a value")
		exitFunc(2)
	}
	if kind != "" && !slices.Contains(defKinds, strings.ToLower(kind)) {
		fmt.Fprintf(os.Stderr, "error: unknown --kind %q (use one of: %s)\n", kind, strings.Join(defKinds, ", "))
		exitFunc(2)
	}

	// First positional non-flag argument is the symbol (skip flag values).
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			if (a == "--index" || a == "--kind" || a == "-k" || a == "--host" || a == "--index-dir" || a == "--model" || a == "--provider") && i+1 < len(args) {
				i++
			}
			continue
		}
		positional = append(positional, a)
	}

	switch {
	case len(positional) == 1:
		symbol = positional[0]
	case len(positional) == 2 && indexName == "": // as in "gleann search <index> <query>"
		indexName, symbol = positional[0], positional[1]
	case len(positional) == 0:
		fmt.Fprintln(os.Stderr, "error: symbol argument is required")
		printDefUsage()
		exitFunc(1)
	default:
		fmt.Fprintf(os.Stderr, "error: one symbol is expected, got: %s\n", strings.Join(positional, " "))
		exitFunc(2)
	}

	config := getConfig(args)
	applySavedConfig(&config, args)
	if config.EmbeddingProvider == "llamacpp" {
		_ = initLlamaCPPQuiet(context.Background(), &config, true)
	}
	config.EmbedderResolver = defaultEmbedderResolver(config)

	// Auto-resolve index if not specified
	if indexName == "" {
		indexes, err := gleann.ListIndexes(config.IndexDir)
		if err != nil || len(indexes) == 0 {
			fmt.Fprintln(os.Stderr, "error: no index found. Build an index first with: gleann index build <name> --docs <dir>")
			exitFunc(1)
		}
		indexName = defaultIndex(indexes)
		if indexName == "" {
			var names []string
			for _, m := range indexes {
				names = append(names, m.Name)
			}
			fmt.Fprintf(os.Stderr, "error: several indexes exist (%s) and none belongs to this directory alone: pass --index <name>\n", strings.Join(names, ", "))
			exitFunc(1)
		}
	}

	embedder := newEmbedder(config)
	searcher := gleann.NewSearcher(config, embedder)
	ctx := context.Background()

	if err := searcher.Load(ctx, indexName); err != nil {
		fmt.Fprintf(os.Stderr, "error loading index %q: %v\n", indexName, err)
		exitFunc(1)
	}
	defer searcher.Close()

	rootDir := config.IndexDir
	if meta, merr := gleann.GetIndexMeta(config.IndexDir, indexName); merr == nil && meta.SourceDir != "" {
		rootDir = meta.SourceDir
	}
	opts := gleann.DefinitionOptions{
		TopK:    topK,
		Kind:    kind,
		RootDir: rootDir,
	}

	defs, err := gleann.FindDefinitions(ctx, searcher, symbol, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error finding definitions: %v\n", err)
		exitFunc(1)
	}

	if asJSON {
		if defs == nil {
			defs = []gleann.DefinitionResult{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(defs)
		return
	}

	if len(defs) == 0 {
		fmt.Printf("No definition found for symbol %q in index %q.\n", symbol, indexName)
		if db := searcher.GraphDB(); db != nil {
			if similar := gleann.SimilarSymbols(db, symbol); len(similar) > 0 {
				fmt.Fprintln(os.Stderr, "Did you mean:")
				for _, s := range similar {
					fmt.Fprintf(os.Stderr, "  %s (%s, %s:%d)\n", s.Name, s.Kind, s.File, s.Line)
				}
			}
		} else {
			fmt.Fprintf(os.Stderr, "Index %q has no code graph, so only its text was searched. Add the graph with: gleann index sync %s --graph\n", indexName, hintArg(indexName))
		}
		return
	}

	fmt.Print(gleann.FormatDefinitions(defs))
}

// hintArg writes a name into a suggested command, quoted if it has spaces.
func hintArg(name string) string {
	if strings.ContainsAny(name, " \t") {
		return strconv.Quote(name)
	}
	return name
}
