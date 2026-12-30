package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tevfik/gleann/internal/textcut"
	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ── History Browser ────────────────────────────────────────────

func (m ChatModel) updateHistory(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if m.historyAsk && msg.String() != "ctrl+c" {
			m.historyAsk = false
			if saysYes(msg.String()) {
				return m.deleteConversation()
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "esc", "q":
			m.showHistory = false
			focusCmd := m.textarea.Focus()
			return m, focusCmd

		case "up", "k":
			if m.historyCursor > 0 {
				m.historyCursor--
			}

		case "down", "j":
			if m.historyCursor < len(m.historyItems)-1 {
				m.historyCursor++
			}

		case "enter":
			// Load selected conversation into chat.
			if m.historyCursor < len(m.historyItems) {
				conv := m.historyItems[m.historyCursor]
				store := conversations.DefaultStore()
				full, err := store.Load(conv.ID)
				if err != nil {
					m.messages = append(m.messages, chatMsg{
						role:    "system",
						content: "⚠ Error loading conversation: " + err.Error(),
					})
				} else {
					m.memNotice.reset()
					m.messages = m.messages[:0]
					// Restore messages from conversation.
					for _, msg := range full.Messages {
						if msg.Role == "system" && msg.Content != "" {
							m.systemPrompt = msg.Content
							continue
						}
						m.messages = append(m.messages, chatMsg{
							role:    msg.Role,
							content: msg.Content,
						})
					}
					m.chat.ClearHistory()
					m.transcript.begin(full)
					// Replay into LLM history.
					for _, msg := range full.Messages {
						m.chat.AppendHistory(gleann.ChatMessage{
							Role:    msg.Role,
							Content: msg.Content,
						})
					}
					m.messages = append(m.messages, chatMsg{
						role:    "system",
						content: fmt.Sprintf("Loaded conversation: %s (%d messages)", full.Title, len(full.Messages)),
					})
				}
				m.showHistory = false
				m.viewport.SetContent(m.renderMessages())
				m.viewport.GotoBottom()
				focusCmd := m.textarea.Focus()
				return m, focusCmd
			}

		case "d", "delete":
			m.historyAsk = m.historyCursor < len(m.historyItems)
		}
	}
	return m, nil
}

// deleteConversation removes the highlighted conversation from the store.
func (m ChatModel) deleteConversation() (tea.Model, tea.Cmd) {
	if m.historyCursor >= len(m.historyItems) {
		return m, nil
	}
	store := conversations.DefaultStore()
	note := "All conversations deleted."
	if err := store.Delete(m.historyItems[m.historyCursor].ID); err != nil {
		note = "⚠ Conversation not deleted: " + err.Error()
	} else {
		// Refresh list.
		m.historyItems, _ = store.List()
		if m.historyCursor >= len(m.historyItems) && m.historyCursor > 0 {
			m.historyCursor--
		}
		if len(m.historyItems) > 0 {
			return m, nil
		}
	}
	m.showHistory = false
	m.messages = append(m.messages, chatMsg{role: "system", content: note})
	m.viewport.SetContent(m.renderMessages())
	m.viewport.GotoBottom()
	focusCmd := m.textarea.Focus()
	return m, focusCmd
}

func (m ChatModel) viewHistory() string {
	var b strings.Builder

	b.WriteString("\n")
	b.WriteString(TitleStyle.Render(" 📂 Conversation History "))
	b.WriteString("\n\n")

	if len(m.historyItems) == 0 {
		b.WriteString("  No saved conversations.\n")
	} else {
		var lines []string
		for i, conv := range m.historyItems {
			active := i == m.historyCursor
			shortID := conv.ID
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			title := conv.Title
			title = textcut.Fit(title, 40)

			idStyle := lipgloss.NewStyle().Foreground(ColorMuted)
			titleStyle := lipgloss.NewStyle().Foreground(ColorPrimary)
			metaStyle := lipgloss.NewStyle().Foreground(ColorDimFg)
			if active {
				titleStyle = titleStyle.Bold(true).Foreground(ColorAccent)
			}

			prefix := "  "
			if active {
				prefix = "▸ "
			}

			msgCount := len(conv.Messages)
			age := conv.UpdatedAt.Format("Jan 02 15:04")
			indexLabel := conv.IndexLabel()
			if indexLabel == "" {
				indexLabel = "—"
			}

			line := fmt.Sprintf("%s%s %s  %s  %s  %d msgs",
				prefix,
				idStyle.Render(shortID),
				titleStyle.Render(title),
				metaStyle.Render(indexLabel),
				metaStyle.Render(age),
				msgCount,
			)
			lines = append(lines, line)
		}
		b.WriteString(strings.Join(window(lines, m.historyCursor, m.height-7), "\n") + "\n")
	}

	b.WriteString("\n")
	if m.historyAsk {
		title := textcut.Fit(m.historyItems[m.historyCursor].Title, 40)
		b.WriteString(ErrorBadge.Render(fmt.Sprintf("  Delete %q? [y/N]", title)) + "\n")
		return b.String()
	}
	hintStyle := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(2)
	b.WriteString(hintStyle.Render("↑↓ navigate • enter load • d delete • esc back") + "\n")
	return b.String()
}
