package tui

import (
	"fmt"
	"image/color"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/glamour"
	"github.com/tevfik/gleann/internal/textcut"
)

// ── Layout ─────────────────────────────────────────────────────

func (m ChatModel) relayout() ChatModel {
	headerH := 3
	inputH := 6
	helpH := 2
	vpHeight := m.height - headerH - inputH - helpH
	if vpHeight < 4 {
		vpHeight = 4
	}
	vpWidth := m.width - 4
	if vpWidth < 20 {
		vpWidth = 20
	}

	if !m.ready {
		m.viewport = viewport.New(viewport.WithWidth(vpWidth), viewport.WithHeight(vpHeight))
		// Restore viewport scroll keybindings so ↑/↓/PgUp/PgDn scroll chat history.
		// We use separate keys here to avoid stealing ↑/↓ from textarea.
		m.viewport.KeyMap = viewport.KeyMap{
			PageDown:     key.NewBinding(key.WithKeys("pgdown"), key.WithHelp("pgdown", "scroll down")),
			PageUp:       key.NewBinding(key.WithKeys("pgup"), key.WithHelp("pgup", "scroll up")),
			HalfPageUp:   key.NewBinding(key.WithKeys("ctrl+u"), key.WithHelp("ctrl+u", "½ page up")),
			HalfPageDown: key.NewBinding(key.WithKeys("ctrl+d"), key.WithHelp("ctrl+d", "½ page down")),
		}
		m.viewport.SetContent(m.renderMessages())
		m.ready = true
	} else {
		m.viewport.SetWidth(vpWidth)
		m.viewport.SetHeight(vpHeight)
	}
	m.textarea.SetWidth(vpWidth - inputFrame)
	return m
}

// inputFrame is what inputBox adds to the width of an input.
const inputFrame = 4

// inputBox draws the border of a text area. As the area's own base style it
// would be drawn twice around the placeholder.
func inputBox(view string, border color.Color) string {
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).Padding(0, 1).Render(view)
}

// ── Render ─────────────────────────────────────────────────────

func (m ChatModel) renderMessages() string {
	var b strings.Builder
	maxW := m.width - 12
	if maxW < 30 {
		maxW = 60
	}

	for i, msg := range m.messages {
		switch msg.role {
		case "system":
			sys := lipgloss.NewStyle().
				Foreground(ColorMuted).
				Italic(true).
				Width(maxW).
				Render("  ℹ  " + msg.content)
			b.WriteString(sys + "\n\n")

		case "user":
			label := lipgloss.NewStyle().
				Foreground(ColorPrimary).
				Bold(true).
				Render("  You")
			bubble := UserBubbleStyle.Width(maxW).Render(msg.content)
			b.WriteString(label + "\n" + bubble + "\n\n")

		case "assistant":
			label := lipgloss.NewStyle().
				Foreground(ColorSecondary).
				Bold(true).
				Render("  ⚡ gleann")
			// During streaming, skip expensive glamour rendering for the active message.
			isStreamingMsg := m.waiting && i == len(m.messages)-1
			var rendered string
			if isStreamingMsg {
				rendered = msg.content // plain text while streaming
			} else {
				rendered = renderMarkdownContent(msg.content, maxW)
			}
			bubble := AssistantBubbleStyle.Width(maxW).Render(rendered)
			b.WriteString(label + "\n" + bubble + "\n\n")
		}
	}

	if m.waiting {
		b.WriteString("  " + m.spinner.View() + " Thinking...\n")
	}

	return b.String()
}

func (m ChatModel) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	if !m.ready {
		return tea.NewView("\n  Initializing...\n")
	}

	// Settings overlay.
	if m.showSettings {
		return tea.NewView(m.viewSettings())
	}

	// History overlay.
	if m.showHistory {
		return tea.NewView(m.viewHistory())
	}

	var b strings.Builder

	// Header.
	header := lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true).
		Render("⚡ gleann chat")
	indexBadge := lipgloss.NewStyle().
		Foreground(ColorSecondary).
		Render(fmt.Sprintf(" [%s]", strings.Join(append([]string{m.indexName}, m.activeIndexes...), "+")))
	modelBadge := lipgloss.NewStyle().
		Foreground(ColorMuted).
		Render(fmt.Sprintf(" • %s", m.modelName))
	tempBadge := lipgloss.NewStyle().
		Foreground(ColorAccent).
		Render(fmt.Sprintf(" • t=%.1f", m.temperature))
	repBadge := ""
	if m.repeatPenalty > 0 {
		repBadge = lipgloss.NewStyle().
			Foreground(ColorAccent).
			Render(fmt.Sprintf(" • rep=%.2f", m.repeatPenalty))
	}
	// Token budget badge.
	budgetBadge := ""
	if m.tokensSent > 0 || m.tokensReceived > 0 {
		total := m.tokensSent + m.tokensReceived
		if m.contextLimit > 0 {
			pct := total * 100 / m.contextLimit
			color := ColorMuted
			if pct >= 80 {
				color = ColorAccent // warn color
			}
			budgetBadge = lipgloss.NewStyle().
				Foreground(color).
				Render(fmt.Sprintf(" • ~%dk/%dk tok (%d%%)", total/1000, m.contextLimit/1000, pct))
		} else {
			budgetBadge = lipgloss.NewStyle().
				Foreground(ColorMuted).
				Render(fmt.Sprintf(" • ~%dk tok", total/1000))
		}
	}
	// Pending images indicator.
	imageBadge := ""
	if len(m.pendingImages) > 0 {
		imageBadge = lipgloss.NewStyle().
			Foreground(ColorAccent).
			Render(fmt.Sprintf(" • 📷×%d", len(m.pendingImages)))
	}
	// Attached files indicator.
	attachBadge := ""
	if len(m.attachedFiles) > 0 {
		attachBadge = lipgloss.NewStyle().
			Foreground(ColorSecondary).
			Render(fmt.Sprintf(" • 📎×%d", len(m.attachedFiles)))
	}

	b.WriteString(cutLine(header+indexBadge+modelBadge+imageBadge+attachBadge+budgetBadge+tempBadge+repBadge, m.width, 1) + "\n")
	sep := lipgloss.NewStyle().Foreground(ColorMuted).Render(strings.Repeat("─", max(0, m.width-2)))
	b.WriteString(sep + "\n")

	// Viewport with scrollbar.
	vpContent := m.viewport.View()
	scrollbar := m.renderScrollbar()
	// Join viewport lines with scrollbar column.
	vpLines := strings.Split(vpContent, "\n")
	sbLines := strings.Split(scrollbar, "\n")
	// Ensure equal line count.
	for len(sbLines) < len(vpLines) {
		sbLines = append(sbLines, "│")
	}
	for i, line := range vpLines {
		sb := ""
		if i < len(sbLines) {
			sb = sbLines[i]
		}
		b.WriteString(line + " " + sb + "\n")
	}

	// Input area.
	border := ColorMuted
	if m.textarea.Focused() {
		border = ColorPrimary
	}
	b.WriteString(inputBox(m.textarea.View(), border))
	b.WriteString("\n")

	// Help.
	mouseLabel := "mouse:off"
	if m.mouseEnabled {
		mouseLabel = "mouse:on"
	}
	esc := "esc clear/back"
	if m.waiting {
		esc = "esc cancel"
	}
	help := HelpStyle.Render(fmt.Sprintf(" enter send • pgup/pgdn scroll • ctrl+s settings • f3 %s • %s", mouseLabel, esc))
	b.WriteString(help)

	v := tea.NewView(b.String())
	// Always use alt-screen. Mouse capture toggled by F3.
	v.AltScreen = true
	if m.mouseEnabled {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}

// renderScrollbar draws a minimal vertical scrollbar for the viewport.
func (m ChatModel) renderScrollbar() string {
	h := m.viewport.Height()
	if h <= 0 {
		return ""
	}

	totalLines := m.viewport.TotalLineCount()
	visibleLines := h

	thumbStyle := lipgloss.NewStyle().Foreground(ColorPrimary)
	trackStyle := lipgloss.NewStyle().Foreground(ColorMuted)

	// If all content fits, show a full-height thumb.
	if totalLines <= visibleLines {
		lines := make([]string, h)
		for i := range lines {
			lines[i] = trackStyle.Render("│")
		}
		return strings.Join(lines, "\n")
	}

	// Calculate thumb size and position.
	thumbSize := max(1, visibleLines*visibleLines/totalLines)
	scrollOffset := m.viewport.ScrollPercent()
	maxOffset := float64(totalLines - visibleLines)
	thumbTop := 0
	if maxOffset > 0 {
		thumbTop = int(scrollOffset * float64(h-thumbSize))
	}
	thumbBottom := thumbTop + thumbSize

	lines := make([]string, h)
	for i := range lines {
		if i >= thumbTop && i < thumbBottom {
			lines[i] = thumbStyle.Render("▓")
		} else {
			lines[i] = trackStyle.Render("│")
		}
	}
	return strings.Join(lines, "\n")
}

// renderMarkdownContent renders markdown text using glamour for rich terminal display.
// Falls back to plain text if rendering fails.
func renderMarkdownContent(content string, width int) string {
	if width < 20 {
		width = 80
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStylePath("dark"), // Use fixed style instead of auto to avoid OSC codes
		glamour.WithWordWrap(width-4), // leave some padding
	)
	if err != nil {
		return content
	}
	rendered, err := r.Render(content)
	if err != nil {
		return content
	}
	return strings.TrimSpace(rendered)
}

// truncStr truncates a string to maxLen characters, appending "..." if truncated.
func truncStr(s string, maxLen int) string {
	return textcut.Fit(s, maxLen)
}
