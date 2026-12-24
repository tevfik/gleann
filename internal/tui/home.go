package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// BuildVersion is set by cmd/gleann from ldflags so the home screen footer
// displays the real build version instead of a hardcoded literal.
var BuildVersion string

// Screen represents the active screen.
type Screen int

const (
	ScreenHome Screen = iota
	ScreenOnboard
	ScreenChat
	ScreenIndexes
	ScreenPlugins
	ScreenUpdate
)

// menuItem defines a main-menu option.
type menuItem struct {
	title string
	desc  string
	icon  string
}

var menuItems = []menuItem{
	{title: "Setup", desc: "Configure providers, models & paths", icon: "⚙ "},
	{title: "Chat", desc: "Interactive RAG-powered Q&A", icon: "💬"},
	{title: "Indexes", desc: "List & manage your indexes", icon: "📚"},
	{title: "Plugins", desc: "Install & manage plugins", icon: "🔌"},
	{title: "Update", desc: "Update gleann from the latest release", icon: "⬆ "},
	{title: "Quit", desc: "Exit gleann", icon: "👋"},
}

// HomeModel is the main hub of the TUI.
type HomeModel struct {
	cursor   int
	width    int
	height   int
	quitting bool
	chosen   Screen
}

// NewHomeModel creates a new home screen model.
func NewHomeModel() HomeModel {
	return HomeModel{}
}

func (m HomeModel) Init() tea.Cmd {
	return nil
}

func (m HomeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			m.quitting = true
			return m, tea.Quit

		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}

		case "down", "j":
			if m.cursor < len(menuItems)-1 {
				m.cursor++
			}

		case "enter":
			switch m.cursor {
			case 0: // Setup
				m.chosen = ScreenOnboard
				return m, tea.Quit
			case 1: // Chat
				m.chosen = ScreenChat
				return m, tea.Quit
			case 2: // Indexes
				m.chosen = ScreenIndexes
				return m, tea.Quit
			case 3: // Plugins
				m.chosen = ScreenPlugins
				return m, tea.Quit
			case 4: // Update
				m.chosen = ScreenUpdate
				return m, tea.Quit
			case 5: // Quit
				m.quitting = true
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

// Chosen returns the screen the user picked.
func (m HomeModel) Chosen() Screen {
	return m.chosen
}

// Quitting returns whether the user wants to quit.
func (m HomeModel) Quitting() bool {
	return m.quitting
}

func (m HomeModel) View() tea.View {
	if m.quitting {
		return tea.NewView("\n  " + lipgloss.NewStyle().Foreground(ColorMuted).Render("Bye! 👋") + "\n")
	}

	var b strings.Builder

	// A terminal cuts what does not fit at the top, with the selected item in
	// it: leave out the logo first, then the descriptions.
	logo := Logo() + "\n" + SubtitleStyle.Render("  Lightweight Vector Database with Graph-Based Recomputation") + "\n\n"
	menuHeight := 3*len(menuItems) + 3
	if m.height == 0 || m.height >= menuHeight+lipgloss.Height(logo) {
		b.WriteString(logo)
	}
	compact := m.height > 0 && m.height < menuHeight

	// Menu.
	for i, item := range menuItems {
		cursor := "  "
		style := NormalItemStyle
		descSt := DescStyle

		if i == m.cursor {
			cursor = ActiveItemStyle.Render("▸ ")
			style = ActiveItemStyle
			descSt = ActiveDescStyle
		}

		title := style.Render(fmt.Sprintf("%s %s", item.icon, item.title))
		desc := descSt.Render(item.desc)

		b.WriteString(cursor + title + "\n")
		if !compact {
			b.WriteString("    " + desc + "\n\n")
		}
	}

	// Footer.
	verStr := BuildVersion
	if verStr == "" {
		verStr = "dev"
	}
	if !strings.HasPrefix(verStr, "v") && verStr != "dev" {
		verStr = "v" + verStr
	}
	ver := lipgloss.NewStyle().Foreground(ColorMuted).Render(verStr)
	help := HelpStyle.Render("  ↑/↓ navigate • enter select • q quit")
	b.WriteString(help + "  " + ver + "\n")

	return tea.NewView(b.String())
}
