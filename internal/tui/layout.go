package tui

import (
	"cmp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// defaultWidth is the terminal width assumed until the first WindowSizeMsg.
const defaultWidth = 80

// window returns at most n lines of lines around line cur (all when n < 5).
func window(lines []string, cur, n int) []string {
	if n < 5 || len(lines) <= n {
		return lines
	}
	start := cur - n/2
	if start < 0 {
		start = 0
	}
	if start+n > len(lines) {
		start = len(lines) - n
	}
	return lines[start : start+n]
}

// fitLines joins the lines around line cur that fit between header and footer
// on a screen height rows high (0 = not known yet: all lines).
func fitLines(lines []string, cur, height int, header, footer string) string {
	n := 0
	if height > 0 {
		// The last line of the header and the first of the footer share a
		// row with the lines.
		n = max(height-strings.Count(header, "\n")-strings.Count(footer, "\n"), 5)
	}
	return strings.Join(window(lines, cur, n), "\n")
}

// wrapText breaks s at spaces so that no line is wider than the terminal
// (width columns, 0 = not known yet) and puts indent before every line. Line
// breaks in s stay; words longer than a line are cut.
func wrapText(s string, width int, indent string) string {
	if width <= 0 {
		width = defaultWidth
	}
	w := max(width-ansi.StringWidth(indent)-1, 10)
	lines := strings.Split(ansi.Wrap(s, w, ""), "\n")
	for i := range lines {
		lines[i] = indent + strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n")
}

// cutLine shortens a line that shares the terminal's width with used other
// columns; with a width that is not known yet it stays whole.
func cutLine(s string, width, used int) string {
	if width <= 0 {
		return s
	}
	return ansi.Truncate(s, max(width-used, 20), "…")
}

// labelledRow is a label and its value, wrapped beside the label.
func labelledRow(label, value string, labelWidth, width int, style lipgloss.Style) []string {
	labelSt := lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Width(labelWidth)
	var lines []string
	for _, l := range strings.Split(wrapText(value, cmp.Or(width, defaultWidth)-labelWidth-4, ""), "\n") {
		lines = append(lines, "  "+labelSt.Render(label)+" "+style.Render(l))
		label = ""
	}
	return lines
}

// saysYes reports whether key confirms a y/N question. Every other key,
// enter included, means no.
func saysYes(key string) bool { return key == "y" || key == "Y" }
