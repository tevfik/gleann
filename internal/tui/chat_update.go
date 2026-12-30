package tui

import (
	"context"
	"strings"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

// ── Update ─────────────────────────────────────────────────────

func (m ChatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tea.WindowSizeMsg:
		// The chat behind an open overlay must fit the new size as well.
	case streamStartMsg, streamTokenMsg, streamDoneMsg, streamErrorMsg, answerMsg, scriptDoneMsg, spinner.TickMsg:
		// A running answer goes on behind an open overlay: each message asks
		// for the next one, so a dropped one would end it for good.
	default:
		// ── Settings overlay routes ──
		if m.showSettings {
			return m.updateSettings(msg)
		}

		// ── History overlay routes ──
		if m.showHistory {
			return m.updateHistory(msg)
		}
	}

	var (
		vpCmd tea.Cmd
		taCmd tea.Cmd
		spCmd tea.Cmd
	)

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m = m.relayout()
		return m, nil

	case tea.MouseWheelMsg:
		if !m.mouseEnabled {
			return m, nil
		}
		mouse := msg.Mouse()
		if mouse.Button == tea.MouseWheelUp {
			m.viewport.ScrollUp(3)
		} else if mouse.Button == tea.MouseWheelDown {
			m.viewport.ScrollDown(3)
		}
		return m, nil

	case tea.MouseClickMsg, tea.MouseReleaseMsg, tea.MouseMotionMsg:
		if !m.mouseEnabled {
			return m, nil
		}
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "esc":
			if m.cancelScript != nil {
				m.cancelScript() // scriptDoneMsg follows
				return m, nil
			}
			if m.cancelAnswer != nil {
				m.cancelAnswer() // streamErrorMsg follows
				return m, nil
			}
			// If textarea has content, clear it first.
			// Only quit on ESC when input is already empty.
			if m.textarea.Value() != "" {
				m.textarea.Reset()
				return m, nil
			}
			m.quitting = true
			return m, tea.Quit

		case "ctrl+u":
			// Clear current line (standard terminal shortcut).
			m.textarea.Reset()
			return m, nil

		// ── Viewport scroll — intercepted before textarea eats them ──
		case "pgup", "ctrl+b":
			m.viewport.HalfPageUp()
			return m, nil

		case "pgdown", "ctrl+d":
			m.viewport.HalfPageDown()
			return m, nil

		// A terminal sends ctrl+m as enter, so it only works where the
		// keyboard protocol tells them apart.
		case "f3", "ctrl+m":
			// Toggle mouse capture: ON = viewport scroll with wheel, OFF = native text selection.
			m.mouseEnabled = !m.mouseEnabled
			status := "Mouse OFF — select text with mouse, scroll with PgUp/PgDn"
			if m.mouseEnabled {
				status = "Mouse ON — scroll with mouse wheel, Shift+drag to select text"
			}
			m.messages = append(m.messages, chatMsg{role: "system", content: status})
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()
			return m, nil

		case "ctrl+s":
			// Toggle settings panel.
			m.openSettings()
			m.textarea.Blur()
			return m, nil

		case "enter":
			if m.waiting {
				return m, nil
			}
			input := strings.TrimSpace(m.textarea.Value())
			if input == "" {
				return m, nil
			}

			// Slash commands.
			m2, cmd2, handled := m.handleSlashCommand(input)
			if handled {
				return m2, cmd2
			}

			// Send message to LLM with streaming.
			// If we have pending images, use multimodal streaming.
			m.messages = append(m.messages, chatMsg{role: "user", content: input})
			m.textarea.Reset()
			m.textarea.Blur()
			m.waiting = true
			m.streamingAnswer.Reset()

			// Add placeholder assistant message for streaming tokens.
			m.messages = append(m.messages, chatMsg{role: "assistant", content: ""})

			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()

			// Track approximate token budget.
			m.tokensSent += len(input) / 4 // rough char-to-token ratio

			// Consume pending images if any.
			images := m.pendingImages
			m.pendingImages = nil

			ctx, cancel := context.WithCancel(context.Background())
			m.cancelAnswer = cancel
			return m, tea.Batch(m.spinner.Tick, m.askLLMStreamWithMedia(ctx, input, images))
		}

	case streamStartMsg:
		// Initialize streaming: store channel and wait for first token.
		m.streamChan = msg.tokenChan
		if msg.notice != "" {
			// Keep the streaming placeholder last: tokens fill the last assistant message.
			note := chatMsg{role: "system", content: msg.notice}
			if n := len(m.messages); n > 0 && m.messages[n-1].role == "assistant" {
				m.messages = append(m.messages[:n-1], note, m.messages[n-1])
			} else {
				m.messages = append(m.messages, note)
			}
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()
		}
		return m, waitForToken(m.streamChan)

	case streamTokenMsg:
		if m.waiting {
			// Accumulate token and update last message (assistant).
			m.streamingAnswer.WriteString(msg.token)
			// A system line may land after the placeholder: fill the last assistant message.
			for i := len(m.messages) - 1; i >= 0; i-- {
				if m.messages[i].role == "assistant" {
					m.messages[i].content = m.streamingAnswer.String()
					break
				}
			}
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()

			// Wait for next token from the same channel.
			return m, waitForToken(m.streamChan)
		}
		return m, nil

	case streamDoneMsg:
		m.requestEnded()
		m.endAnswer()
		m.transcript.save(m.chat, m.scope(), m.modelName)
		// Track approximate received tokens.
		m.tokensReceived += m.streamingAnswer.Len() / 4
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		// Reset textarea to clear any ANSI escape codes that may have leaked.
		m.textarea.Reset()
		focusCmd := m.textarea.Focus()
		return m, focusCmd

	case streamErrorMsg:
		m.requestEnded()
		m.endAnswer()
		// Remove the incomplete answer; a system line may have landed after it.
		for i := len(m.messages) - 1; i >= 0 && m.messages[i].role != "user"; i-- {
			if m.messages[i].role == "assistant" {
				m.messages = append(m.messages[:i:i], m.messages[i+1:]...)
				break
			}
		}
		note := "⚠ Error: " + msg.err.Error()
		if msg.err.Error() == errAnswerCancelled.Error() {
			note = "Answer cancelled."
		}
		m.messages = append(m.messages, chatMsg{role: "system", content: note})
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		focusCmd := m.textarea.Focus()
		return m, focusCmd

	case scriptDoneMsg:
		m.requestEnded()
		m.cancelScript = nil
		m.messages = append(m.messages, chatMsg{role: "system", content: msg.result})
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, m.textarea.Focus()

	case answerMsg:
		// Fallback for non-streaming mode (shouldn't happen anymore).
		m.waiting = false
		if msg.err != nil {
			m.err = msg.err
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: "⚠ Error: " + msg.err.Error(),
			})
		} else {
			m.messages = append(m.messages, chatMsg{
				role:    "assistant",
				content: msg.content,
			})
		}
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		focusCmd := m.textarea.Focus()
		return m, focusCmd

	case spinner.TickMsg:
		if m.waiting {
			m.spinner, spCmd = m.spinner.Update(msg)
			return m, spCmd
		}
		return m, nil
	}

	// Forward to sub-components.
	if !m.waiting {
		m.textarea, taCmd = m.textarea.Update(msg)
	}
	m.viewport, vpCmd = m.viewport.Update(msg)

	return m, tea.Batch(vpCmd, taCmd, spCmd)
}
