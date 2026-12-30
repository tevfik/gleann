package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/gleann/internal/textcut"
	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
)

// handleBudgetCommand shows token budget information.
func (m *ChatModel) handleBudgetCommand() string {
	total := m.tokensSent + m.tokensReceived
	histLen := len(m.chat.History())

	utilization := "unknown (no context limit set)"
	if m.contextLimit > 0 {
		pct := total * 100 / m.contextLimit
		utilization = fmt.Sprintf("%d%% (%dk / %dk)", pct, total/1000, m.contextLimit/1000)
	}

	savings := ""
	if m.tokensSent > 0 {
		// Estimate savings from RAG vs raw context.
		// Average file ~200 tokens, attached files represent raw context.
		rawEstimate := len(m.attachedFiles) * 200 * histLen
		if rawEstimate > 0 && rawEstimate > m.tokensSent {
			savingsPct := (rawEstimate - m.tokensSent) * 100 / rawEstimate
			savings = fmt.Sprintf("\n  RAG savings: ~%d%% (vs raw context)", savingsPct)
		}
	}

	return fmt.Sprintf("📊 **Token Budget**\n"+
		"  Sent: ~%d tokens\n"+
		"  Received: ~%d tokens\n"+
		"  Total: ~%d tokens\n"+
		"  Window: %s\n"+
		"  History: %d messages (%d turns, trimmed at 20)\n"+
		"  Session summary: %s\n"+
		"  Pending images: %d\n"+
		"  Attached files: %d%s",
		m.tokensSent, m.tokensReceived, total,
		utilization, histLen, histLen/2,
		truncStr(m.chat.SessionSummary(), 80),
		len(m.pendingImages), len(m.attachedFiles), savings)
}

const scriptUsage = "**Script-first mode** `/script <task>`\n\n" +
	"Asks the LLM to generate a runnable script for your task.\n\n" +
	"**Examples:**\n" +
	"```\n" +
	"/script analyze all Go files for unused exports\n" +
	"/script find duplicate functions across packages\n" +
	"/script count lines of code by language\n" +
	"```\n\n" +
	"The script is saved to a temp file. Review before running."

// scriptPrompt asks the LLM for a script that performs task instead of an answer.
func scriptPrompt(task string) string {
	return fmt.Sprintf(
		"Generate a self-contained bash script that performs this task:\n\n%s\n\n"+
			"Requirements:\n"+
			"- Use standard Unix tools (grep, awk, find, sort, etc.)\n"+
			"- Include error handling (set -euo pipefail)\n"+
			"- Add comments explaining each step\n"+
			"- Print results to stdout in a readable format\n"+
			"- Working directory: current directory\n"+
			"- Output ONLY the script, no explanation before or after\n"+
			"- Start with #!/bin/bash",
		task,
	)
}

// saveScript writes the script in an LLM answer to a new temp file that only
// the user can read, for review and optional execution.
func saveScript(answer string) (path, script string, err error) {
	// Extract the script from the response (strip markdown fences if present).
	script = extractScript(answer)
	if script == "" {
		return "", "", errors.New("no valid script in the answer")
	}
	f, err := os.CreateTemp("", "gleann-script-*.sh") // mode 0600
	if err != nil {
		return "", "", err
	}
	_, err = f.WriteString(script)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", "", err
	}
	return f.Name(), script, nil
}

// generateScript asks the LLM for a script, saves it and returns the message
// to show. It blocks until the LLM has answered or ctx is cancelled.
func generateScript(ctx context.Context, chat *gleann.LeannChat, task string) string {
	answer, err := chat.Ask(ctx, scriptPrompt(task))
	if ctx.Err() != nil {
		return "Script generation cancelled."
	}
	if err != nil {
		return fmt.Sprintf("⚠ Script generation failed: %s", err)
	}
	path, script, err := saveScript(answer)
	if err != nil {
		return "⚠ Script not saved: " + err.Error()
	}
	return fmt.Sprintf("📝 **Generated script** → `%s`\n\n```bash\n%s\n```\n\n"+
		"**Review the script**, then run:\n```\nbash %s\n```",
		path, script, path)
}

// extractScript pulls a bash script from LLM output, stripping markdown fences.
func extractScript(text string) string {
	// Try to find fenced code block.
	if idx := strings.Index(text, "```bash"); idx >= 0 {
		start := idx + len("```bash")
		if end := strings.Index(text[start:], "```"); end >= 0 {
			return strings.TrimSpace(text[start : start+end])
		}
	}
	if idx := strings.Index(text, "```sh"); idx >= 0 {
		start := idx + len("```sh")
		if end := strings.Index(text[start:], "```"); end >= 0 {
			return strings.TrimSpace(text[start : start+end])
		}
	}
	if idx := strings.Index(text, "```"); idx >= 0 {
		start := idx + len("```")
		if end := strings.Index(text[start:], "```"); end >= 0 {
			candidate := strings.TrimSpace(text[start : start+end])
			if strings.HasPrefix(candidate, "#!/") || strings.HasPrefix(candidate, "set ") {
				return candidate
			}
		}
	}
	// No fences — if it looks like a script, use it directly.
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "#!/") {
		return trimmed
	}
	return ""
}

// handleGraphCommand performs a quick symbol lookup showing callers and callees.
func (m *ChatModel) handleGraphCommand(symbol string) string {
	if symbol == "" {
		return "**Usage:** `/graph <symbol>`\n\n" +
			"Look up a symbol in the code graph.\n" +
			"Shows callers, callees, and file location.\n\n" +
			"**Examples:**\n```\n/graph handleSearch\n/graph pkg.MyStruct.Method\n```"
	}

	// Get GraphDB from the searcher.
	searcher := m.chat.GetSearcher()
	ls, ok := searcher.(*gleann.LeannSearcher)
	if !ok {
		return "⚠ Graph lookup requires a single index (not multi-index mode)."
	}

	db := ls.GraphDB()
	if db == nil {
		return "⚠ No graph database available. Build index with `--graph` flag."
	}

	callees, ceErr := db.Callees(symbol)
	callers, crErr := db.Callers(symbol)

	if ceErr != nil && crErr != nil {
		return fmt.Sprintf("⚠ Symbol `%s` not found in graph.", symbol)
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("**Graph: %s**\n\n", symbol))

	if len(callers) > 0 {
		sb.WriteString(fmt.Sprintf("**Callers** (%d):\n", len(callers)))
		for _, c := range callers {
			sb.WriteString(fmt.Sprintf("  ← `%s` (%s)\n", c.FQN, c.Kind))
		}
	} else {
		sb.WriteString("**Callers:** none\n")
	}

	sb.WriteString("\n")

	if len(callees) > 0 {
		sb.WriteString(fmt.Sprintf("**Callees** (%d):\n", len(callees)))
		for _, c := range callees {
			sb.WriteString(fmt.Sprintf("  → `%s` (%s)\n", c.FQN, c.Kind))
		}
	} else {
		sb.WriteString("**Callees:** none\n")
	}

	return sb.String()
}

func (m ChatModel) handleSlashCommand(input string) (tea.Model, tea.Cmd, bool) {
	switch {
	case input == "/quit" || input == "/exit":
		m.quitting = true
		return m, tea.Quit, true

	case input == "/clear":
		m.memNotice.reset()
		m.messages = m.messages[:1]
		m.chat.ClearHistory()
		m.transcript.begin(nil)
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/settings":
		m.openSettings()
		m.textarea.Reset()
		m.textarea.Blur()
		return m, nil, true

	case input == "/help":
		m.messages = append(m.messages, chatMsg{
			role: "system",
			content: "Commands: /clear • /new • /settings • /history • /help • /quit\n" +
				"Sampling: /repeat <val> — set repetition penalty (e.g. 1.1, 1.2)\n" +
				"Memory:   /remember <text> • /forget <query> • /memories\n" +
				"Media:    /image <path> — queue image for next message\n" +
				"          /screenshot — capture screen/clipboard to analyze\n" +
				"          /audio <path> • /video <path> • /pdf <path> — queue it for the next message\n" +
				"Files:    /attach <path> — add file/dir to session context • /detach <path>\n" +
				"Index:    /index <name> — switch index • /index add <name> • /index info — show stats\n" +
				"Code:     /graph <symbol> — callers and callees • /script <task> — write a script for a task\n" +
				"Budget:   /budget — show token usage\n" +
				"Shortcuts: ctrl+s settings • f3 mouse toggle • pgup/pgdn scroll • esc cancel/clear/back",
		})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/history":
		store := conversations.DefaultStore()
		items, err := store.List()
		if err != nil || len(items) == 0 {
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: "No saved conversations found.",
			})
			m.textarea.Reset()
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()
			return m, nil, true
		}
		m.historyItems = items
		m.historyCursor = 0
		m.showHistory = true
		m.textarea.Reset()
		m.textarea.Blur()
		return m, nil, true

	case strings.HasPrefix(input, "/repeat ") || strings.HasPrefix(input, "/repeat-penalty ") || strings.HasPrefix(input, "/penalty "):
		var valStr string
		if strings.HasPrefix(input, "/repeat ") {
			valStr = strings.TrimPrefix(input, "/repeat ")
		} else if strings.HasPrefix(input, "/repeat-penalty ") {
			valStr = strings.TrimPrefix(input, "/repeat-penalty ")
		} else {
			valStr = strings.TrimPrefix(input, "/penalty ")
		}
		valStr = strings.TrimSpace(valStr)
		val, err := strconv.ParseFloat(valStr, 64)
		if err != nil || val < 0.5 || val > 3.0 {
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: "Usage: /repeat <value> (e.g. 1.0, 1.1, 1.2 — typical range 1.0 - 2.0)",
			})
		} else {
			m.repeatPenalty = val
			m.chat.SetRepeatPenalty(val)
			m.settingsBase.repeatPenalty = val
			_ = UpdateConfig(func(cfg *OnboardResult) {
				cfg.RepeatPenalty = val
			})
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: fmt.Sprintf("✅ Repetition penalty set to %.2f", val),
			})
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/remember "):
		text := strings.TrimPrefix(input, "/remember ")
		text = strings.TrimSpace(text)
		if text == "" || m.memoryMgr == nil {
			msg := "Usage: /remember <important information>"
			if m.memoryMgr == nil {
				msg = "⚠ Memory system unavailable"
			}
			m.messages = append(m.messages, chatMsg{role: "system", content: msg})
		} else {
			block, err := m.memoryMgr.Remember(text)
			if err != nil {
				m.messages = append(m.messages, chatMsg{role: "system", content: "⚠ Error: " + err.Error()})
			} else {
				m.messages = append(m.messages, chatMsg{
					role:    "system",
					content: fmt.Sprintf("✅ Remembered [%s]: %s", block.ID[:8], text),
				})
			}
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/forget "):
		query := strings.TrimPrefix(input, "/forget ")
		query = strings.TrimSpace(query)
		if query == "" || m.memoryMgr == nil {
			msg := "Usage: /forget <query or ID>"
			if m.memoryMgr == nil {
				msg = "⚠ Memory system unavailable"
			}
			m.messages = append(m.messages, chatMsg{role: "system", content: msg})
		} else {
			var count int
			var err error
			if rest, ok := strings.CutPrefix(query, "--all "); ok && strings.TrimSpace(rest) != "" {
				query = strings.TrimSpace(rest)
				count, err = m.memoryMgr.ForgetAll(query)
			} else {
				count, err = m.memoryMgr.Forget(query)
			}
			if err != nil {
				m.messages = append(m.messages, chatMsg{role: "system", content: "⚠ " + err.Error()})
			} else {
				m.messages = append(m.messages, chatMsg{
					role:    "system",
					content: fmt.Sprintf("🗑 Forgot %d memory block(s) matching %q", count, query),
				})
			}
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/memories":
		if m.memoryMgr == nil {
			m.messages = append(m.messages, chatMsg{role: "system", content: "⚠ Memory system unavailable"})
		} else {
			blocks, err := m.memoryMgr.List("")
			if err != nil || len(blocks) == 0 {
				m.messages = append(m.messages, chatMsg{role: "system", content: "No memories stored."})
			} else {
				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("🧠 Memories (%d):\n", len(blocks)))
				for _, b := range blocks {
					label := textcut.Bytes(b.Label, 12)
					content := b.Content
					content = textcut.Fit(content, 60)
					sb.WriteString(fmt.Sprintf("  [%s] %-8s %-12s %s\n", b.ID[:8], b.Tier, label, content))
				}
				m.messages = append(m.messages, chatMsg{role: "system", content: sb.String()})
			}
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/new":
		m.memNotice.reset()
		m.messages = m.messages[:0]
		m.chat.ClearHistory()
		m.transcript.begin(nil)
		m.pendingImages = nil
		m.attachedFiles = nil
		m.tokensSent = 0
		m.tokensReceived = 0
		m.messages = append(m.messages, chatMsg{
			role:    "system",
			content: fmt.Sprintf("🆕 New conversation started — index %q, model: %s", m.indexName, m.modelName),
		})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/image":
		result := m.handleImageCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/screenshot" || input == "/shot" || input == "/paste-image":
		result := m.handleScreenshotCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/screenshot "):
		arg := strings.TrimSpace(strings.TrimPrefix(input, "/screenshot "))
		result := m.handleScreenshotCommand(arg)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/image "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/image "))
		result := m.handleImageCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/audio "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/audio "))
		result := m.handleAudioCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/attach "):
		args := strings.TrimSpace(strings.TrimPrefix(input, "/attach "))
		result := m.handleAttachCommand(args)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/attach":
		result := m.handleAttachCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/detach "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/detach "))
		result := m.handleDetachCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/index "):
		args := strings.TrimSpace(strings.TrimPrefix(input, "/index "))
		result := m.handleIndexCommand(args)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/index":
		result := m.handleIndexCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/budget":
		result := m.handleBudgetCommand()
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/script "):
		task := strings.TrimSpace(strings.TrimPrefix(input, "/script "))
		ctx, cancel := context.WithCancel(context.Background())
		m.cancelScript = cancel
		m.waiting = true
		m.messages = append(m.messages, chatMsg{role: "system", content: "Generating a script… (esc cancels)"})
		m.textarea.Reset()
		m.textarea.Blur()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		chat := m.chat
		return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
			defer cancel()
			return scriptDoneMsg{result: generateScript(ctx, chat, task)}
		}), true

	case input == "/script":
		m.messages = append(m.messages, chatMsg{role: "system", content: scriptUsage})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/video "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/video "))
		result := m.handleVideoCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/pdf "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/pdf "))
		result := m.handlePDFCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/pdf":
		result := m.handlePDFCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/graph "):
		symbol := strings.TrimSpace(strings.TrimPrefix(input, "/graph "))
		result := m.handleGraphCommand(symbol)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/graph":
		result := m.handleGraphCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true
	}
	reply := m.unknownCommandReply(input)
	if reply == "" {
		return m, nil, false
	}
	// The text stays in the input, to be completed or corrected.
	m.messages = append(m.messages, chatMsg{role: "system", content: reply})
	m.viewport.SetContent(m.renderMessages())
	m.viewport.GotoBottom()
	return m, nil, true
}

// unknownCommandReply answers input that starts like a command but was not
// run: a command without its argument, or no command at all. It is "" for text
// that is meant for the model, such as a question that starts with a path.
func (m *ChatModel) unknownCommandReply(input string) string {
	name, _, _ := strings.Cut(input, " ")
	name, _, _ = strings.Cut(name, "\n")
	switch name {
	case "/repeat", "/repeat-penalty", "/penalty":
		return "Usage: " + name + " <value> (e.g. 1.0, 1.1, 1.2 — typical range 1.0 - 2.0)"
	case "/remember":
		return "Usage: /remember <important information>"
	case "/forget":
		return "Usage: /forget <query or ID> (--all <query> removes every match)"
	case "/audio":
		return m.handleAudioCommand("")
	case "/video":
		return m.handleVideoCommand("")
	case "/detach":
		return m.handleDetachCommand("")
	case "/quit", "/exit", "/clear", "/settings", "/help", "/history", "/memories", "/new", "/budget":
		return name + " takes no argument."
	}
	word := strings.TrimPrefix(name, "/")
	if word == name || word == "" || strings.ContainsFunc(word, func(r rune) bool {
		return r != '-' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		return "" // no slash, or a path
	}
	if _, err := os.Stat(name); err == nil {
		return "" // a directory at the root, such as /home
	}
	return fmt.Sprintf("Unknown command %s: not sent to the model. /help lists the commands.", name)
}
