package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/textcut"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

// The graph subcommands below read through the gleann.GraphDB interface over
// the SQLite code graph of a format-2 index, which is served in every build
// including CGO_ENABLED=0 (RFC 003 step 7, RFC 004 A3).

// openGraphDBForCLI opens the code graph of an index for a CLI query.
func openGraphDBForCLI(config gleann.Config, indexName string) (gleann.GraphDB, error) {
	db, err := gleann.OpenGraphDB(config.IndexDir, indexName)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, gleann.NoCodeGraphError(config.IndexDir, indexName)
	}
	return db, nil
}

// printGraphHookUsage prints `gleann graph hook --help`.
func printGraphHookUsage() {
	fmt.Println(`Usage: gleann graph hook <install|uninstall|status>

Manage the git post-commit hook that syncs the index after a commit that
changed code files. Run it inside a git repository. The hook syncs the index
named by GLEANN_GRAPH_INDEX and does nothing while it is unset.

Actions:
  install      Add the gleann block to the post-commit hook (other hook content is kept)
  uninstall    Remove the gleann block from the hook
  status       Show whether the hook is installed

Options:
  -h, --help   Show this help message`)
}

// cmdGraph implements the `gleann graph <subcommand>` command.
func cmdGraph(args []string) {
	if len(args) < 1 {
		printGraphUsage()
		exitFunc(1)
	}

	subCmd := args[0]
	if subCmd == "-h" || wantsHelpIn(args[1:], graphFlagSets[subCmd]) {
		if subCmd == "hook" {
			printGraphHookUsage()
			return
		}
		printGraphUsage()
		return
	}
	if fs, ok := graphFlagSets[subCmd]; ok {
		rejectUnknownFlags("graph "+subCmd, args[1:], fs)
	}
	if _, ok := graphFlagSets[subCmd]; !ok && subCmd != "help" && subCmd != "--help" {
		unknownSubcommand("unknown graph command", "graph", subCmd, graphFlagSets, printGraphUsage)
		return
	}
	config := getConfig(args)
	// The saved config supplies index_dir (as for every other index command);
	// without it the graph looked in the default directory only.
	applySavedConfig(&config, args)

	// Subcommands that don't need a symbol argument.
	switch subCmd {
	case "viz":
		cmdGraphViz(args[1:], config)
		return
	case "report":
		cmdGraphReport(args[1:], config)
		return
	case "communities":
		cmdGraphCommunities(args[1:], config)
		return
	case "export":
		cmdGraphExport(args[1:], config)
		return
	case "wiki":
		cmdGraphWiki(args[1:], config)
		return
	case "hook":
		cmdGraphHook(args[1:], config)
		return
	case "map":
		cmdGraphMap(args[1:], config)
		return
	case "risk":
		cmdGraphRisk(args[1:], config)
		return
	case "toc":
		cmdGraphTOC(args[1:], config)
		return
	case "build":
		cmdGraphBuild(args[1:], config)
		return
	case "stats":
		cmdGraphStats(args[1:], config)
		return
	case "help", "--help":
		printGraphUsage()
		return
	}

	// Subcommands that need a symbol argument.
	posArgs := positionalGraphArgs(args[1:])
	if len(posArgs) < 1 {
		printGraphUsage()
		exitFunc(1)
	}
	symbol := posArgs[0]

	indexName := graphIndexName(args, config)

	db, err := openGraphDBForCLI(config, indexName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error opening graph db for index %s: %v\n", indexName, err)
		exitFunc(1)
	}
	defer db.Close()

	runGraphSymbolCommand(subCmd, args, symbol, db)
}

// graphIndexName is the index a graph command reads: --index, else defaultIndex.
func graphIndexName(args []string, config gleann.Config) string {
	if name := getFlag(args, "--index"); name != "" {
		return name
	}
	indexes, _ := gleann.ListIndexes(config.IndexDir)
	name := defaultIndex(indexes)
	if name == "" {
		fmt.Fprintln(os.Stderr, "error: --index flag required (gleann index list shows the indexes)")
		exitFunc(1)
	}
	return name
}

func positionalGraphArgs(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i+1:]...)
			break
		}
		if a == "--index" || a == "--index-dir" || a == "--depth" || a == "--docs" || a == "--output" || a == "--format" || a == "--limit" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// runGraphSymbolCommand dispatches the symbol-argument subcommands against
// any GraphDB backend. args is the full argument list after "graph".
func runGraphSymbolCommand(subCmd string, args []string, symbol string, db gleann.GraphDB) {
	switch subCmd {
	case "deps":
		callees, err := db.Callees(symbol)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		fmt.Printf("🕸️  Dependencies for %s (%d):\n", symbol, len(callees))
		for _, c := range callees {
			fmt.Printf("  → [%s] %s\n", c.Kind, c.FQN)
		}
		if notice := indexing.NonGoSymbolNotice(symbol, db, gleann.DirectionCallees); notice != "" {
			fmt.Printf("  %s\n", notice)
		}
		if len(callees) == 0 {
			printSymbolHint(symbol, db)
		}
	case "callers":
		callers, err := db.Callers(symbol)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		fmt.Printf("🕸️  Callers of %s (%d):\n", symbol, len(callers))
		for _, c := range callers {
			fmt.Printf("  ← [%s] %s\n", c.Kind, c.FQN)
		}
		if notice := indexing.NonGoSymbolNotice(symbol, db, gleann.DirectionCallers); notice != "" {
			fmt.Printf("  %s\n", notice)
		}
		if len(callers) == 0 {
			printSymbolHint(symbol, db)
		}
	case "explain":
		cmdGraphExplain(symbol, db)
	case "path":
		// "graph path A --index x": skip flag values so flags never become symbols.
		pos := positionalGraphArgs(args[1:])
		if len(pos) < 2 {
			fmt.Fprintln(os.Stderr, "error: graph path requires two symbols: graph path <from> <to> --index <name>")
			exitFunc(1)
		}
		cmdGraphPath(pos[0], pos[1], db)
	case "query":
		depth := 2
		if n, ok := numberFlag(args, "--depth", 1); ok {
			depth = n
		}
		cmdGraphQuery(symbol, depth, db)
	}
}

// printSymbolHint says why nothing was found when the name is the reason.
func printSymbolHint(symbol string, db gleann.GraphDB) {
	if hint := indexing.SymbolHint(symbol, db); hint != "" {
		fmt.Printf("  %s\n", strings.ReplaceAll(hint, "\n", "\n  "))
	}
}

// cmdGraphBuild rebuilds the code graph of an existing format-2 index (SQLite,
// every build).
func cmdGraphBuild(args []string, config gleann.Config) {
	indexName := getFlag(args, "--index")
	docsDir := getFlag(args, "--docs")
	if indexName == "" {
		if pos := positionalGraphArgs(args); len(pos) > 0 {
			indexName = pos[0]
		}
	}
	if docsDir == "" && indexName != "" {
		if meta, err := gleann.GetIndexMeta(config.IndexDir, indexName); err == nil && meta.SourceDir != "" {
			docsDir = meta.SourceDir
		}
	}
	if indexName == "" || docsDir == "" {
		fmt.Fprintln(os.Stderr, "usage: gleann graph build <name> [--docs <dir>] [--include-submodules]")
		exitFunc(1)
	}
	includeSubmodules := hasFlag(args, "--include-submodules")
	// --quiet discards the graph build's status lines, as on index build/sync;
	// warnings keep going to stderr.
	stdout := io.Writer(os.Stdout)
	if hasFlag(args, "--quiet") {
		stdout = io.Discard
	}
	indexing.BuildGraphIndex(indexing.GraphOptions{
		Name:              indexName,
		DocsDir:           docsDir,
		IndexDir:          config.IndexDir,
		IncludeSubmodules: includeSubmodules,
		Stdout:            stdout,
		Stderr:            os.Stderr,
	})
}

// explainNeighbors reads the callees and callers of a symbol. A graph that
// cannot be read ends the command: "Called by (0)" would be a wrong answer.
func explainNeighbors(fqn string, db gleann.GraphDB) (callees, callers []gleann.Callee) {
	callees, err := db.Callees(fqn)
	if err == nil {
		callers, err = db.Callers(fqn)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}
	return callees, callers
}

// cmdGraphExplain shows full context for a symbol: edges, community, impact.
func cmdGraphExplain(fqn string, db gleann.GraphDB) {
	// Search for exact or partial match
	named, err := gleann.SymbolsNamed(db, fqn)
	results := named
	if err == nil && len(named) == 0 {
		results, err = db.SymbolSearch(fqn)
	}
	if err != nil || len(results) == 0 {
		// Try exact match
		callees, callers := explainNeighbors(fqn, db)
		if len(callees) == 0 && len(callers) == 0 {
			fmt.Fprintf(os.Stderr, "Symbol %q not found. Try 'gleann graph query %q --index <name>' to search.\n", fqn, fqn)
			exitFunc(1)
		}
		// Print what we have
		fmt.Printf("🔍 Explain: %s\n\n", fqn)
		if len(callees) > 0 {
			fmt.Printf("  Calls (%d):\n", len(callees))
			for _, c := range callees {
				fmt.Printf("    → [%s] %s\n", c.Kind, c.FQN)
			}
		}
		if len(callers) > 0 {
			printExplainCallers(callers)
		}
		printExplainDocuments(fqn, db)
		memories := searchLinkedMemories(fqn)
		if len(memories) > 0 {
			fmt.Printf("\n  🧠 Linked Memory & Architectural Context (%d):\n", len(memories))
			for _, m := range memories {
				content := strings.ReplaceAll(m.Content, "\n", " ")
				content = textcut.Fit(content, 100)
				fmt.Printf("    • [%s] %s\n", m.Tier, content)
			}
		}
		return
	}

	// The symbol of that name, else the closest
	target := results[0]
	fmt.Printf("🔍 Explain: %s\n", target.FQN)
	fmt.Printf("   Kind: %s\n", target.Kind)
	if len(results) > 1 {
		fmt.Printf("   Also matches %q:", fqn)
		for i, r := range results[1:] {
			if i == 5 {
				fmt.Print(" ...")
				break
			}
			fmt.Printf(" %s", r.FQN)
		}
		fmt.Println()
	}

	callees, callers := explainNeighbors(target.FQN, db)
	fmt.Printf("\n  Calls (%d):\n", len(callees))
	for _, c := range callees {
		fmt.Printf("    → [%s] %s\n", c.Kind, c.FQN)
	}

	fmt.Println()
	printExplainCallers(callers)
	if notice := indexing.NonGoFileNotice(target.File, db); notice != "" {
		fmt.Printf("  %s\n", notice)
	}

	// Impact: the blast radius counts production callers, but a symbol whose
	// only callers live in test files still has an impact worth reporting.
	impact, err := db.Impact(target.FQN, 3)
	if err == nil && (len(impact.AffectedFiles) > 0 || len(impact.TestCallers) > 0) {
		fmt.Printf("\n  Impact (blast radius, depth=3):\n")
		fmt.Printf("    Direct callers (production only): %d\n", len(impact.DirectCallers))
		fmt.Printf("    Transitive callers: %d\n", len(impact.TransitiveCallers))
		fmt.Printf("    Affected files:     %d\n", len(impact.AffectedFiles))
		fmt.Printf("    Test callers:       %d\n", len(impact.TestCallers))
		maxShow := 20
		for i, f := range impact.AffectedFiles {
			if i >= maxShow {
				fmt.Printf("      ... and %d more files\n", len(impact.AffectedFiles)-maxShow)
				break
			}
			fmt.Printf("      📄 %s\n", f)
		}
		for i, c := range impact.TestCallers {
			if i >= maxShow {
				fmt.Printf("      ... and %d more test callers\n", len(impact.TestCallers)-maxShow)
				break
			}
			fmt.Printf("      🧪 %s\n", c)
		}
	}

	// Explaining Documents (Doc <-> Code EXPLAINS edges)
	printExplainDocuments(target.FQN, db)

	// Linked Memory Context
	memories := searchLinkedMemories(target.FQN)
	if len(memories) > 0 {
		fmt.Printf("\n  🧠 Linked Memory & Architectural Context (%d):\n", len(memories))
		for _, m := range memories {
			content := strings.ReplaceAll(m.Content, "\n", " ")
			content = textcut.Fit(content, 100)
			fmt.Printf("    • [%s] %s\n", m.Tier, content)
		}
	}
}

// searchLinkedMemories queries the memory engine for notes, decisions, or rules related to a symbol.
func searchLinkedMemories(fqn string) []memory.Block {
	parts := strings.Split(fqn, ".")
	searchTerm := parts[len(parts)-1]
	if len(parts) > 1 && len(searchTerm) < 4 {
		searchTerm = parts[len(parts)-2] + " " + searchTerm
	}

	if rc := remoteMemoryClient(); rc != nil {
		blocks, err := rc.Search(searchTerm)
		if err == nil && len(blocks) > 0 {
			return blocks
		}
	}

	mgr, err := memory.DefaultManager()
	if err != nil {
		return nil
	}
	defer mgr.Close()
	blocks, _ := mgr.Search(searchTerm)
	return blocks
}

func printExplainDocuments(fqn string, db gleann.GraphDB) {
	dq, ok := db.(gleann.SymbolDocQuerier)
	if !ok {
		return
	}
	refs, err := dq.SymbolDocuments(fqn)
	if err != nil || len(refs) == 0 {
		return
	}
	// Deduplicate by RPath while keeping the first chunk's snippet and counting
	// total explaining chunks per document.
	type docGroup struct {
		rpath   string
		title   string
		snippet string
		chunks  int
	}
	var groups []docGroup
	byPath := make(map[string]int)
	for _, r := range refs {
		key := r.RPath
		if key == "" {
			key = r.ChunkID
		}
		if idx, exists := byPath[key]; exists {
			groups[idx].chunks++
			continue
		}
		byPath[key] = len(groups)
		groups = append(groups, docGroup{
			rpath:   key,
			title:   r.Title,
			snippet: r.Snippet,
			chunks:  1,
		})
	}
	fmt.Printf("\n  📄 Documented in (%d):\n", len(groups))
	const maxDocs = 10
	for i, g := range groups {
		if i >= maxDocs {
			fmt.Printf("    ... and %d more documents\n", len(groups)-maxDocs)
			break
		}
		label := g.rpath
		if g.title != "" && g.title != g.rpath {
			label = fmt.Sprintf("%s (%s)", g.rpath, g.title)
		}
		if g.chunks > 1 {
			label = fmt.Sprintf("%s [%d sections]", label, g.chunks)
		}
		if g.snippet != "" {
			fmt.Printf("    • %s — %q\n", label, g.snippet)
		} else {
			fmt.Printf("    • %s\n", label)
		}
	}
}

// cmdGraphPath finds and prints the shortest path between two symbols.
func cmdGraphPath(from, to string, db gleann.GraphDB) {
	path, err := db.ShortestPath(from, to)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		// graphstore.Path returns the no-path error (not an empty path) for
		// distinct symbols, so the advisory must be emitted on this branch as
		// well; otherwise the real lite blind spot never gets an explanation.
		if notice := graphPathNotice(from, to, db); notice != "" {
			fmt.Fprintf(os.Stderr, "%s\n", notice)
		}
		exitFunc(1)
		return
	}

	fmt.Printf("🛤️  Shortest path: %s → %s (%d hops)\n\n", from, to, len(path))
	back := 0 // steps against the direction of the calls
	for i, step := range path {
		arrow := "→"
		if strings.HasSuffix(step.Relation, "_BY") {
			arrow = "←"
			back++
		}
		fmt.Printf("  %d. %s %s [%s] %s\n", i+1, step.From, arrow, step.Relation, step.To)
	}
	switch {
	case back > 0 && back == len(path):
		fmt.Printf("\n  The calls lead the other way: from %s to %s.\n", to, from)
	case back > 0:
		fmt.Printf("\n  Neither calls the other, not even through others; this is how they are connected.\n")
	}
	if len(path) == 0 {
		if notice := graphPathNotice(from, to, db); notice != "" {
			fmt.Printf("  %s\n", notice)
		}
	}
}

// graphPathNotice returns at most one non-Go advisory for the endpoints of a
// path query: the source is resolved as a dependency-side (callees) lookup and
// the target as a caller-side lookup. The two checks can name the same symbol
// (from == to), so only the first message is returned.
func graphPathNotice(from, to string, db gleann.GraphDB) string {
	if notice := indexing.NonGoSymbolNotice(from, db, gleann.DirectionCallees); notice != "" {
		return notice
	}
	return indexing.NonGoSymbolNotice(to, db, gleann.DirectionCallers)
}

// cmdGraphQuery searches for symbols and shows their neighborhood.
func cmdGraphQuery(pattern string, depth int, db gleann.GraphDB) {
	results, err := db.SymbolSearch(pattern)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}

	if len(results) == 0 {
		fmt.Printf("No symbols matching %q found.\n", pattern)
		return
	}

	fmt.Printf("🔎 Symbols matching %q (%d results):\n\n", pattern, len(results))
	for _, r := range results {
		fmt.Printf("  [%s] %s\n", r.Kind, r.FQN)
	}

	// Show neighborhood for the first result
	if len(results) > 0 {
		target := results[0]
		edges, err := db.Neighbors(target.FQN, depth)
		if err == nil && len(edges) > 0 {
			type edgeKey struct{ from, rel, to string }
			seen := make(map[edgeKey]bool, len(edges))
			unique := make([]gleann.GraphEdge, 0, len(edges))
			for _, e := range edges {
				k := edgeKey{e.From, e.Relation, e.To}
				if seen[k] {
					continue
				}
				seen[k] = true
				unique = append(unique, e)
			}
			fmt.Printf("\n  Neighborhood of %s (depth=%d, %d edges):\n", target.FQN, depth, len(unique))
			for _, e := range unique {
				fmt.Printf("    %s -[%s]-> %s\n", shortFQN(e.From), e.Relation, shortFQN(e.To))
			}
		}
		if notice := indexing.NonGoFileNotice(target.File, db); notice != "" {
			fmt.Printf("  %s\n", notice)
		}
	}
}

// shortFQN extracts the last segment of an FQN for compact display.
func shortFQN(fqn string) string {
	if i := lastIndex(fqn, '/'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}

func lastIndex(s string, b byte) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == b {
			return i
		}
	}
	return -1
}

func truncStr(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}

// cmdGraphTOC inspects hierarchical Table of Contents (TOC) or lists indexed documents.
func cmdGraphTOC(args []string, config gleann.Config) {
	output := getFlag(args, "--output")
	if output == "" {
		writeGraphTOC(os.Stdout, args, config)
		return
	}
	var buf bytes.Buffer
	writeGraphTOC(&buf, args, config)
	if err := os.WriteFile(output, buf.Bytes(), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
		return
	}
	fmt.Printf("✅ Table of contents saved to %s\n", output)
}

// writeGraphTOC writes the document list, or the outline of one document.
func writeGraphTOC(out io.Writer, args []string, config gleann.Config) {
	indexName := graphIndexName(args, config)

	jsonOutput := hasFlag(args, "--json")

	// Extract positional document path if any (skipping known flag values)
	var docPath string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			// Skip the value of every value flag (--index, --index-dir,
			// --host, ...), not only --index/--output: the
			// value of --index-dir was taken for the document path.
			if graphFlagSets["toc"][arg] {
				i++
			}
			continue
		}
		docPath = arg
		break
	}

	db, err := openGraphDBForCLI(config, indexName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error opening graph db: %v\n", err)
		exitFunc(1)
	}
	defer db.Close()

	if docPath != "" {
		toc, err := db.DocumentTOC(docPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error getting document TOC: %v\n", err)
			exitFunc(1)
		}

		if jsonOutput {
			data, _ := json.MarshalIndent(toc, "", "  ")
			fmt.Fprintln(out, string(data))
			return
		}

		fmt.Fprintln(out)
		fmt.Fprintf(out, "📄 Document: %s\n", toc.Title)
		fmt.Fprintf(out, "📍 Path:     %s\n", toc.VPath)
		if toc.Folder != "" {
			fmt.Fprintf(out, "📁 Folder:   %s\n", toc.Folder)
		}
		if toc.Summary != "" {
			fmt.Fprintf(out, "📝 Summary:  %s\n", toc.Summary)
		}
		fmt.Fprintf(out, "🔢 Headings: %d\n\n", toc.TotalNodes)
		fmt.Fprintln(out, "Hierarchical Outline:")
		if len(toc.Headings) == 0 {
			fmt.Fprintln(out, "  (No headings indexed for this document)")
		} else {
			printHeadingTree(out, toc.Headings, "")
		}
		fmt.Fprintln(out)
		return
	}

	// List all documents
	docs, err := db.ListDocuments()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error listing documents: %v\n", err)
		exitFunc(1)
	}

	if jsonOutput {
		data, _ := json.MarshalIndent(docs, "", "  ")
		fmt.Fprintln(out, string(data))
		return
	}

	fmt.Fprintln(out)
	fmt.Fprintf(out, "📚 Indexed Documents in %q (%d total):\n\n", indexName, len(docs))
	if len(docs) == 0 {
		fmt.Fprintln(out, "  (No documents found in graph index)")
		fmt.Fprintln(out)
		return
	}

	for i, d := range docs {
		isLast := i == len(docs)-1
		connector := "├── "
		subPrefix := "│   "
		if isLast {
			connector = "└── "
			subPrefix = "    "
		}
		folder := ""
		if d.Folder != "" {
			folder = fmt.Sprintf(" [%s]", d.Folder)
		}
		fmt.Fprintf(out, "%s📄 %s (%d headings)%s\n", connector, d.VPath, d.TotalNodes, folder)
		if d.Summary != "" {
			fmt.Fprintf(out, "%s📝 %s\n", subPrefix, truncStr(d.Summary, 90))
		}
	}
	fmt.Fprintln(out)
}

func printHeadingTree(out io.Writer, headings []gleann.DocumentHeadingItem, prefix string) {
	for i, h := range headings {
		isLast := i == len(headings)-1
		connector := "├── "
		childPrefix := prefix + "│   "
		if isLast {
			connector = "└── "
			childPrefix = prefix + "    "
		}
		icon := "📌"
		if h.Level == 2 {
			icon = "📎"
		} else if h.Level >= 3 {
			icon = "▫️"
		}
		fmt.Fprintf(out, "%s%s%s %s (H%d)\n", prefix, connector, icon, h.Title, h.Level)
		if len(h.Children) > 0 {
			printHeadingTree(out, h.Children, childPrefix)
		}
	}
}

// printExplainCallers prints the callers of an explained symbol (E5). The
// count says what it includes: every caller is listed, production and test
// alike, with the test callers marked 🧪. `graph explain`'s Impact block
// counts production callers only, so its figures carry their own labels.
func printExplainCallers(callers []gleann.Callee) {
	testCallers := 0
	for _, c := range callers {
		if c.IsTest {
			testCallers++
		}
	}
	note := "all of them production code"
	if testCallers > 0 {
		note = fmt.Sprintf("%d production + %d test", len(callers)-testCallers, testCallers)
	}
	fmt.Printf("  Called by (%d, %s):\n", len(callers), note)
	for _, c := range callers {
		marker := "←"
		if c.IsTest {
			marker = "🧪"
		}
		fmt.Printf("    %s [%s] %s\n", marker, c.Kind, c.FQN)
	}
}

func printGraphUsage() {
	fmt.Println(`gleann graph — Code graph analysis & visualization

--index may be left out in a directory that has an index, or when there is only one.

Usage:
  gleann graph deps    <fqn> --index <name>    What does this symbol call?
  gleann graph callers <fqn> --index <name>    Who calls this symbol?
  gleann graph explain <fqn> --index <name>    Full node context (edges, community, impact)
  gleann graph path    <from> <to> --index <name>  Shortest path between two symbols
  gleann graph query   <pattern> --index <name> [--depth N]
      Neighborhood traversal (BFS) around a symbol

  gleann graph toc     [doc_path] --index <name> [--json] [--output <file>]
      Inspect hierarchical Table of Contents (TOC) & heading tree for documents

  gleann graph build   <name> [--docs <dir>] [--include-submodules] [--quiet]
      Rebuild the graph of an existing index (--quiet: no status output)

  gleann graph stats   --index <name> [--json]
      Row counts plus the graph health record: which extractor wrote it, the
      resolver mode, tree-sitter, build time, dirty files and the edges by
      confidence. A graph written by an older gleann prints the rebuild hint.

  gleann graph viz         --index <name> [--output <file.html>]
      Generate interactive HTML graph visualization (vis.js)

  gleann graph report      --index <name> [--output <file.md>] [--docs <dir>] [--force]
      Generate Markdown graph report with communities, god nodes.
      Default output is ./GRAPH_REPORT.md; the report of another index
      is not overwritten unless --force is given.

  gleann graph communities --index <name>
      Print community detection results to stdout

  gleann graph export      --index <name> --format <graphml|cypher> [--output <file>]
      Export graph to GraphML (Gephi/yEd) or Neo4j Cypher

  gleann graph wiki        --index <name> [--output <dir>]
      Generate per-community wiki articles (Markdown)

  gleann graph hook install|uninstall|status
      Manage git hooks for automatic graph rebuild on commit

  gleann graph map         --index <name> [--top N]
      Compact repo map: most important symbols by PageRank, grouped by file

  gleann graph risk        --index <name> [--top N] [--by-file]
      Risk analysis: centrality × coupling × blast radius scoring

Build requirements:
  Every graph subcommand works in EVERY build (including CGO_ENABLED=0): the
  graph lives in the index's own SQLite database. Indexes built by gleann
  v1.9 or earlier are converted first: gleann index migrate <name>.
  -tags treesitter adds the tree-sitter parsers (CALLS edges for non-Go
  languages).

Requires: gleann index build <name> --docs <dir> --graph

Examples:
  gleann graph toc --index teydep
  gleann graph toc docs/architecture.md --index my-docs
  gleann graph deps "pkg.Handler" --index my-code
  gleann graph callers "pkg.Handler" --index my-code
  gleann graph explain "pkg.Handler" --index my-code
  gleann graph path "main.main" "pkg.Handler" --index my-code
  gleann graph query "Handler" --index my-code --depth 3
  gleann graph viz --index my-code
  gleann graph report --index my-code
  gleann graph export --index my-code --format graphml --output graph.graphml
  gleann graph export --index my-code --format cypher --output cypher.txt
  gleann graph wiki --index my-code --output wiki/
  gleann graph hook install`)
}
