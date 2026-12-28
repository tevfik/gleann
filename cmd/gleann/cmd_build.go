package main

// CLI front-end for the index build / sync / watch pipeline. The pipeline
// itself lives in internal/indexing; this file only parses flags, renders
// terminal output (pre-flight estimate, decision gate, progress pacer) and
// maps errors to exit codes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/vault"
	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/walker"
)

var exitFunc = exitStoppingServers

// IndexMode represents the filtering mode for indexing.
type IndexMode = indexing.Mode

const (
	IndexModeAll  = indexing.ModeAll
	IndexModeCode = indexing.ModeCode
	IndexModeDocs = indexing.ModeDocs
)

func parseIndexMode(args []string) (IndexMode, bool) {
	modeStr := strings.ToLower(getFlag(args, "--mode"))
	if modeStr == "" {
		if hasFlag(args, "--code-only") || hasFlag(args, "--code") {
			modeStr = "code"
		} else if hasFlag(args, "--docs-only") {
			modeStr = "docs"
		} else {
			modeStr = "all"
		}
	}
	noPlugins := hasFlag(args, "--no-plugins") || modeStr == "code"
	return IndexMode(modeStr), noPlugins
}

// withRecordedMode adds the mode that the index name was built with to args that name
// none. Without it a sync or rebuild of an index of documents took in the source code,
// and one of a code index the Office files.
func withRecordedMode(args []string, name string) []string {
	if getFlag(args, "--mode") != "" || hasFlag(args, "--code-only") || hasFlag(args, "--code") || hasFlag(args, "--docs-only") {
		return args
	}
	config := getConfig(args)
	applySavedConfig(&config, args)
	meta, err := gleann.GetIndexMeta(config.IndexDir, name)
	if err != nil || meta.Mode != string(IndexModeCode) && meta.Mode != string(IndexModeDocs) {
		return args
	}
	return append(args[:len(args):len(args)], "--mode", meta.Mode)
}

// stdOptions returns pipeline options that print to the process's current
// stdout/stderr (looked up at call time so tests can redirect them).
func stdOptions(config gleann.Config, mode IndexMode, noPlugins, includeSubmodules bool) indexing.Options {
	return indexing.Options{
		Config:            config,
		Mode:              mode,
		NoPlugins:         noPlugins,
		IncludeSubmodules: includeSubmodules,
		Stdout:            os.Stdout,
		Stderr:            os.Stderr,
	}
}

// applyRAGIngestionEnv projects the rag.ingestion.semantic_headings config
// switch onto the build-time env switch read by the indexing pipeline.
func applyRAGIngestionEnv(cfg gleann.Config) {
	if cfg.RAG == nil {
		return
	}
	if _, ok := os.LookupEnv("GLEANN_SEMANTIC_HEADINGS"); ok {
		return
	}
	if cfg.RAG.Ingestion.SemanticHeadings {
		os.Setenv("GLEANN_SEMANTIC_HEADINGS", "1")
		return
	}
	os.Setenv("GLEANN_SEMANTIC_HEADINGS", "0")
}

func printBuildUsage() {
	fmt.Println(`Usage: gleann index build <name> --docs <dir> [options]

Build a vector index (and optional AST code graph) from documents or source code.

Arguments:
  <name>                  Name of the index to create

Options:
  --docs <dir>            Source directory containing files to index (required)
  --graph                 Build the code graph (SQLite, in the index database)
  --signatures            Index only signatures & docstrings for code (70-80% faster embedding)
  --instant               Build instant lexical BM25 index only (skips vector embeddings)
  --lexical-only          Alias for --instant
  --code-model <m>        Model for code indexing (triggers dual-index build if --doc-model is also set)
  --code-provider <p>     Embedding provider override for code indexing (e.g. bitllm, ollama, openai)
  --doc-model <m>         Model for documentation indexing (alias: --docs-model)
  --doc-provider <p>      Embedding provider override for documentation indexing (alias: --docs-provider)
  --storage <store|recompute>  Keep vectors in the index (default, fast search) or recompute them per search (small index, slow search; HNSW only)
  --mode <code|docs|all>  Index mode:
                            code - fast source code & AST graph only
                            docs - documents only (pdf, docx, etc.)
                            all  - index everything (default)
                          --code-only (--code) and --docs-only are shorthands
  --dry-run               Estimate workload & Graham makespan bounds without indexing
  --max-minutes <n>       Maximum acceptable minutes before halting for decision gate (Exit 4)
  --approve <action>      Decision approval: proceed, fast, or cancel
  --yes, -y               Auto-approve decision gate (proceed); also needed to index a home directory or /
  --progress <surface>    Progress reporting surface: plain (default), json, none
  --quiet                 Suppress status lines and progress (errors stay on stderr).
                          An explicit --progress <surface> still reports progress;
                          --dry-run estimates and decision-gate JSON are kept.
  --json                  Print the --dry-run estimate as JSON
  --report                Write GRAPH_REPORT.md after a --graph build (alias: --graph-report)
  --agents                Write AGENTS.md into the source directory (alias: --write-agents)
  --include-submodules    Include Git submodule directories (default: excluded)
  --tag <tag>             Assign governance tag(s) (comma-separated or multiple; alias: --tags)
  --desc <description>    Human-readable description for semantic MCP routing
  --mcp                   Expose index to MCP tools (default: true)
  --no-plugins            Disable external document extraction plugins
  --multimodal-model <m>  Model for media files (images, audio, video)
  --host <url>            Ollama server address (default: saved config / OLLAMA_HOST)
  --openai-base-url <url> OpenAI-compatible endpoint for --provider openai (e.g. local llama-server)
  --ollama-api-key <key>  Optional Ollama API key (auth proxy / hosted Ollama; env: OLLAMA_API_KEY)
  -h, --help              Show this help message

Examples:
  gleann index build core --docs ./src --graph --mode code
  gleann index build docs --docs ./documentation --tag docs,work
  gleann index build repo --docs ./src --code-model granite-30m --doc-model bge-small
  gleann index build repo --docs ./src --max-minutes 5 --approve fast

` + configFlagsHelp)
}

func cmdBuild(args []string) bool { return buildIndexCmd(args, false) }

// buildIndexCmd is cmdBuild; replaces is set by `index rebuild` for an index
// that exists (see indexing.BuildOptions.ReplacesIndex). It reports whether the
// index was built.
func buildIndexCmd(args []string, replaces bool) bool {
	if len(args) < 1 || wantsHelpIn(args, buildFlags) {
		printBuildUsage()
		if wantsHelpIn(args, buildFlags) {
			return false
		}
		exitFunc(1)
		return false
	}

	name := args[0]
	if strings.HasPrefix(name, "-") {
		fmt.Fprintf(os.Stderr, "error: index name %q looks like a flag\nusage: gleann index build <name> --docs <dir>\n", name)
		exitFunc(1)
		return false
	}
	docsDir := getFlag(args, "--docs")
	if docsDir == "" {
		fmt.Fprintln(os.Stderr, "error: --docs flag required")
		exitFunc(1)
		return false
	}
	buildGraph := hasFlag(args, "--graph")

	mode, noPlugins := parseIndexMode(args)

	dryRun := hasFlag(args, "--dry-run")
	quiet := hasFlag(args, "--quiet")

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

	// Dual-model mode: If both code and doc models (or distinct per-role providers)
	// are specified (and mode is 'all'), automatically build <name>-code and
	// <name>-docs in two targeted passes.
	// Each pass goes through the full CLI flow (estimate, decision gate, ...).
	if !dryRun && mode == IndexModeAll && ((codeModel != "" && docModel != "") || (codeProvider != "" && docProvider != "" && codeProvider != docProvider)) {
		if !quiet {
			fmt.Printf("⚡ Dual-model mode active:\n")
			if codeProvider != "" {
				fmt.Printf("   💻 Code model: %s (%s)\n", codeModel, codeProvider)
			} else {
				fmt.Printf("   💻 Code model: %s\n", codeModel)
			}
			if docProvider != "" {
				fmt.Printf("   📄 Docs model: %s (%s)\n\n", docModel, docProvider)
			} else {
				fmt.Printf("   📄 Docs model: %s\n\n", docModel)
			}

			fmt.Printf("📦 Step 1/2: Building code index %q...\n", name+"-code")
		}
		if !cmdBuild(dualPassArgs(args, name, name+"-code", "code", codeModel, codeProvider)) {
			return false
		}

		if !quiet {
			fmt.Printf("\n📦 Step 2/2: Building docs index %q...\n", name+"-docs")
		}
		if !cmdBuild(dualPassArgs(args, name, name+"-docs", "docs", docModel, docProvider)) {
			return false
		}
		if replaces {
			// The two indexes take the place of the single one.
			if err := gleann.RemoveIndex(getConfig(args).IndexDir, name); err != nil {
				fmt.Fprintf(os.Stderr, "warning: the old index %q was not removed: %v\n", name, err)
			}
		}

		if !quiet {
			fmt.Printf("\n🎉 Dual-index build complete for %q!\n", name)
			fmt.Printf("   💻 Code index: %s-code\n", name)
			fmt.Printf("   📄 Docs index: %s-docs\n", name)
			fmt.Printf("   🔍 Search both concurrently: gleann search %s \"<query>\"\n", name)
		}
		return true
	}

	if mode == IndexModeCode {
		if codeModel != "" && getFlag(args, "--model") == "" {
			args = append(args, "--model", codeModel)
		}
		if codeProvider != "" && getFlag(args, "--provider") == "" {
			args = append(args, "--provider", codeProvider)
		}
	} else if mode == IndexModeDocs {
		if docModel != "" && getFlag(args, "--model") == "" {
			args = append(args, "--model", docModel)
		}
		if docProvider != "" && getFlag(args, "--provider") == "" {
			args = append(args, "--provider", docProvider)
		}
	}
	maxMinutes, _ := numberFlag(args, "--max-minutes", 0.0)
	approve := getFlag(args, "--approve")
	if approve == "" && (hasFlag(args, "--yes") || hasFlag(args, "-y")) {
		approve = "proceed"
	}
	// A home directory or a file system root is almost never what should be
	// indexed (`--docs .` typed in the wrong directory); reading it can take
	// hours. Stop before any work unless the user approved.
	if what := broadDocsTarget(docsDir); what != "" && approve == "" && !dryRun {
		fmt.Fprintf(os.Stderr, "error: --docs %s is %s; a build would read every file below it.\n", docsDir, what)
		fmt.Fprintln(os.Stderr, "Run the command from the project directory or pass its path, or add --yes to index this directory anyway.")
		exitFunc(2)
		return false
	}
	jsonOutput := hasFlag(args, "--json")
	// --quiet defaults the progress surface to none; an explicit --progress
	// wins over --quiet, the same precedence as `index sync`.
	progressSurface := getFlag(args, "--progress")
	if quiet && progressSurface == "" {
		progressSurface = string(gleann.SurfaceNone)
	}
	pacer := gleann.NewPacer(gleann.ProgressSurface(progressSurface), os.Stderr)

	// Pre-flight job estimation using Graham (1969) list scheduling bounds
	est, err := gleann.EstimateJobWalk(docsDir, runtime.NumCPU(),
		walker.Options{IncludeSubmodules: hasFlag(args, "--include-submodules"), FollowSymlinks: true})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error estimating job: %v\n", err)
		exitFunc(1)
		return false
	}

	if dryRun {
		if jsonOutput {
			data, _ := json.MarshalIndent(est, "", "  ")
			fmt.Println(string(data))
		} else {
			fmt.Printf("📊 Pre-flight Job Estimate for %s:\n", docsDir)
			fmt.Printf("   Files: %d\n", est.FileCount)
			fmt.Printf("   Total Size: %s\n", formatSize(est.TotalBytes))
			fmt.Printf("   Sampled Read Rate: %.1f MB/s\n", est.SampledRate/(1024*1024))
			fmt.Printf("   Workers: %d\n", est.Workers)
			fmt.Printf("   Graham Makespan Bounds: %.2fs - %.2fs (%.2fm - %.2fm)\n",
				est.EstimatedSecLow, est.EstimatedSecHigh,
				est.EstimatedSecLow/60.0, est.EstimatedSecHigh/60.0)
		}
		return false
	}

	gate := gleann.EvaluateDecisionGate(est, maxMinutes, approve)
	if gate.Triggered {
		data, _ := json.MarshalIndent(gate, "", "  ")
		fmt.Println(string(data))
		exitFunc(4)
		return false
	}

	if gate.Action == gleann.GateActionCancel {
		if !quiet {
			fmt.Println("Indexing cancelled by approval flag.")
		}
		return false
	}

	if gate.Action == gleann.GateActionFast {
		if !quiet {
			fmt.Println("⚡ Approval mode 'fast' selected: switching to code-only indexing.")
		}
		mode = IndexModeCode
		noPlugins = true
	}

	config := getConfig(args)
	applySavedConfig(&config, args)
	applyRAGIngestionEnv(config)

	// Honour saved per-role provider/model when building a single-role index
	// without an explicit --provider / --model on the command line.
	applyRoleEmbeddingConfig(&config, args, mode)

	if err := initLlamaCPPQuiet(context.Background(), &config, hasFlag(args, "--quiet")); err != nil {
		fmt.Fprintf(os.Stderr, "error initializing llamacpp: %v\n", err)
		exitFunc(1)
		return false
	}

	var tags []string
	for _, t := range append(getAllFlags(args, "--tags"), getAllFlags(args, "--tag")...) {
		for _, part := range strings.Split(t, ",") {
			if part = strings.TrimSpace(part); part != "" {
				tags = append(tags, part)
			}
		}
	}
	var mcpExposed *bool
	for i := 0; i < len(args); i++ {
		if args[i] == "--mcp" {
			exp := true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				exp = mcpFlagValue(args[i+1])
			}
			mcpExposed = &exp
		} else if strings.HasPrefix(args[i], "--mcp=") {
			exp := mcpFlagValue(strings.TrimPrefix(args[i], "--mcp="))
			mcpExposed = &exp
		}
	}

	opts := indexing.BuildOptions{
		Options:     stdOptions(config, mode, noPlugins, hasFlag(args, "--include-submodules")),
		Name:        name,
		DocsDir:     docsDir,
		InstantOnly: hasFlag(args, "--instant") || hasFlag(args, "--lexical-only"),
		Graph:       buildGraph,
		GraphReport: hasFlag(args, "--report") || hasFlag(args, "--graph-report"),
		Tags:        tags,
		Description: getFlag(args, "--desc"),
		MCPExposed:  mcpExposed,
		Estimate:    est,

		ReplacesIndex: replaces,
	}
	opts.MultimodalModel = getFlag(args, "--multimodal-model")
	if quiet {
		// --quiet discards the pipeline's status lines, as on index sync;
		// warnings and errors keep going to stderr.
		opts.Stdout = io.Discard
	}
	opts.Progress = func(p indexing.Progress) {
		pacer.Tick(p.Phase, p.ItemsDone, p.TotalItems, p.BytesDone, p.TotalBytes, p.Force)
	}

	if _, err := indexing.Build(context.Background(), opts); err != nil {
		if errors.Is(err, indexing.ErrNoDocuments) {
			fmt.Fprintln(os.Stderr, "error: no documents found")
		} else {
			pacer.Done(false, 1, est.FileCount, est.TotalBytes)
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		if replaces && gleann.IsIndexDir(config.IndexDir, name) && !errors.Is(err, indexing.ErrGraphUpdate) {
			fmt.Fprintf(os.Stderr, "The existing index %q was kept as it was.\n", name)
		}
		exitFunc(1)
		return false
	}

	if hasFlag(args, "--agents") || hasFlag(args, "--write-agents") {
		agentsPath := filepath.Join(docsDir, "AGENTS.md")
		content := getAgentsMDContent(name)
		// Under --quiet the "already configured" notice is dropped, but the
		// symlink-skip warning keeps going to stderr (install keeps stdout).
		info, warn := io.Writer(os.Stdout), io.Writer(os.Stdout)
		if quiet {
			info, warn = io.Discard, os.Stderr
		}
		if err := upsertAgentsSection(info, warn, agentsPath, content); err == nil && !quiet {
			fmt.Printf("🤖 AGENTS.md generated/updated in %s\n", agentsPath)
		}
	}

	pacer.Done(true, 0, est.FileCount, est.TotalBytes)
	return true
}

// dualPassArgs rewrites build args for one pass of a dual-model build:
// the index name is replaced and --model/--mode/--code-model/--doc-model
// (and optional --provider/--code-provider/--doc-provider) are swapped for the
// pass-specific mode, model, and provider.
func dualPassArgs(args []string, name, passName, passMode, passModel, passProvider string) []string {
	out := make([]string, 0, len(args)+6)
	nameReplaced := false
	isDualFlag := func(a string) bool {
		switch a {
		case "--model", "--mode",
			"--code-model", "--code-embedding-model", "--code-provider", "--code-embedding-provider",
			"--doc-model", "--docs-model", "--doc-embedding-model", "--doc-provider", "--docs-provider", "--doc-embedding-provider":
			return true
		}
		return passProvider != "" && a == "--provider"
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !nameReplaced && a == name && (i == 0 || !strings.HasPrefix(args[i-1], "--")) {
			out = append(out, passName)
			nameReplaced = true
			continue
		}
		if idx := strings.IndexByte(a, '='); idx > 0 {
			if isDualFlag(a[:idx]) {
				continue // value is inline after '=', do not skip next arg
			}
			out = append(out, a)
			continue
		}
		if isDualFlag(a) {
			i++ // skip separate flag value
			continue
		}
		out = append(out, a)
	}
	out = append(out, "--mode", passMode)
	if passModel != "" {
		out = append(out, "--model", passModel)
	}
	if passProvider != "" {
		out = append(out, "--provider", passProvider)
	}
	return out
}

// cmdRebuild builds an existing index again from scratch and replaces it when
// that succeeded. Without
// --docs it takes the source directory recorded in the index; the index's
// tags, description, MCP exposure, embedding model, backend and code graph
// are kept unless a flag overrides them. It also replaces an index in the old
// store format (RFC 004 B3).
func cmdRebuild(args []string) {
	if len(args) < 1 || wantsHelpIn(args, buildFlags) {
		if wantsHelpIn(args, buildFlags) {
			fmt.Println(`Usage: gleann index rebuild <name> [--docs <dir>] [options]

Build an index again from scratch and replace the existing one (re-embeds every
passage). When the build fails, the existing index stays.
Supports all flags from 'index build'. Without --docs the source directory
recorded in the index is used. Tags, description, MCP exposure, the mode, the
embedding model, the backend and the code graph of the old index are kept
unless a flag sets them. Also rebuilds an index in the old store format.

Options:
  --docs <dir>            Source directory (default: the one the index records)
  --graph                 Build the code graph (SQLite, in the index database)
  --mode <code|docs|all>  Index mode (code, docs, all)
  (all others: gleann index build --help)
  -h, --help              Show this help message`)
			return
		}
		fmt.Fprintln(os.Stderr, "usage: gleann index rebuild <name> [--docs <dir>]")
		exitFunc(1)
	}

	name := args[0]
	if strings.HasPrefix(name, "-") {
		fmt.Fprintf(os.Stderr, "error: index name %q looks like a flag\nusage: gleann index rebuild <name> [--docs <dir>]\n", name)
		exitFunc(1)
	}

	config := getConfig(args)
	applySavedConfig(&config, args)
	applyRAGIngestionEnv(config)
	// A rebuild or sync that was killed left the good copy beside the index:
	// settle that before the metadata is read.
	if err := gleann.CheckIndexPathName(name); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
		return
	}
	if _, err := indexing.RecoverSyncBackup(context.Background(), config.IndexDir, name); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
		return
	}
	args = rebuildArgs(withRecordedMode(args, name), config.IndexDir, name)
	docsDir := getFlag(args, "--docs")
	if docsDir == "" {
		if _, err := gleann.GetIndexMeta(config.IndexDir, name); errors.Is(err, gleann.ErrIndexNotFound) {
			fmt.Fprintf(os.Stderr, "error: %v; to build it, pass --docs <dir>\n", err)
			exitFunc(1)
		}
		fmt.Fprintf(os.Stderr, "error: index %q records no source directory; pass --docs <dir>\n", name)
		exitFunc(1)
		return
	}

	// A source directory that is gone (moved, not mounted) would read as one
	// without files.
	if _, err := os.Stat(docsDir); err != nil {
		fmt.Fprintf(os.Stderr, "error: the source directory of index %q cannot be read, nothing was changed: %v\n", name, err)
		exitFunc(1)
		return
	}

	// Pre-flight checks before any work: --dry-run, a broad --docs or a
	// triggered decision gate end here.
	dryRun := hasFlag(args, "--dry-run")
	approve := getFlag(args, "--approve")
	if approve == "" && (hasFlag(args, "--yes") || hasFlag(args, "-y")) {
		approve = "proceed"
	}
	if what := broadDocsTarget(docsDir); what != "" && approve == "" && !dryRun {
		fmt.Fprintf(os.Stderr, "error: --docs %s is %s; a rebuild would read every file below it.\n", docsDir, what)
		fmt.Fprintln(os.Stderr, "Run the command from the project directory or pass its path, or add --yes to index this directory anyway.")
		exitFunc(2)
		return
	}
	est, estErr := gleann.EstimateJobWalk(docsDir, runtime.NumCPU(),
		walker.Options{IncludeSubmodules: hasFlag(args, "--include-submodules"), FollowSymlinks: true})
	if estErr != nil {
		fmt.Fprintf(os.Stderr, "error estimating job: %v\n", estErr)
		exitFunc(1)
		return
	}
	if dryRun {
		cmdBuild(args)
		return
	}
	maxMinutes, _ := numberFlag(args, "--max-minutes", 0.0)
	if gate := gleann.EvaluateDecisionGate(est, maxMinutes, approve); gate.Triggered {
		data, _ := json.MarshalIndent(gate, "", "  ")
		fmt.Println(string(data))
		exitFunc(4)
		return
	}
	if strings.EqualFold(approve, "cancel") {
		fmt.Println("Build cancelled.")
		return
	}

	// The build moves an existing index aside, deletes it when it is done and
	// puts it back when it fails.
	existed := gleann.IsIndexDir(config.IndexDir, name)
	if !hasFlag(args, "--quiet") {
		fmt.Printf("🔨 Rebuilding index %q from %s...\n", name, docsDir)
		if existed {
			fmt.Printf("   The existing index is replaced when the build succeeds.\n")
		}
	}
	buildIndexCmd(args, existed)
}

// rebuildArgs adds to the arguments of `index rebuild` what the existing
// index records and the flags do not set: the source directory, embedding
// model, backend, tags, description, MCP exposure and the code graph.
func rebuildArgs(args []string, indexDir, name string) []string {
	prev, err := gleann.GetIndexMeta(indexDir, name)
	if err != nil {
		return args
	}
	out := append([]string(nil), args...)
	add := func(flag, value string) {
		if value != "" && getFlag(out, flag) == "" {
			out = append(out, flag, value)
		}
	}
	add("--docs", prev.SourceDir)
	if !prev.LexicalOnly {
		add("--model", prev.EmbeddingModel)
	}
	add("--backend", prev.Backend)
	if getFlag(out, "--tag") == "" && len(prev.Tags) > 0 {
		add("--tags", strings.Join(prev.Tags, ","))
	}
	add("--desc", prev.Description)
	if prev.MCPExposed != nil {
		add("--mcp", strconv.FormatBool(*prev.MCPExposed))
	}
	if !hasFlag(out, "--graph") && (gleann.HasCodeGraph(indexDir, name) || gleann.HadOldCodeGraph(indexDir, name)) {
		out = append(out, "--graph")
	}
	return out
}

// applyRoleEmbeddingConfig maps per-role embedding provider/model onto the
// active config when building, syncing, or watching a single-role index.
func applyRoleEmbeddingConfig(config *gleann.Config, args []string, mode IndexMode) {
	switch mode {
	case IndexModeCode:
		if getFlag(args, "--provider") == "" && config.CodeEmbeddingProvider != "" {
			config.EmbeddingProvider = config.CodeEmbeddingProvider
		}
		if getFlag(args, "--model") == "" && config.CodeEmbeddingModel != "" {
			config.EmbeddingModel = config.CodeEmbeddingModel
		}
	case IndexModeDocs:
		if getFlag(args, "--provider") == "" && config.DocEmbeddingProvider != "" {
			config.EmbeddingProvider = config.DocEmbeddingProvider
		}
		if getFlag(args, "--model") == "" && config.DocEmbeddingModel != "" {
			config.EmbeddingModel = config.DocEmbeddingModel
		}
	}
}

func cmdWatch(args []string) {
	if len(args) < 1 || wantsHelpIn(args, indexFlagSets["watch"]) {
		if wantsHelpIn(args, indexFlagSets["watch"]) {
			fmt.Println(`Usage: gleann index watch <name> [--docs <dir>] [options]

Watch a source directory and automatically re-index on file changes.

Options:
  --docs <dir>            Source directory to watch (default: the one the index was built from)
  --graph                 Also update AST call graph
  --storage <store|recompute>  Keep vectors in the index (default, fast search) or recompute them per search (small index, slow search; HNSW only)
  --mode <code|docs|all>  Index mode: code, docs, all (default: that of the index)
  --code-only, --docs-only  Shorthands for --mode code (alias: --code) and --mode docs
  --interval <seconds>    Wait this long after a change before indexing (default: 5)
  --include-submodules    Include Git submodule directories (default: excluded)
  --no-plugins            Disable external document extraction plugins
  --quiet                 Suppress status lines and the embedded llama-server start
                          (errors and warnings stay on stderr).
  -h, --help              Show this help message`)
			return
		}
		fmt.Fprintln(os.Stderr, "usage: gleann index watch <name> [--docs <dir>] [--graph] [--interval 5] [--quiet]")
		exitFunc(1)
	}

	name := args[0]
	if strings.HasPrefix(name, "-") {
		fmt.Fprintf(os.Stderr, "error: index name %q looks like a flag\nusage: gleann index watch <name> [--docs <dir>]\n", name)
		exitFunc(1)
	}
	docsDir := getFlag(args, "--docs")

	buildGraph := hasFlag(args, "--graph")

	interval := 5 * time.Second
	if secs, ok := numberFlag(args, "--interval", 1); ok {
		interval = time.Duration(secs) * time.Second
	}

	args = withRecordedMode(args, name)
	mode, noPlugins := parseIndexMode(args)
	args = withModeModel(args, mode)
	config := getConfig(args)
	applySavedConfig(&config, args)
	if docsDir == "" {
		// An existing index knows its source directory.
		if meta, err := gleann.GetIndexMeta(config.IndexDir, name); err == nil {
			docsDir = meta.SourceDir
		}
	}
	if docsDir == "" {
		fmt.Fprintf(os.Stderr, "error: --docs flag required (index %q does not exist or has no recorded source directory)\n", name)
		exitFunc(1)
	}
	applyRoleEmbeddingConfig(&config, args, mode)
	applyRAGIngestionEnv(config)

	// --quiet silences the status lines and the embedded llama-server start,
	// as on `index sync`; warnings and errors keep going to stderr.
	quiet := hasFlag(args, "--quiet")
	out := io.Writer(os.Stdout)
	if quiet {
		out = io.Discard
	}

	if err := initLlamaCPPQuiet(context.Background(), &config, quiet); err != nil {
		fmt.Fprintf(os.Stderr, "error initializing llamacpp: %v\n", err)
		exitFunc(1)
	}

	fmt.Fprintf(out, "👁️  Watching %s for changes via fsnotify (debounce: %s)\n", docsDir, interval)
	fmt.Fprintf(out, "   Index: %s\n", name)
	fmt.Fprintln(out, "   Press Ctrl+C to stop.")

	// Graceful shutdown: a signal also cancels the build or sync that runs.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 2)
	stop := make(chan struct{})
	watchNotify(signals)
	releaseLlamaSignals()
	go func() {
		<-signals
		cancel()
		close(stop)
		<-signals // a second signal: do not wait
		exitStoppingServers(1)
	}()

	// Initialize Vault Tracker & Watcher
	tracker, err := vault.NewOnDemandTracker(vault.DefaultDBPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error initializing vault tracker: %v\n", err)
		exitFunc(1)
	}
	defer tracker.Close()

	watcher, err := vault.NewWatcher(tracker)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error initializing vault watcher: %v\n", err)
		exitFunc(1)
	}
	defer watcher.Close()

	includeSubmodules := hasFlag(args, "--include-submodules")
	watcher.IncludeSubmodules = includeSubmodules
	watcher.ExcludeDirs = []string{config.IndexDir}
	if dir, err := configpath.GetConfigDir(); err == nil {
		watcher.ExcludeDirs = append(watcher.ExcludeDirs, dir)
	}

	opts := stdOptions(config, mode, noPlugins, includeSubmodules)
	opts.Stdout = out
	// No preset embedder: Sync uses the model the index was built with
	// (reconcileModel) and builds the embedder for that model.
	opts.Tracker = tracker
	opts.ModelExplicit = modelExplicit(args)
	syncOpts := indexing.SyncOptions{Options: opts, Name: name, DocsDir: docsDir, Graph: buildGraph}

	// Accumulate changed file paths from fsnotify events.
	var changedMu sync.Mutex
	changedFiles := make(map[string]bool)

	buildRequested := make(chan struct{}, 1)
	watcher.OnChange = func(event fsnotify.Event) {
		changedMu.Lock()
		changedFiles[event.Name] = true
		changedMu.Unlock()
		select {
		case buildRequested <- struct{}{}:
		default:
		}
	}

	if err := watcher.AddDirectory(docsDir); err != nil {
		fmt.Fprintf(os.Stderr, "error adding watch dir: %v\n", err)
		exitFunc(1)
	}

	// Watch from before the first build on: a file edited while that runs would
	// otherwise stay stale until its next change.
	watcher.Start(ctx)

	// The directory's own watch ends when it is moved or deleted. While it is
	// gone nothing is synced; when it is back it is watched again and synced as
	// a whole.
	rootLost := false
	requeue := func(files []string) {
		changedMu.Lock()
		for _, f := range files {
			changedFiles[f] = true
		}
		changedMu.Unlock()
		select {
		case buildRequested <- struct{}{}:
		default:
		}
	}

	// A failed update is tried again, or its files would stay stale until they
	// change once more: the embedding server may only be restarting.
	const maxRetryDelay = 5 * time.Minute
	retryDelay := max(interval, 5*time.Second)
	lastFailure := ""
	// Apart from changedFiles: what makes these fail (a directory that cannot
	// be read) must not keep later changes out.
	failedFiles := make(map[string]bool)
	retryRequested := make(chan struct{}, 1)
	retryLater := func(files []string, err error) {
		lastFailure = err.Error()
		for _, f := range files {
			failedFiles[f] = true
		}
		time.AfterFunc(retryDelay, func() {
			select {
			case retryRequested <- struct{}{}:
			default:
			}
		})
		retryDelay = min(2*retryDelay, maxRetryDelay)
	}

	build := func() error {
		pluginDocs, err := indexing.RebuildIndex(ctx, name, docsDir, opts)
		if err == nil && buildGraph && ctx.Err() == nil {
			indexing.BuildGraphIndex(indexing.GraphOptions{
				Name:              name,
				DocsDir:           docsDir,
				IndexDir:          config.IndexDir,
				PluginDocs:        pluginDocs,
				IncludeSubmodules: includeSubmodules,
				Stdout:            out,
				Stderr:            os.Stderr,
			})
		}
		return err
	}

	// Initial build. An existing index is brought up to date with an
	// incremental sync instead of being deleted and re-embedded (N-04).
	built := true
	if _, statErr := os.Stat(filepath.Join(config.IndexDir, name, name+".meta.json")); statErr == nil {
		fmt.Fprintf(out, "📂 Index %q exists, syncing instead of rebuilding...\n", name)
		if _, err := indexing.Sync(ctx, syncOpts); err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "error: initial sync failed: %v\n(run `gleann index rebuild %s` to rebuild from scratch)\n", err, name)
			retryLater([]string{docsDir}, err)
		}
	} else if err := build(); err != nil && ctx.Err() == nil {
		built = false
		fmt.Fprintf(os.Stderr, "error: %v (will try again)\n", err)
		retryLater([]string{docsDir}, err)
	}

	watchReady()

	// Rate-limited rebuilder loop
	for {
		select {
		case <-stop: // also when a change is waiting as well
			fmt.Fprintln(out, "\nStopping watcher...")
			return
		default:
		}
		var files []string
		select {
		case <-stop:
			continue
		case <-retryRequested:
			files = slices.Collect(maps.Keys(failedFiles))
			clear(failedFiles)
		case <-buildRequested:
			// Wait for debounce interval to coalesce changes without blocking stop.
			timer := time.NewTimer(interval)
			select {
			case <-stop:
				timer.Stop()
				fmt.Fprintln(out, "\nStopping watcher...")
				return
			case <-timer.C:
			}

			// Drain any trigger queued during debounce before snapshotting files.
			select {
			case <-buildRequested:
			default:
			}

			// Collect changed files accumulated during debounce window.
			changedMu.Lock()
			files = make([]string, 0, len(changedFiles))
			for f := range changedFiles {
				files = append(files, f)
			}
			changedFiles = make(map[string]bool) // reset
			changedMu.Unlock()
		}
		if len(files) == 0 {
			continue
		}
		if _, err := os.Stat(docsDir); errors.Is(err, fs.ErrNotExist) {
			if !rootLost {
				fmt.Fprintf(out, "⚠️  %s is gone; the index stays as it is until the directory is back.\n", docsDir)
			}
			rootLost = true
			requeue(files)
			continue
		}
		if rootLost || slices.ContainsFunc(files, func(f string) bool { return filepath.Clean(f) == filepath.Clean(docsDir) }) {
			rootLost = false
			if err := watcher.AddDirectory(docsDir); err != nil {
				fmt.Fprintf(os.Stderr, "error adding watch dir: %v\n", err)
			}
			files = append(files, docsDir)
		}

		fmt.Fprintf(out, "🔄 %d file(s) changed, updating index %q...\n", len(files), name)
		start := time.Now()
		// Same path as `index sync`: model check, rollback of a failed
		// rebuild and the graph update all happen inside.
		var err error
		if built {
			_, err = indexing.SyncChanged(ctx, syncOpts, files)
		} else if err = build(); err == nil {
			built = true
		}
		if err != nil {
			if ctx.Err() != nil {
				continue // stopped
			} else if errors.Is(err, indexing.ErrIndexLocked) {
				// Another gleann process is building/syncing this index.
				// Keep the pending changes and schedule a retry.
				fmt.Fprintf(os.Stderr, "index %q is busy: %v; retrying shortly\n", name, err)
				requeue(files)
			} else {
				if err.Error() != lastFailure { // not at every retry
					fmt.Fprintf(os.Stderr, "error: %v (will try again)\n", err)
				}
				retryLater(files, err)
			}
		} else {
			retryDelay, lastFailure = max(interval, 5*time.Second), ""
			fmt.Fprintf(out, "⚡ Update complete in %s\n", time.Since(start).Round(time.Millisecond))
		}

		// If new edits arrived while SyncChanged ran, keep the trigger.
		changedMu.Lock()
		hasMore := len(changedFiles) > 0
		changedMu.Unlock()
		if hasMore {
			select {
			case buildRequested <- struct{}{}:
			default:
			}
		}
	}
}

// watchNotify routes the shutdown signals to the stop channel of `index
// watch`. Tests replace it to stop the watcher without a process signal.
var watchNotify = func(stop chan<- os.Signal) {
	signal.Notify(stop, stopSignals()...)
}

// watchReady is called once `index watch` has finished its initial sync and
// watches the directory. Tests replace it to change files only from then on:
// a file written during the initial sync is indexed by that sync, not by the
// watcher, and a test waiting for the watcher would then race it.
var watchReady = func() {}

// cmdSync performs an on-demand incremental synchronization of an index.
// It checks which files have been modified, added, or deleted in the workspace,
// updating both the vector index and the AST code graph.
//
// Usage:
//
//	gleann index sync <name> [--docs <dir>] [--files <file1,file2>] [--graph]
func cmdSync(args []string) {
	// Without a name: the index of the directory. A --docs names another one.
	if own := ""; !wantsHelpIn(args, indexFlagSets["sync"]) && (len(args) == 0 || strings.HasPrefix(args[0], "--") && getFlag(args, "--docs") == "") {
		if indexes, err := gleann.ListIndexes(getConfig(args).IndexDir); err == nil {
			own = defaultIndex(indexes)
		}
		if own != "" {
			stderrf(args, "Using index: %s\n", own)
			args = append([]string{own}, args...)
		}
	}
	if len(args) < 1 || wantsHelpIn(args, indexFlagSets["sync"]) {
		if wantsHelpIn(args, indexFlagSets["sync"]) {
			fmt.Println(`Usage: gleann index sync [name] [--docs <dir>] [options]

Update an index in place: only files that changed since the last build or sync
are read and embedded again; deleted files leave the index. Without a name it
is the index of the current directory, or the only one there is.

Options:
  --docs <dir>            Source directory (default: the one the index records)
  --files <f1,f2>         Sync only these files or directories (comma-separated,
                          relative to the source directory)
  --graph                 Also update the code graph
  --instant               Lexical BM25 index only, no embeddings (alias: --lexical-only)
  --mode <code|docs|all>  Index mode (default: that of the index); --code-only (--code) and
                          --docs-only are shorthands
  --include-submodules    Include Git submodule directories (default: excluded)
  --no-plugins            Disable external document extraction plugins
  --multimodal-model <m>  Model for media files (images, audio, video)
  --progress <surface>    Progress reporting: plain (default), json, none
  -h, --help              Show this help message

` + configFlagsHelp)
			return
		}
		fmt.Fprintln(os.Stderr, "usage: gleann index sync [name] [--docs <dir>] [--files <file1,file2>] [--graph] [--mode code|docs|all] [--no-plugins] [--progress plain|json|none]")
		exitFunc(1)
		return
	}

	name := args[0]
	if strings.HasPrefix(name, "-") {
		fmt.Fprintf(os.Stderr, "error: index name %q looks like a flag\nusage: gleann index sync [name] [--docs <dir>]\n", name)
		exitFunc(1)
		return
	}

	args = withRecordedMode(args, name)
	mode, noPlugins := parseIndexMode(args)
	args = withModeModel(args, mode)

	config := getConfig(args)
	applySavedConfig(&config, args)
	applyRoleEmbeddingConfig(&config, args, mode)
	applyRAGIngestionEnv(config)

	instant := hasFlag(args, "--instant") || hasFlag(args, "--lexical-only")

	// Embedder (and, for the llamacpp provider, an embedded llama-server)
	// is resolved by the library only if a vector update is actually needed.
	var files []string
	if filesFlag := getFlag(args, "--files"); filesFlag != "" {
		files = strings.Split(filesFlag, ",")
	}

	stdOpts := stdOptions(config, mode, noPlugins, hasFlag(args, "--include-submodules"))
	stdOpts.ModelExplicit = modelExplicit(args)

	// --quiet silences the sync status lines and the embedded llama-server
	// startup, which both go through opts.Stdout. Progress goes to stderr; a
	// bare --quiet also silences it unless --progress names a surface.
	quiet := hasFlag(args, "--quiet")
	progressSurface := getFlag(args, "--progress")
	if quiet {
		stdOpts.Stdout = io.Discard
		if progressSurface == "" {
			progressSurface = string(gleann.SurfaceNone)
		}
	}
	stdOpts.Progress = embedProgress(progressSurface, name)
	opts := indexing.SyncOptions{
		Options:     stdOpts,
		Name:        name,
		DocsDir:     getFlag(args, "--docs"),
		Files:       files,
		Graph:       hasFlag(args, "--graph"),
		InstantOnly: instant,
	}
	opts.MultimodalModel = getFlag(args, "--multimodal-model")

	if _, err := indexing.Sync(context.Background(), opts); err != nil {
		if errors.Is(err, indexing.ErrNoSourceDir) {
			if meta, merr := gleann.GetIndexMeta(config.IndexDir, name); merr == nil && meta != nil && meta.Mode == indexing.ModeJSONL {
				fmt.Fprintf(os.Stderr, "error: index %q was built from JSONL records (no source_dir); update it with: gleann index ingest %s --jsonl <file|->\n", name, name)
			} else {
				fmt.Fprintf(os.Stderr, "error: --docs flag required (index %q does not have a recorded source_dir)\n", name)
			}
		} else {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		exitFunc(1)
		return
	}
	if meta, err := gleann.GetIndexMeta(config.IndexDir, name); err == nil && !quiet && !instant {
		if hint := noVectorsHint(meta); hint != "" {
			fmt.Println(hint)
		}
	}
}

// noVectorsHint says how an index that was built for its words only (--instant) gets
// vectors; "" for any other. A sync keeps it as it is, which looked like a sync that
// forgot them.
func noVectorsHint(meta *gleann.IndexMeta) string {
	if !meta.LexicalOnly || meta.NumPassages == 0 || meta.EmbeddingModel != "" || meta.SourceDir == "" {
		return ""
	}
	return fmt.Sprintf("ℹ️  Index %q has no vectors and is searched by its words only. To add them: gleann index rebuild %s", meta.Name, meta.Name)
}

// ── Thin wrappers kept for the rest of package main and its tests ─────

// generateGraphReportFile generates a Markdown graph report to outputPath.
func generateGraphReportFile(indexName, indexDir, docsDir, outputPath string) error {
	return indexing.GenerateGraphReport(indexName, indexDir, docsDir, outputPath)
}

// broadDocsTarget says what dir is when it is too broad to index by accident:
// "your home directory" or "the file system root"; "" otherwise.
func broadDocsTarget(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	abs = filepath.Clean(abs)
	if abs == filepath.VolumeName(abs)+string(filepath.Separator) {
		return "the file system root"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && abs == filepath.Clean(home) {
		return "your home directory"
	}
	return ""
}
