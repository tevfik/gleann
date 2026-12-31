package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/glamour"
	"github.com/mattn/go-isatty"
	"github.com/tevfik/gleann/internal/textcut"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
	"github.com/tevfik/gleann/pkg/roles"
	"github.com/tevfik/gleann/pkg/wordwrap"
)

// askOutputIsTTY and askInputIsTTY report whether `gleann ask` talks to a
// terminal; tests replace them to exercise the rendered-markdown output and
// the index picker without a pseudo-terminal.
var (
	askOutputIsTTY = isOutputTTY
	askInputIsTTY  = isInputTTY
)

func cmdList(args []string) {
	if wantsHelpIn(args, indexFlagSets["list"]) {
		fmt.Println(`Usage: gleann index list [options]

List all available vector indexes with stats, tags, and MCP status.

Options:
  --tag <tag>             Filter indexes by tag (e.g. --tag work; alias: --tags)
  --mcp, --public         Show only indexes exposed to MCP
  --private               Show only indexes hidden from MCP
  --json                  Output list as JSON
  -h, --help              Show this help message`)
		return
	}

	config := getConfig(args)
	applySavedConfig(&config, args)
	asJSON := hasFlag(args, "--json")
	tagFilter := getFlag(args, "--tag")
	if tagFilter == "" {
		tagFilter = getFlag(args, "--tags")
	}
	mcpFilter := hasFlag(args, "--mcp") || hasFlag(args, "--public")
	privateFilter := hasFlag(args, "--private")

	indexes, err := gleann.ListIndexes(config.IndexDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}

	warnPendingSyncBackups(config.IndexDir, func(msg string) { fmt.Fprintln(os.Stderr, "⚠  "+msg) })

	if tagFilter != "" {
		var filtered []gleann.IndexMeta
		for _, idx := range indexes {
			if idx.HasTag(tagFilter) {
				filtered = append(filtered, idx)
			}
		}
		indexes = filtered
	}

	if mcpFilter {
		var filtered []gleann.IndexMeta
		for _, idx := range indexes {
			if idx.IsMCPExposed() {
				filtered = append(filtered, idx)
			}
		}
		indexes = filtered
	}

	if privateFilter {
		var filtered []gleann.IndexMeta
		for _, idx := range indexes {
			if !idx.IsMCPExposed() {
				filtered = append(filtered, idx)
			}
		}
		indexes = filtered
	}

	if asJSON {
		data, _ := json.MarshalIndent(indexes, "", "  ")
		fmt.Println(string(data))
		return
	}

	if len(indexes) == 0 {
		fmt.Println("No indexes found.")
		return
	}

	fmt.Printf("📚 Indexes (%d):\n\n", len(indexes))
	for _, idx := range indexes {
		mismatch := ""
		if config.EmbeddingModel != "" && idx.EmbeddingModel != "" && config.EmbeddingModel != idx.EmbeddingModel {
			mismatch = fmt.Sprintf(" (⚠ needs rebuild for %s)", config.EmbeddingModel)
		}
		statusBadge := "🟢 Public (MCP)"
		if !idx.IsMCPExposed() {
			statusBadge = "🔒 Private"
		}
		tagsStr := ""
		if len(idx.Tags) > 0 {
			tagsStr = fmt.Sprintf("  tags: [@%s]", strings.Join(idx.Tags, ", @"))
		}
		if gleann.CheckStoreFormat(config.IndexDir, idx.Name) != nil {
			mismatch += fmt.Sprintf(" (old store format: run gleann index migrate %s)", idx.Name)
		}
		fmt.Printf("  %-22s  %-18s  %4d passages  backend=%s%s%s\n",
			idx.Name, statusBadge, idx.NumPassages, idx.Backend, mismatch, tagsStr)
		if idx.Description != "" {
			fmt.Printf("    ↳ %s\n", idx.Description)
		}
	}
}

func cmdInfo(args []string) {
	if len(args) < 1 || wantsHelpIn(args, indexFlagSets["info"]) {
		if wantsHelpIn(args, indexFlagSets["info"]) {
			fmt.Println(`Usage: gleann index info <name> [--json]

Show detailed metadata, backend, and passage count for an index.

Options:
  --json                  Output metadata as JSON
  -h, --help              Show this help message`)
			return
		}
		fmt.Fprintln(os.Stderr, "usage: gleann index info <name>")
		exitFunc(1)
	}

	name := args[0]
	config := getConfig(args)
	applySavedConfig(&config, args)
	asJSON := hasFlag(args, "--json")

	indexDir := filepath.Join(config.IndexDir, name)
	metaPath := filepath.Join(indexDir, name+".meta.json")

	data, err := os.ReadFile(metaPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: index %q not found\n", name)
		exitFunc(1)
	}

	var meta gleann.IndexMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}

	if asJSON {
		fmt.Println(string(data))
		return
	}

	mcpStatus := "🟢 Exposed to MCP"
	if !meta.IsMCPExposed() {
		mcpStatus = "🔒 Private (Hidden from MCP)"
	}

	fmt.Printf("📊 Index: %s\n", meta.Name)
	fmt.Printf("   Backend:     %s\n", meta.Backend)
	fmt.Printf("   Model:       %s\n", meta.EmbeddingModel)
	fmt.Printf("   Dimensions:  %d\n", meta.Dimensions)
	fmt.Printf("   Passages:    %d\n", meta.NumPassages)
	switch {
	case meta.ChunkMaxTokens > 0:
		fmt.Printf("   Chunk size:  about %d tokens (from the embedding model's limit)\n", meta.ChunkMaxTokens)
	case meta.ChunkSize > 0:
		fmt.Printf("   Chunk size:  %d\n", meta.ChunkSize)
	}
	fmt.Printf("   MCP Status:  %s\n", mcpStatus)
	if len(meta.Tags) > 0 {
		fmt.Printf("   Tags:        %s\n", strings.Join(meta.Tags, ", "))
	}
	if meta.Description != "" {
		fmt.Printf("   Description: %s\n", meta.Description)
	}
	fmt.Printf("   Created:     %s\n", meta.CreatedAt.Format(time.RFC3339))
	fmt.Printf("   Updated:     %s\n", meta.UpdatedAt.Format(time.RFC3339))
	if meta.GleannVersion != "" {
		fmt.Printf("   Engine Ver:  %s\n", meta.GleannVersion)
	}
	// Code-graph provenance (v1.22 T3): which graph extractor wrote this
	// index's graph and how it resolved calls. Blank for an index with no
	// readable graph, so `index info` never fails over one. Note that the
	// indexDir local above already contains the index name.
	if line := graphHealthSummary(config.IndexDir, name); line != "" {
		fmt.Printf("   Graph:       %s\n", line)
	}
	if len(meta.PluginVersions) > 0 {
		var plList []string
		for k, v := range meta.PluginVersions {
			plList = append(plList, fmt.Sprintf("%s=%s", k, v))
		}
		fmt.Printf("   Plugins:     %s\n", strings.Join(plList, ", "))
	}

	// Show file sizes.
	totalSize := int64(0)
	for _, f := range indexFileSizes(indexDir, name) {
		totalSize += f.size
		fmt.Printf("   %-25s %s\n", f.ext+":", formatSize(f.size))
	}
	fmt.Printf("   %-25s %s\n", "Total:", formatSize(totalSize))
}

type indexFileSize struct {
	ext  string
	size int64
}

// indexFileSizes lists the files of an index that exist, with their sizes:
// .db (with its WAL files) is the index database, .index and .delta the
// vector files.
func indexFileSizes(indexDir, name string) []indexFileSize {
	var out []indexFileSize
	for _, ext := range []string{".index", ".delta", ".db", ".db-wal", ".db-shm", ".meta.json"} {
		if info, err := os.Stat(filepath.Join(indexDir, name+ext)); err == nil {
			out = append(out, indexFileSize{ext, info.Size()})
		}
	}
	return out
}

func cmdAsk(args []string) {
	if wantsHelpIn(args, askFlags) {
		printCmdAskUsage()
		return
	}
	tui.PrintSetupHint()
	if len(args) == 0 {
		printCmdAskUsage()
		exitFunc(1)
	}
	rejectUnknownFlags("ask", args, askFlags)

	config := getConfig(args)
	applySavedChatConfig(&config, args)

	askFilters, err := parseCLIFilters(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
		exitFunc(2)
	}
	if len(askFilters) > 0 {
		// The searcher copies config before Load, so the filters must be set
		// here to reach both single- and multi-index retrieval.
		config.SearchConfig.MetadataFilters = askFilters
	}
	dateOpts, err := parseCLIDates(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
		exitFunc(2)
	}
	for _, o := range dateOpts { // for the searches of the agent, which are not the chat's
		o(&config.SearchConfig)
	}

	positional, attachFiles := extractPositionalArgs(args)

	if missing := missingIndexArg(positional, config); missing != "" {
		fmt.Fprintf(os.Stderr, "error: index %q not found; 'gleann index list' shows the indexes\n", missing)
		exitFunc(1)
		return
	}
	name, question := resolveIndexAndQuestion(positional, config)

	// Stdin/pipe support: if stdin is piped, read it and prepend to question.
	// Interactive mode reads its questions from stdin line by line instead.
	if !hasFlag(args, "--interactive") && !isatty.IsTerminal(os.Stdin.Fd()) && !isatty.IsCygwinTerminal(os.Stdin.Fd()) {
		if pipeText := strings.TrimSpace(readPiped(os.Stdin, pipedWait(os.Stdin, question != ""))); pipeText != "" {
			if question == "" {
				question = pipeText
			} else {
				question = pipeText + "\n\n" + question
			}
		}
	}

	if question == "" && !hasFlag(args, "--interactive") && !hasFlag(args, "--continue") && !hasFlag(args, "--continue-last") {
		fmt.Fprintln(os.Stderr, "error: no question provided")
		exitFunc(1)
	}

	// Raw mode: explicit --raw flag or auto-detect when stdout is piped.
	rawMode := hasFlag(args, "--raw") || !askOutputIsTTY()
	quiet := hasFlag(args, "--quiet") || rawMode
	noCache := hasFlag(args, "--no-cache")
	noLimit := hasFlag(args, "--no-limit")

	interactive := hasFlag(args, "--interactive")
	agentMode := hasFlag(args, "--agent")

	// Resolve index name if not provided explicitly.
	convStore := conversations.DefaultStore()
	name = resolveIndexName(name, args, config, quiet, convStore)

	if err := initLlamaCPPQuiet(context.Background(), &config, quiet); err != nil {
		fmt.Fprintf(os.Stderr, "error initializing llamacpp: %v\n", err)
		exitFunc(1)
	}

	ctx := context.Background()

	searcher := createAskSearcher(ctx, name, args, config, quiet)
	defer searcher.Close()

	chatConfig := buildChatConfig(args, config)
	if cb, _ := numberFlag(args, "--context-budget", 0); cb > 0 {
		chatConfig.ContextBudget = cb
	}
	chatConfig.SearchOptions = dateOpts

	if err := startLlamaChat(context.Background(), &chatConfig, config, quiet); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}
	chat := gleann.NewChat(searcher, chatConfig)

	// Inject the current repository's memory context (global + repo scope).
	if memMgr, err := memory.DefaultManager(); err == nil {
		defer memMgr.Close()
		memory.InjectRepoContext(chat, memMgr)
	}

	// Apply --no-limit: remove token limit for unlimited output.
	if noLimit {
		chat.SetMaxTokens(0)
	}

	// Conversation management: --continue or --continue-last.
	// Note: convStore already initialized above when resolving index name.
	var activeConv *conversations.Conversation

	if contID := getFlag(args, "--continue"); contID != "" {
		conv, err := convStore.Load(contID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error loading conversation: %v\n", err)
			exitFunc(1)
		}
		activeConv = conv
		// Restore chat history from conversation.
		for _, m := range conv.Messages {
			chat.AppendHistory(gleann.ChatMessage{Role: m.Role, Content: m.Content})
		}
		stderrf(args, "📎 Continuing conversation %s (%q)\n", conversations.ShortID(conv.ID), conv.Title)
	} else if hasFlag(args, "--continue-last") {
		conv, err := convStore.Latest()
		if err != nil || conv == nil {
			fmt.Fprintln(os.Stderr, "no previous conversation found")
			exitFunc(1)
		}
		activeConv = conv
		for _, m := range conv.Messages {
			chat.AppendHistory(gleann.ChatMessage{Role: m.Role, Content: m.Content})
		}
		stderrf(args, "📎 Continuing conversation %s (%q)\n", conversations.ShortID(conv.ID), conv.Title)
	}

	// Save conversation helper.
	indexNames := strings.Split(name, ",")
	saveConversation := func() {
		if noCache || len(chat.History()) == 0 {
			return // --no-cache, or nothing was asked
		}
		if activeConv == nil {
			activeConv = &conversations.Conversation{
				Indexes: indexNames,
				Model:   chatConfig.Model,
			}
		}
		if title := getFlag(args, "--title"); title != "" {
			activeConv.Title = title
		}
		// Sync messages from chat history.
		activeConv.Messages = nil
		for _, m := range chat.History() {
			activeConv.Messages = append(activeConv.Messages, conversations.Message{
				Role: m.Role, Content: m.Content,
			})
		}

		// Auto-summarize title via LLM if no explicit title was set and conversation is new.
		if activeConv.Title == "" || activeConv.Title == autoTitleFallback(activeConv) {
			summarizer := buildSummarizer(chatConfig, config)
			if summarizer != nil {
				title := summarizer.SummarizeTitle(ctx, activeConv)
				if title != "" {
					activeConv.Title = title
				}
			}
		}

		if err := convStore.Save(activeConv); err != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to save conversation: %v\n", err)
		}
	}

	_ = quiet // used below

	// Word-wrap: parse --word-wrap N or use terminal width from saved config.
	wrapWidth := 0
	if n, ok := numberFlag(args, "--word-wrap", 0); ok {
		wrapWidth = n
	} else {
		savedCfg2 := tui.LoadSavedConfig()
		if savedCfg2 != nil && savedCfg2.WordWrap > 0 {
			wrapWidth = savedCfg2.WordWrap
		}
	}
	// Create stream writer with word-wrap support.
	// In raw mode: stream directly to stdout.
	// In TTY mode: buffer output for markdown rendering after stream completes.
	var responseBuffer strings.Builder
	wrapper := wordwrap.NewStreamWriter(wrapWidth, func(s string) {
		if rawMode {
			fmt.Print(s)
		} else {
			responseBuffer.WriteString(s)
		}
	})

	// renderMarkdown renders the buffered response with glamour (terminal markdown).
	renderMarkdown := func() {
		content := responseBuffer.String()
		if content == "" {
			return
		}
		rendered, err := glamour.Render(content, "dark")
		if err != nil {
			// Fallback to plain output on render error.
			fmt.Print(content)
		} else {
			fmt.Print(rendered)
		}
		responseBuffer.Reset()
	}

	if interactive {
		stderrf(args, "💬 Interactive mode (index: %s, model: %s)\n", name, chatConfig.Model)
		stderrf(args, "   Type 'quit' or 'exit' to stop.\n")

		scanner := bufio.NewScanner(os.Stdin)
		for {
			fmt.Print("You: ")
			if !scanner.Scan() { // Ctrl-D
				fmt.Println()
				saveConversation()
				break
			}
			input := strings.TrimSpace(scanner.Text())
			if input == "" {
				continue
			}
			if cmd := strings.TrimPrefix(input, "/"); cmd == "quit" || cmd == "exit" { // gleann chat uses /quit
				saveConversation()
				fmt.Println("Goodbye!")
				break
			}

			fmt.Print("\nAssistant: ")
			var err error
			if useTreeSearch(args, config) {
				tsCfg := treeSearchConfigFor(config, indexNames)
				_, _, err = chat.AskStreamWithTreeSearch(ctx, input, tsCfg, func(token string) {
					wrapper.Write(token)
				})
			} else {
				_, err = chat.AskStream(ctx, input, func(token string) {
					wrapper.Write(token)
				})
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "\nerror: %v\n", err)
				continue
			}
			printRAGTrace(chat, chatConfig)
			if !rawMode {
				wrapper.Flush()
				renderMarkdown()
			}
			fmt.Print("\n\n")
		}
	} else if agentMode {
		// Agent mode: wire up the ReAct agent with read_full_document tool.
		var tools []gleann.ReActTool
		tools = append(tools, gleann.NewSearchTool(searcher))
		if ls, ok := searcher.(*gleann.LeannSearcher); ok {
			tools = append(tools, gleann.NewReadDocumentTool(ls))
		}
		agent := gleann.NewReActAgent(chat, tools, 6)
		fmt.Fprintf(os.Stderr, "🤖 Agent mode (index: %s, model: %s)\n", name, chatConfig.Model)
		answer, steps, err := agent.Run(ctx, question)
		if err != nil {
			fmt.Fprintf(os.Stderr, "agent error: %v\n", err)
			exitFunc(1)
		}
		for i, s := range steps {
			fmt.Fprintf(os.Stderr, "  Step %d: Thought=%q Action=%q\n", i+1, s.Thought, s.Action)
		}
		fmt.Println(answer)
		saveConversation()
	} else if hasFlag(args, "--swarm") {
		fmt.Fprintf(os.Stderr, "🐝 Swarm Mode (index: %s, model: %s)\n", name, chatConfig.Model)

		// 1. Search Agent
		fmt.Fprintln(os.Stderr, "  [Search Agent] Analyzing knowledge base...")
		searchChat := gleann.NewChat(searcher, chatConfig)
		searchChat.SetSystemPrompt("You are a Search Agent. Search the knowledge base and summarize the context relevant to the user's question. Focus on extracting accurate technical facts.")
		searchAnswer, err := searchChat.Ask(ctx, question)
		if err != nil {
			fmt.Fprintf(os.Stderr, "search agent error: %v\n", err)
			exitFunc(1)
		}
		fmt.Fprintln(os.Stderr, "  [Search Agent] Context retrieved and synthesized.")

		// 2. Coding Agent
		fmt.Fprintln(os.Stderr, "  [Coding Agent] Generating final response...")
		codeChat := gleann.NewChat(gleann.NullSearcher{}, chatConfig) // NullSearcher to skip second RAG call
		codeChat.SetSystemPrompt("You are a Senior Coding Agent. Synthesize the context provided by the Search Agent and answer the user's question directly with well-formatted code or explanation. Do not mention that you received context.")
		prompt := fmt.Sprintf("User Question: %s\n\nSearch Agent Context:\n%s", question, searchAnswer)

		var codeAnswer strings.Builder
		_, err = codeChat.AskStream(ctx, prompt, func(token string) {
			codeAnswer.WriteString(token)
			wrapper.Write(token)
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "\ncoding agent error: %v\n", err)
			exitFunc(1)
		}

		if !rawMode {
			wrapper.Flush()
			renderMarkdown()
		}
		fmt.Println()

		// Save the Coding Agent's final answer (not Search Agent notes).
		chat.AppendHistory(gleann.ChatMessage{Role: "user", Content: question})
		chat.AppendHistory(gleann.ChatMessage{Role: "assistant", Content: codeAnswer.String()})
		saveConversation()
	} else {
		fmt.Print("")
		var err error
		var answer strings.Builder
		var used []gleann.SearchResult
		if len(attachFiles) > 0 {
			used, err = chat.AskStreamWithMedia(ctx, question, attachFiles, func(token string) {
				answer.WriteString(token)
				wrapper.Write(token)
			})
		} else if useTreeSearch(args, config) {
			tsCfg := treeSearchConfigFor(config, indexNames)
			var choices []gleann.TreeSectionChoice
			var askStatus gleann.SearchStatus
			used, choices, err = chat.AskStreamWithTreeSearch(ctx, question, tsCfg, func(token string) {
				answer.WriteString(token)
				wrapper.Write(token)
			}, gleann.WithSearchStatus(&askStatus))
			if err == nil && len(choices) > 0 {
				var labels []string
				for _, ch := range choices {
					labels = append(labels, fmt.Sprintf("%s#%s", ch.Path, ch.ID))
				}
				stderrf(args, "🌳 Tree search selected %d section(s): %s\n", len(choices), strings.Join(labels, ", "))
			} else if err == nil && len(used) > 0 {
				if reason, _ := used[0].Metadata["tree_fallback_reason"].(string); reason != "" {
					stderrf(args, "⚠  Tree search fell back to hybrid retrieval (%s)\n", reason)
				}
			}
			if err == nil && askStatus.IsLexical() && hasFlag(args, "--strict-embedding") {
				fmt.Fprintf(os.Stderr, "error: embedding fallback rejected (--strict-embedding): %s\n", askStatus.LexicalWarning())
				exitFunc(1)
			}
			if err == nil {
				if rep := chat.LastBudgetReport(); rep != nil {
					stderrf(args, "📐 Budgeted context (CELF/%s, %s): %d/%d candidates, %d/%d tokens (xref+%d)\n",
						rep.ChosenBranch, rep.SimilarityMode, rep.SelectedCount, rep.CandidateCount, rep.TokensUsed, rep.TokenBudget, rep.CrossRefAdded)
				}
			}
		} else {
			var askStatus gleann.SearchStatus
			used, err = chat.AskStream(ctx, question, func(token string) {
				answer.WriteString(token)
				wrapper.Write(token)
			}, gleann.WithSearchStatus(&askStatus))
			if err == nil && askStatus.IsLexical() && hasFlag(args, "--strict-embedding") {
				fmt.Fprintf(os.Stderr, "error: embedding fallback rejected (--strict-embedding): %s\n", askStatus.LexicalWarning())
				exitFunc(1)
			}
			if err == nil {
				if rep := chat.LastBudgetReport(); rep != nil {
					stderrf(args, "📐 Budgeted context (CELF/%s, %s): %d/%d candidates, %d/%d tokens (xref+%d)\n",
						rep.ChosenBranch, rep.SimilarityMode, rep.SelectedCount, rep.CandidateCount, rep.TokensUsed, rep.TokenBudget, rep.CrossRefAdded)
				}
			}
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		printRAGTrace(chat, chatConfig)
		if !rawMode {
			wrapper.Flush()
			renderMarkdown()
		}
		fmt.Println()
		if hasFlag(args, "--cite") {
			printAttribution(ctx, chat.GetSearcher(), config, answer.String(), used)
		}
		saveConversation()
	}
}

func cmdChat(args []string) {
	if wantsHelpIn(args, chatFlags) {
		fmt.Println(`Usage: gleann chat [index] [flags]

Start an interactive chat session. Without an index name, an index picker opens.

Options:
  --list                 List conversations
  --pick                 Pick a conversation interactively
  --show-last            Show the last conversation
  --show ID              Show conversation by ID
  --delete ID            Delete a conversation (repeatable)
  --delete-older-than D  Delete conversations older than D (e.g. 7d, 30d)
  --classic              Use the classic chat interface
  --modular              Accepted for old scripts; no effect
  --repeat-penalty N     Repetition penalty for LLM sampling
  --repetition-penalty N Alias for --repeat-penalty
  --api-key KEY          API key for the active LLM provider
  --base-url URL         LLM endpoint (overrides the saved endpoint)
  --session FILE         Load session from FILE
  -h, --help             Show this help message

` + configFlagsHelp)
		return
	}
	rejectUnknownFlags("chat", args, chatFlags)
	// Conversation management flags route to the conversation handler.
	if hasFlag(args, "--list") || hasFlag(args, "--pick") || hasFlag(args, "--show-last") ||
		getFlag(args, "--show") != "" || len(getDeleteArgs(args)) > 0 ||
		getFlag(args, "--delete-older-than") != "" {
		cmdConversations(args)
		return
	}

	indexName := firstPositional(args, chatFlags)

	// The agenttui interface is the default; --modular is accepted for old scripts.
	if hasFlag(args, "--classic") {
		tui.UseClassicUI = true
	}

	cfg := getConfig(args)
	applySavedChatConfig(&cfg, args)
	savedCfg := tui.LoadSavedConfig()

	// If no index given, launch index picker. What it returns goes on below,
	// so the flags count there too.
	withIndex := true
	if indexName == "" {
		name, ok, err := tui.PickIndex(cfg.IndexDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		if !ok {
			return
		}
		indexName, withIndex = name, name != ""
	}

	// Direct chat with given index (supports comma-separated multi-index).
	// Without one, only a later /index needs embeddings.
	if err := initLlamaCPPQuiet(context.Background(), &cfg, hasFlag(args, "--quiet")); err != nil && withIndex {
		fmt.Fprintf(os.Stderr, "error initializing llamacpp: %v\n", err)
		exitFunc(1)
	}

	embedder := newEmbedder(cfg)
	tui.SearcherLoader = tui.NewSearcherLoader(cfg, embedder)

	ctx := context.Background()

	// Parse index names (comma-separated for multi-index).
	indexNames := strings.Split(indexName, ",")
	displayName := indexName // keep original for display

	var searcher gleann.Searcher
	if !withIndex {
		searcher, displayName = gleann.NullSearcher{}, "(no index)"
	} else if len(indexNames) == 1 {
		s := gleann.NewSearcher(cfg, embedder)
		fmt.Fprintf(os.Stderr, "Loading index %q...\n", indexNames[0])
		if err := s.Load(ctx, indexNames[0]); err != nil {
			fmt.Fprintf(os.Stderr, "error loading index %q: %v\n", indexNames[0], err)
			exitFunc(1)
		}
		searcher = s
	} else {
		fmt.Fprintf(os.Stderr, "Loading %d indexes: %s...\n", len(indexNames), indexName)
		ms, err := gleann.LoadMultiSearcher(ctx, cfg, embedder, indexNames)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error loading indexes: %v\n", err)
			exitFunc(1)
		}
		searcher = ms
	}
	defer searcher.Close()

	chatCfg := gleann.DefaultChatConfig()
	if savedCfg != nil {
		if savedCfg.LLMProvider != "" {
			chatCfg.Provider = gleann.LLMProvider(savedCfg.LLMProvider)
		}
		if savedCfg.LLMModel != "" {
			chatCfg.Model = savedCfg.LLMModel
		}
		if savedCfg.RepeatPenalty > 0 {
			chatCfg.RepeatPenalty = savedCfg.RepeatPenalty
		}
	}

	// Override from CLI flags.
	if llmModel := getFlag(args, "--llm-model"); llmModel != "" {
		chatCfg.Model = llmModel
	}
	if llmProvider := getFlag(args, "--llm-provider"); llmProvider != "" {
		chatCfg.Provider = gleann.LLMProvider(llmProvider)
	}
	if val, ok := numberFlag(args, "--repeat-penalty", 0.0); ok {
		chatCfg.RepeatPenalty = val
	} else if val, ok := numberFlag(args, "--repetition-penalty", 0.0); ok {
		chatCfg.RepeatPenalty = val
	}
	// Endpoint and key follow the final provider (saved config, then
	// --llm-provider): openai gets openai_base_url, never the Ollama host,
	// and fails without an endpoint instead of falling back to OpenAI's cloud.
	cfg.ApplyChatEndpoint(&chatCfg)
	chatCfg.NoTranslate = chatCfg.NoTranslate || hasFlag(args, "--no-expand")
	if chatCfg.Provider == gleann.LLMAnthropic && savedCfg != nil {
		chatCfg.APIKey = savedCfg.AnthropicKey
	}
	if u := getFlag(args, "--base-url"); u != "" {
		chatCfg.BaseURL = u
	}
	if u := getFlag(args, "--openai-base-url"); u != "" && chatCfg.Provider == gleann.LLMOpenAI {
		chatCfg.BaseURL = u
	}
	if apiKey := getFlag(args, "--api-key"); apiKey != "" {
		chatCfg.APIKey = apiKey
	}

	if err := startLlamaChat(context.Background(), &chatCfg, cfg, hasFlag(args, "--quiet")); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}
	chat := gleann.NewChat(searcher, chatCfg)

	if sessionFile := getFlag(args, "--session"); sessionFile != "" {
		fmt.Fprintf(os.Stderr, "Loading session from %s...\n", sessionFile)
		if err := chat.LoadSession(sessionFile); err != nil {
			fmt.Fprintf(os.Stderr, "error loading session: %v\n", err)
			exitFunc(1)
		}
	}

	releaseLlamaSignals()
	if err := tui.RunChat(chat, displayName, chatCfg.Model); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}
}

// autoTitleFallback returns what autoTitle would produce — used to detect if
// a title was auto-generated (and thus should be replaced by LLM summary).
func autoTitleFallback(conv *conversations.Conversation) string {
	for _, m := range conv.Messages {
		if m.Role == "user" {
			t := m.Content
			t = textcut.Fit(t, 60)
			return t
		}
	}
	return "untitled"
}

// buildSummarizer creates a Summarizer from the current LLM config.
// Returns nil if no LLM config is usable.
func buildSummarizer(chatCfg gleann.ChatConfig, config gleann.Config) *conversations.Summarizer {
	model := chatCfg.Model
	if model == "" {
		return nil
	}

	return &conversations.Summarizer{
		Provider: string(chatCfg.Provider),
		Model:    model,
		BaseURL:  chatCfg.BaseURL,
		APIKey:   chatCfg.APIKey,
	}
}

func printCmdAskUsage() {
	fmt.Fprintln(os.Stderr, "usage: gleann ask [name[,name2,...]] [question] [flags]")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "Index name is optional. If omitted, will use:")
	fmt.Fprintln(os.Stderr, "  - Index from --continue/--continue-last conversation, or")
	fmt.Fprintln(os.Stderr, "  - Interactive selection if multiple indexes exist, or")
	fmt.Fprintln(os.Stderr, "  - The only index if exactly one exists")
	fmt.Fprintln(os.Stderr, "  - No index (pure LLM, no RAG) if none exist")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "Flags:")
	fmt.Fprintln(os.Stderr, "  --interactive        Start interactive chat session")
	fmt.Fprintln(os.Stderr, "  --agent              Use ReAct agent with read_full_document tool")
	fmt.Fprintln(os.Stderr, "  --swarm              Use multi-agent Swarm routing (Search -> Coding)")
	fmt.Fprintln(os.Stderr, "  --continue ID        Continue a previous conversation")
	fmt.Fprintln(os.Stderr, "  --continue-last      Continue the most recent conversation")
	fmt.Fprintln(os.Stderr, "  --title TITLE        Set conversation title")
	fmt.Fprintln(os.Stderr, "  --role ROLE          Use a named role (e.g. code, shell, explain)")
	fmt.Fprintln(os.Stderr, "  --format FORMAT      Output format: json, markdown, raw")
	fmt.Fprintln(os.Stderr, "  --attach FILE        Attach image/audio file (can repeat; requires multimodal model)")
	fmt.Fprintln(os.Stderr, "  --image FILE         Alias for --attach (attach image file)")
	fmt.Fprintln(os.Stderr, "  --raw                Output raw text (no formatting); auto-enabled when piped")
	fmt.Fprintln(os.Stderr, "  --cite               After the answer, list the sources each sentence came from")
	fmt.Fprintln(os.Stderr, "  --expand             HyDE: let the LLM sketch the code first and search with it (+1-3 s, better recall for questions)")
	fmt.Fprintln(os.Stderr, "  --expand-model <m>   LLM used by --expand (default: the chat model)")
	fmt.Fprintln(os.Stderr, "  --quiet              Suppress status messages")
	fmt.Fprintln(os.Stderr, "  --word-wrap N        Wrap output at N columns (default: terminal width)")
	fmt.Fprintln(os.Stderr, "  --no-cache           Do not save conversation")
	fmt.Fprintln(os.Stderr, "  --no-limit           Remove token limit (unlimited output)")
	fmt.Fprintln(os.Stderr, "  --repeat-penalty N   Repetition penalty for LLM sampling (e.g. 1.1, 1.2)")
	fmt.Fprintln(os.Stderr, "  --classic            Accepted for old scripts; no effect (it is a gleann chat flag)")
	fmt.Fprintln(os.Stderr, "  --host URL           Ollama server address (default: saved config / OLLAMA_HOST)")
	fmt.Fprintln(os.Stderr, "  --ollama-api-key KEY Optional Ollama API key (auth proxy / hosted Ollama; env: OLLAMA_API_KEY)")
	fmt.Fprintln(os.Stderr, "  --api-key KEY        API key for the active LLM provider (overrides saved keys)")
	fmt.Fprintln(os.Stderr, "  --base-url URL       LLM endpoint (overrides the saved endpoint)")
	fmt.Fprintln(os.Stderr, "  --repetition-penalty N  Alias for --repeat-penalty")
	fmt.Fprintln(os.Stderr, "  --modular            Accepted for old scripts; no effect")
	fmt.Fprintln(os.Stderr, "  --smart-context      Compress the context sent to the LLM")
	fmt.Fprintln(os.Stderr, "  --compress-context   Alias for --smart-context")
	fmt.Fprintln(os.Stderr, "  --graph              Add code-graph context (callers/callees) to the retrieved passages")
	fmt.Fprintln(os.Stderr, "  --tree-search        Two-stage hybrid + LLM TOC tree navigation for long documents")
	fmt.Fprintln(os.Stderr, "  --no-tree-search     Disable tree navigation even when rag.context.tree_search.enabled=true")
	fmt.Fprintln(os.Stderr, "  --context-budget N   Enable strictly submodular CELF-knapsack context selection under N tokens")
	fmt.Fprintln(os.Stderr, "  --context-mode MODE  Pipeline context stage: auto|expand|budget|none (overrides rag.context.mode)")
	fmt.Fprintln(os.Stderr, "  --trace              Print the RAG pipeline trace as JSON on stderr (overrides rag.context.trace)")
	fmt.Fprintln(os.Stderr, "  --no-parent-merge    Disable parent-section auto-merging (pipeline ablation)")
	fmt.Fprintln(os.Stderr, "  --no-crossref        Disable deterministic cross-reference following (pipeline ablation)")
	fmt.Fprintln(os.Stderr, "  --preserve-top-m N   Reserve top-N results before CELF selection (default 3; 0 disables)")
	fmt.Fprintln(os.Stderr, "  --strict-rerank      Fail with exit code 1 if reranking errors instead of falling back")
	fmt.Fprintln(os.Stderr, "  --strict-embedding   Fail with exit code 1 if embeddings fall back to BM25-only")
	fmt.Fprintln(os.Stderr, "  --doc-prior          Enable document-level prior fusion and title/source/year boost")
	fmt.Fprintln(os.Stderr, "  --doc-prior-weight W Blend weight for --doc-prior in [0, 0.5] (default 0.15)")
	fmt.Fprintln(os.Stderr, "  --fusion MODE        Hybrid fusion method: rrf (default) or convex (alias: cc)")
	fmt.Fprintln(os.Stderr, "  --adaptive-alpha     Lower the vector weight for queries with numbers, years or quotes too")
	fmt.Fprintln(os.Stderr, "  --filter 'f op val'  Keep only retrieved passages whose metadata matches; repeatable. Operators: eq, ne, gt, gte, lt, lte, in, nin, contains, startswith, endswith, exists; the value is taken verbatim as a string (number for gt/gte/lt/lte, JSON array for in/nin, null or a scalar is refused; quote to keep edge spaces) and may be omitted for exists (--filter 'lang exists'; 'lang exists false' = field absent)")
	fmt.Fprintln(os.Stderr, "  --from D, --to D     Only documents dated in that time: 2026, 2026-11, 2026-11-03 or 2026-11-03T09:30")
	fmt.Fprintln(os.Stderr, "  --newest, --oldest   Take the documents that hold the words of the question by their dates. Without these four the model reads the time out of the question")
	fmt.Fprintln(os.Stderr, "  --rerank             Rerank retrieved passages with a cross-encoder")
	fmt.Fprintln(os.Stderr, "  --no-rerank          Do not rerank, even when the saved settings enable it")
	fmt.Fprintln(os.Stderr, "  --rerank-model M     Reranker model (default: saved reranker settings)")
	fmt.Fprintln(os.Stderr, "  --rerank-url URL     Rerank through a /v1/rerank server")
	fmt.Fprintln(os.Stderr, "  --rerank-chars N     Cut each candidate to N characters for the reranker (0 = default, -1 = no cut)")
	fmt.Fprintln(os.Stderr, "  --rerank-pool N      Candidates sent to the reranker")
	fmt.Fprintln(os.Stderr, "  --rerank-provider P  Reranker provider: auto, eif, llamacpp, ollama, jina, cohere, voyage")
	fmt.Fprintln(os.Stderr, "  --no-expand          Do not expand or translate the question for the search")
	fmt.Fprintln(os.Stderr, "  -h, --help           Show this help message")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, configFlagsHelp)
}

// newAskSearcher builds the searcher of a single-index ask. Tests replace it
// to see the config that reaches the searcher.
var newAskSearcher = gleann.NewSearcher

// createAskSearcher creates a Searcher based on the resolved index name and CLI args.
func createAskSearcher(ctx context.Context, name string, args []string, config gleann.Config, quiet bool) gleann.Searcher {
	if name == "" {
		if !quiet {
			fmt.Fprintln(os.Stderr, "No index selected — running in pure LLM mode (no RAG context).")
		}
		return gleann.NullSearcher{}
	}

	config.EmbedderResolver = defaultEmbedderResolver(config)
	embedder := newEmbedder(config)

	indexNames := strings.Split(name, ",")
	if len(indexNames) == 1 {
		idxPath := filepath.Join(config.IndexDir, indexNames[0])
		if _, err := os.Stat(idxPath); os.IsNotExist(err) {
			codeIdx := filepath.Join(config.IndexDir, indexNames[0]+"-code")
			docsIdx := filepath.Join(config.IndexDir, indexNames[0]+"-docs")
			var autoNames []string
			if _, err := os.Stat(codeIdx); err == nil {
				autoNames = append(autoNames, indexNames[0]+"-code")
			}
			if _, err := os.Stat(docsIdx); err == nil {
				autoNames = append(autoNames, indexNames[0]+"-docs")
			}
			if len(autoNames) > 0 {
				indexNames = autoNames
			}
		}
	}

	// Search settings must be in config before NewSearcher/LoadMultiSearcher
	// copy it: setting them afterwards left `ask --rerank` without reranking,
	// and multi-index or <name>-code/<name>-docs asks never reranked. The
	// reranker and expander instances are shared by all indexes.
	if wantRerank(config, args) {
		config.SearchConfig.UseReranker = true
		config.SearchConfig.CustomReranker = gleann.NewReranker(rerankerConfigFromFlags(config, args))
		if hasFlag(args, "--strict-rerank") {
			config.SearchConfig.StrictRerank = true
		}
	}
	applyAskRerankPool(&config, args)
	if hasFlag(args, "--graph") {
		config.SearchConfig.UseGraphContext = true
	}
	if hasFlag(args, "--doc-prior") {
		config.SearchConfig.DocPrior = true
	}
	if v := getFlag(args, "--doc-prior-weight"); v != "" {
		w, err := strconv.ParseFloat(v, 32)
		if err != nil || w < 0 || w > 0.5 {
			fmt.Fprintf(os.Stderr, "error: --doc-prior-weight must be a number between 0 and 0.5, got %q\n", v)
			exitFunc(2)
		}
		config.SearchConfig.DocPriorWeight = float32(w)
	}
	if fusion := getFlag(args, "--fusion"); fusion != "" {
		if !gleann.IsValidFusionMode(fusion) {
			fmt.Fprintf(os.Stderr, "error: --fusion must be rrf or convex, got %q\n", fusion)
			exitFunc(2)
		}
		config.SearchConfig.Fusion = gleann.NormalizeFusionMode(fusion)
	}
	if hasFlag(args, "--adaptive-alpha") {
		config.SearchConfig.AdaptiveAlpha = true
	}
	if wantExpand(config, args) {
		config.SearchConfig.Expand = true
		config.SearchConfig.Expander = newQueryExpander(gleann.NullSearcher{}, args, config)
	}

	if len(indexNames) == 1 {
		s := newAskSearcher(config, embedder)
		if err := s.Load(ctx, indexNames[0]); err != nil {
			fmt.Fprintf(os.Stderr, "error loading index: %v\n", err)
			exitFunc(1)
		}
		return s
	}

	ms, err := gleann.LoadMultiSearcher(ctx, config, embedder, indexNames)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error loading indexes: %v\n", err)
		exitFunc(1)
	}
	return ms
}

// applyAskRerankPool sets how many candidates reach the reranker from
// --rerank-pool N (the same flag `gleann search` reads).
func applyAskRerankPool(config *gleann.Config, args []string) {
	if n, ok := numberFlag(args, "--rerank-pool", 1); ok {
		config.SearchConfig.RerankPool = n
	}
}

// firstPositional returns the first argument that is neither a flag of flags nor
// the value of one, "" when there is none.
func firstPositional(args []string, flags flagSet) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--":
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		case !strings.HasPrefix(args[i], "-"):
			return args[i]
		case flags[args[i]]:
			i++ // skip the flag's value
		}
	}
	return ""
}

// extractPositionalArgs splits the arguments of `gleann ask` into the words
// (index name and question) and the attached files. Everything after a literal
// "--" is question text, verbatim, as in `gleann search`.
func extractPositionalArgs(args []string) ([]string, []string) {
	var positional []string
	var attachFiles []string
	flagsWithValue := askFlags
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if (args[i] == "--attach" || args[i] == "--image") && i+1 < len(args) {
			i++
			attachFiles = append(attachFiles, args[i])
			continue
		}
		if strings.HasPrefix(args[i], "--attach=") {
			if v := strings.TrimPrefix(args[i], "--attach="); v != "" {
				attachFiles = append(attachFiles, v)
			}
			continue
		}
		if strings.HasPrefix(args[i], "--image=") {
			if v := strings.TrimPrefix(args[i], "--image="); v != "" {
				attachFiles = append(attachFiles, v)
			}
			continue
		}
		if strings.HasPrefix(args[i], "--") {
			if flagsWithValue[args[i]] && i+1 < len(args) { // value-taking flag of askFlags
				i++ // skip flag value
			}
			continue
		}
		positional = append(positional, args[i])
	}
	return positional, attachFiles
}

// isIndexArg reports whether an argument names an index, or several.
func isIndexArg(candidate string, config gleann.Config) bool {
	indexes, err := gleann.ListIndexes(config.IndexDir)
	if err != nil {
		return false
	}
	for _, idx := range indexes {
		if slices.Contains(strings.Split(candidate, ","), idx.Name) {
			return true
		}
		// A pair built with --dual (<name>-code, <name>-docs) is addressed by
		// its base name, as in search.
		if idx.Name == candidate+"-code" || idx.Name == candidate+"-docs" {
			return true
		}
	}
	return false
}

// missingIndexArg returns the first argument of "ask <word> <quoted question>"
// when it names no index: a mistyped index name. It was taken for a word of the
// question, and the answer came from another index or from none.
func missingIndexArg(positional []string, config gleann.Config) string {
	if len(positional) != 2 || strings.ContainsAny(positional[0], " \t\n") || !strings.ContainsAny(strings.TrimSpace(positional[1]), " \t\n") || isIndexArg(positional[0], config) {
		return ""
	}
	return positional[0]
}

func resolveIndexAndQuestion(positional []string, config gleann.Config) (string, string) {
	var name string
	var questionWords []string

	if len(positional) > 0 {
		if candidate := positional[0]; isIndexArg(candidate, config) {
			name = candidate
			questionWords = positional[1:]
		} else {
			questionWords = positional
		}
	}

	question := strings.Join(questionWords, " ")
	return name, question
}

func resolveIndexName(name string, args []string, config gleann.Config, quiet bool, convStore *conversations.Store) string {
	if name != "" {
		return name
	}
	if contID := getFlag(args, "--continue"); contID != "" {
		conv, err := convStore.Load(contID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error loading conversation: %v\n", err)
			exitFunc(1)
		}
		if len(conv.Indexes) > 0 {
			return strings.Join(conv.Indexes, ",")
		}
	} else if hasFlag(args, "--continue-last") {
		conv, err := convStore.Latest()
		if err == nil && conv != nil && len(conv.Indexes) > 0 {
			return strings.Join(conv.Indexes, ",")
		}
	}
	indexes, err := gleann.ListIndexes(config.IndexDir)
	if own := defaultIndex(indexes); err == nil && len(indexes) > 0 && own != "" {
		if !quiet {
			fmt.Fprintf(os.Stderr, "Using index: %s\n", own)
		}
		return own
	} else if err == nil && len(indexes) > 1 {
		fmt.Fprintln(os.Stderr, "Available indexes:")
		for i, idx := range indexes {
			fmt.Fprintf(os.Stderr, "  %d. %s (%d passages, %s)\n", i+1, idx.Name, idx.NumPassages, idx.Backend)
		}
		if !askInputIsTTY() {
			// Stdin is not a terminal (it may already have been read as the
			// question), so a choice cannot be read from it.
			fmt.Fprintln(os.Stderr, "error: several indexes exist and stdin is not a terminal; name one: gleann ask <index> <question>")
			exitFunc(1)
		}
		fmt.Fprint(os.Stderr, "\nSelect index (1-", len(indexes), "): ")
		var choice int
		_, err := fmt.Scanf("%d", &choice)
		if err != nil || choice < 1 || choice > len(indexes) {
			fmt.Fprintln(os.Stderr, "error: invalid selection")
			exitFunc(1)
		}
		return indexes[choice-1].Name
	}
	return ""
}

// printRAGTrace emits the RAG pipeline trace as one JSON line on stderr when
// tracing is enabled (config rag.context.trace or --trace).
func printRAGTrace(chat *gleann.LeannChat, cfg gleann.ChatConfig) {
	if !cfg.Trace {
		return
	}
	tr := chat.LastTrace()
	if tr == nil {
		return
	}
	data, err := json.Marshal(tr)
	if err != nil {
		return
	}
	fmt.Fprintf(os.Stderr, "🧭 RAG trace: %s\n", data)
}

// useTreeSearch resolves the effective tree-navigation decision: explicit CLI
// flags win, otherwise rag.context.tree_search.enabled from config applies.
func useTreeSearch(args []string, config gleann.Config) bool {
	if hasFlag(args, "--no-tree-search") {
		return false
	}
	if hasFlag(args, "--tree-search") {
		return true
	}
	return config.RAG != nil && config.RAG.Context.TreeSearch.Enabled
}

// treeSearchConfigFor projects the shared rag.context.tree_search settings
// onto the runtime TreeSearchConfig (zero MaxSelectedSections keeps the
// TreeSearchConfig default of 3).
func treeSearchConfigFor(config gleann.Config, indexNames []string) gleann.TreeSearchConfig {
	cfg := gleann.TreeSearchConfig{
		IndexDir:              config.IndexDir,
		IndexNames:            indexNames,
		PreserveHybridAnchors: 3,
	}
	if config.RAG != nil {
		cfg.PreserveHybridAnchors = config.RAG.Context.TreeSearch.HybridAnchors
		if config.RAG.Context.TreeSearch.MaxSections > 0 {
			cfg.MaxSelectedSections = config.RAG.Context.TreeSearch.MaxSections
		}
	}
	return cfg
}

func buildChatConfig(args []string, config gleann.Config) gleann.ChatConfig {
	chatConfig := gleann.DefaultChatConfig()
	savedCfg := tui.LoadSavedConfig()
	if config.LLMProvider != "" {
		chatConfig.Provider = gleann.LLMProvider(config.LLMProvider)
	}
	// Resolve the final provider (CLI flag wins) before choosing endpoint and
	// credentials: previously the Ollama host was applied unconditionally, so
	// openai/anthropic without an explicit base URL were sent to Ollama, and
	// `--llm-provider openai` ignored the configured OpenAI base URL.
	if llmProvider := getFlag(args, "--llm-provider"); llmProvider != "" {
		chatConfig.Provider = gleann.LLMProvider(llmProvider)
	}
	if config.LLMModel != "" {
		chatConfig.Model = config.LLMModel
	}
	switch chatConfig.Provider {
	case gleann.LLMOpenAI:
		// Empty lets NewChat apply OPENAI_BASE_URL or api.openai.com.
		chatConfig.BaseURL = config.OpenAIBaseURL
		chatConfig.APIKey = config.OpenAIAPIKey
	case gleann.LLMAnthropic:
		// Empty lets NewChat apply api.anthropic.com / ANTHROPIC_API_KEY.
		chatConfig.BaseURL = ""
		if savedCfg != nil {
			chatConfig.APIKey = savedCfg.AnthropicKey
		}
	default:
		if config.OllamaHost != "" {
			chatConfig.BaseURL = config.OllamaHost
		}
		// Optional bearer token for authenticated Ollama-compatible proxies
		// (--ollama-api-key / ollama_api_key / OLLAMA_API_KEY), never the OpenAI key.
		chatConfig.APIKey = config.APIKeyForProvider("ollama")
	}
	if baseURL := getFlag(args, "--base-url"); baseURL != "" {
		chatConfig.BaseURL = baseURL
	}
	if openAIBaseURL := getFlag(args, "--openai-base-url"); openAIBaseURL != "" && chatConfig.Provider == gleann.LLMOpenAI {
		chatConfig.BaseURL = openAIBaseURL
	}
	if llmModel := getFlag(args, "--llm-model"); llmModel != "" {
		chatConfig.Model = llmModel
	}
	if apiKey := getFlag(args, "--api-key"); apiKey != "" {
		chatConfig.APIKey = apiKey
	}
	if val, ok := numberFlag(args, "--repeat-penalty", 0.0); ok {
		chatConfig.RepeatPenalty = val
	} else if val, ok := numberFlag(args, "--repetition-penalty", 0.0); ok {
		chatConfig.RepeatPenalty = val
	}

	chatConfig.NoTranslate = !config.TranslatesQuestions() || hasFlag(args, "--no-expand")
	if hasFlag(args, "--smart-context") || hasFlag(args, "--compress-context") {
		chatConfig.CompressContext = true
	}
	if config.RAG != nil {
		rag := *config.RAG
		chatConfig.DisableParentMerge = !rag.Graph.ParentMerge
		chatConfig.DisableCrossRef = !rag.Graph.CrossRef
		chatConfig.ContextMode = rag.Context.Mode
		chatConfig.PreserveTopM = rag.Context.PreserveTopM
		chatConfig.Trace = rag.Context.Trace
		chatConfig.PromptOverheadTokens = rag.Context.PromptOverheadTokens
		chatConfig.CELFAlpha = rag.Context.CELF.Alpha
		chatConfig.CELFGamma = rag.Context.CELF.Gamma
		chatConfig.CELFCrossRefLambda = rag.Context.CELF.CrossRefLambda
		chatConfig.CELFCrossRefDecay = rag.Graph.CrossRefDecay
		chatConfig.CELFMaxCrossRefHops = rag.Graph.CrossRefMaxHops
		chatConfig.DisableVectorSimilarity = !rag.Context.CELF.VectorSimilarity
		chatConfig.MaxSectionChars = rag.Graph.MaxSectionChars
		chatConfig.MaxTotalChars = rag.Graph.MaxTotalChars
		chatConfig.CrossRefMaxRefs = rag.Graph.CrossRefMaxRefs
		chatConfig.CrossRefScanTopK = rag.Graph.CrossRefScanTopK
		if rag.Context.TokenBudget > 0 {
			chatConfig.ContextBudget = rag.Context.TokenBudget
		}
	}
	if hasFlag(args, "--trace") {
		chatConfig.Trace = true
	}
	// Pipeline feature switches: saved config defaults, then explicit CLI flags.
	if config.Pipeline.DisableParentMerge {
		chatConfig.DisableParentMerge = true
	}
	if config.Pipeline.DisableCrossRef {
		chatConfig.DisableCrossRef = true
	}
	if config.Pipeline.PreserveTopM != nil {
		chatConfig.PreserveTopM = *config.Pipeline.PreserveTopM
	}
	if hasFlag(args, "--no-parent-merge") {
		chatConfig.DisableParentMerge = true
	}
	if hasFlag(args, "--no-crossref") {
		chatConfig.DisableCrossRef = true
	}
	if v := getFlag(args, "--context-mode"); v != "" {
		chatConfig.ContextMode = v
	}
	if n, ok := numberFlag(args, "--preserve-top-m", 0); ok {
		chatConfig.PreserveTopM = n
	}

	if roleName := getFlag(args, "--role"); roleName != "" {
		var prompt string
		if savedCfg != nil && savedCfg.Roles != nil {
			if lines, ok := savedCfg.Roles[roleName]; ok {
				prompt = strings.Join(lines, "\n")
			}
		}
		if prompt == "" {
			reg := roles.DefaultRegistry()
			p, err := reg.SystemPrompt(roleName)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				exitFunc(1)
			}
			prompt = p
		}
		chatConfig.SystemPrompt = prompt
	}

	if format := getFlag(args, "--format"); format != "" {
		formatKey := strings.ToLower(format)
		formatMsg := ""
		if savedCfg != nil && savedCfg.FormatText != nil {
			if msg, ok := savedCfg.FormatText[formatKey]; ok {
				formatMsg = msg
			}
		}
		if formatMsg == "" {
			switch formatKey {
			case "json":
				formatMsg = "Respond ONLY with valid JSON. No markdown, no explanation."
			case "markdown", "md":
				formatMsg = "Format your response as well-structured Markdown."
			case "raw", "text":
				formatMsg = "Respond in plain text with no formatting."
			default:
				formatMsg = fmt.Sprintf("Respond in %s format.", format)
			}
		}
		chatConfig.SystemPrompt = chatConfig.SystemPrompt + "\n\n" + formatMsg
	}
	return chatConfig
}

// printAttribution links each answer sentence to the context passage it is
// closest to (gleann.Attribute) and prints the passages that were used.
func printAttribution(ctx context.Context, searcher gleann.Searcher, config gleann.Config, answer string, results []gleann.SearchResult) {
	var emb gleann.EmbeddingComputer
	var passagePrefix, queryPrefix string
	if ls, ok := searcher.(*gleann.LeannSearcher); ok {
		emb = ls.Embedder()
		passagePrefix, queryPrefix = ls.EmbeddingPrefixes()
	}
	if emb == nil {
		emb = newEmbedder(config)
	}
	cites, err := gleann.AttributeWithPrefixes(ctx, emb, queryPrefix, passagePrefix, answer, results, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cite: %v\n", err)
		return
	}
	if refs := gleann.FormatReferences(cites, results); refs != "" {
		fmt.Println()
		fmt.Print(refs)
		fmt.Printf("  (%.0f%% of sentences matched a source)\n", 100*cites.Coverage)
	}
}
