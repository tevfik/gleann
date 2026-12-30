package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tevfik/gleann/pkg/gleann"
)

// IndexListModel shows available indexes for selection (used before chat).
type IndexListModel struct {
	indexes  []gleann.IndexMeta
	cursor   int
	width    int
	height   int
	selected string
	quitting bool
	skipped  bool // user chose "no index" (pure LLM mode)
	err      error
}

// NewIndexListModel creates an index list model.
func NewIndexListModel(indexDir string) IndexListModel {
	indexes, err := gleann.ListIndexes(indexDir)
	return IndexListModel{
		indexes: indexes,
		err:     err,
	}
}

func (m IndexListModel) Init() tea.Cmd { return nil }

func (m IndexListModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "esc", "q":
			m.quitting = true
			return m, tea.Quit

		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "enter", "space", " ":
			// Cursor past all real indexes → "no index" option.
			if m.cursor >= len(m.indexes) {
				m.skipped = true
			} else if len(m.indexes) > 0 {
				m.selected = m.indexes[m.cursor].Name
			} else {
				// no indexes at all, Enter also skips to LLM mode
				m.skipped = true
			}
			return m, tea.Quit
		case "down", "j":
			// +1 for the "no index" row
			if m.cursor < len(m.indexes) {
				m.cursor++
			}
		}
	}
	return m, nil
}

// Selected returns the chosen index name (empty if cancelled or skipped).
func (m IndexListModel) Selected() string {
	if m.quitting {
		return ""
	}
	return m.selected
}

// Quitting returns true when the user pressed esc/q/ctrl+c to cancel.
func (m IndexListModel) Quitting() bool {
	return m.quitting
}

// Skipped returns true when the user chose "Continue without index" (pure LLM).
func (m IndexListModel) Skipped() bool {
	return m.skipped
}

func (m IndexListModel) View() tea.View {
	header := "\n" + TitleStyle.Render(" 📚 Select an Index ") + "\n\n"

	if m.err != nil {
		return tea.NewView(header + ErrorBadge.Render(wrapText(fmt.Sprintf("Error: %v", m.err), m.width-2, "  ")) + "\n\n" +
			HelpStyle.Render("  esc back"))
	}

	noIdx := lipgloss.NewStyle().Foreground(lipgloss.Color("#7C9EFF")).Render("Continue without index (pure LLM)")
	if len(m.indexes) == 0 {
		return tea.NewView(header + lipgloss.NewStyle().Foreground(ColorMuted).Render("  No indexes found.") + "\n" +
			ActiveItemStyle.Render("▸ ") + noIdx + "\n\n" +
			HelpStyle.Render("  enter continue • esc back"))
	}

	var lines []string
	for i, idx := range m.indexes {
		cursor := "  "
		nameStyle := NormalItemStyle
		if i == m.cursor {
			cursor = ActiveItemStyle.Render("▸ ")
			nameStyle = ActiveItemStyle
		}
		name := nameStyle.Render(idx.Name)
		info := lipgloss.NewStyle().Foreground(ColorDimFg).Render(
			fmt.Sprintf("  %d passages • %s • %s", idx.NumPassages, idx.Backend, idx.EmbeddingModel),
		)
		lines = append(lines, cutLine(cursor+name+info, m.width, 1))
	}

	// The "no index" option stays below the list, however long that is.
	footer := "\n\n"
	if m.cursor == len(m.indexes) {
		footer += ActiveItemStyle.Render("▸ ") + noIdx
	} else {
		footer += "   " + noIdx
	}
	footer += "\n\n" + HelpStyle.Render("  ↑/↓ navigate • enter select • esc back")
	return tea.NewView(header + fitLines(lines, min(m.cursor, len(lines)-1), m.height, header, footer) + footer)
}
