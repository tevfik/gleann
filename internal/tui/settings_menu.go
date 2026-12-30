package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/modules/settings"
)

// SettingsModel edits gleann's settings one at a time. Its rows come from
// Settings(), the registry the web UI's settings form (/api/settings) is built
// from, so both screens show the same fields, options, defaults and checks.
// Every change is saved at once.
type SettingsModel struct {
	reg    *settings.Registry[OnboardResult]
	cfg    *OnboardResult
	cursor int
	width  int
	height int

	editing bool   // typing a text, path, secret or number
	picking bool   // choosing among a select's options
	input   string // typed text, or the picker filter
	pick    int    // highlighted option in the picker

	// lists are the options a field reads at run time (the models a server or
	// the models directory offers), by key. They are read in the background,
	// so a server that does not answer never blocks the screen; an answer to
	// a question of an older generation, asked before the last change, is
	// dropped.
	lists      map[string]optionList
	generation int

	downloading string // catalog model being downloaded
	notice      string
	err         error
	done        bool
}

// optionList is the answer of a field's OptionsFrom.
type optionList struct {
	opts  []settings.Option
	err   error
	stale bool // a setting changed since: good for labels only
}

// settingsOptionsMsg delivers the options of one field.
type settingsOptionsMsg struct {
	key        string
	generation int
	list       optionList
}

// NewSettingsModel loads the current settings.
func NewSettingsModel() SettingsModel {
	reg := Settings()
	cfg, err := reg.Load()
	if cfg == nil {
		cfg = &OnboardResult{}
	}
	return SettingsModel{reg: reg, cfg: cfg, err: err, lists: map[string]optionList{}}
}

// rows are the keys of the visible fields; the last row is Back ("").
func (m SettingsModel) rows() []string {
	var keys []string
	for _, f := range m.reg.Fields {
		if m.reg.Visible(m.cfg, f.Key) {
			keys = append(keys, f.Key)
		}
	}
	return append(keys, "")
}

// Done reports that the user left the screen.
func (m SettingsModel) Done() bool { return m.done }

func (m SettingsModel) Init() tea.Cmd { return m.loadOptions() }

// loadOptions reads the run-time options of the visible fields, each in a
// command of its own.
func (m SettingsModel) loadOptions() tea.Cmd {
	cfg := *m.cfg // the screen goes on using its own copy meanwhile
	var cmds []tea.Cmd
	for _, key := range m.rows() {
		if key == "" || m.field(key).OptionsFrom == nil {
			continue
		}
		from, generation := m.field(key).OptionsFrom, m.generation
		cmds = append(cmds, func() tea.Msg {
			opts, err := from(&cfg)
			return settingsOptionsMsg{key: key, generation: generation, list: optionList{opts: opts, err: err}}
		})
	}
	return tea.Batch(cmds...)
}

// invalidateOptions marks the run-time options as outdated; Update then reads
// them again.
func (m *SettingsModel) invalidateOptions() {
	m.generation++
	lists := make(map[string]optionList, len(m.lists))
	for k, l := range m.lists {
		l.stale = true
		lists[k] = l
	}
	m.lists = lists
}

// loading reports whether the run-time options of key are still being read.
func (m SettingsModel) loading(key string) bool {
	l, ok := m.lists[key]
	return m.field(key).OptionsFrom != nil && (!ok || l.stale)
}

type settingsDownloadedMsg struct {
	name string
	err  error
}

func (m SettingsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	if next.generation != m.generation {
		cmd = tea.Batch(cmd, next.loadOptions())
	}
	return next, cmd
}

func (m SettingsModel) update(msg tea.Msg) (SettingsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case settingsOptionsMsg:
		if msg.generation == m.generation {
			m.lists[msg.key] = msg.list
			if m.picking && m.rows()[m.cursor] == msg.key {
				if len(m.options(msg.key)) == 0 && m.field(msg.key).AllowCustom {
					m.typeValue(msg.key, m.input) // nothing to choose from
				} else {
					m.pick = m.pickStart(msg.key)
				}
			}
		}
		return m, nil
	case tea.PasteMsg:
		if m.editing || m.picking {
			m.input += pastedLine(msg.Content)
			if m.picking {
				m.pick = m.pickStart(m.rows()[m.cursor])
			}
		}
		return m, nil
	case settingsDownloadedMsg:
		m.downloading = ""
		ResetModelOptionsCache()
		m.invalidateOptions()
		if msg.err != nil {
			m.err, m.notice = msg.err, ""
		} else {
			m.err, m.notice = nil, "Downloaded "+msg.name+"."
		}
		return m, nil
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.done = true
			return m, tea.Quit
		}
		switch {
		case m.picking:
			return m.updatePicking(msg)
		case m.editing:
			return m.updateEditing(msg)
		}
		return m.updateBrowsing(msg)
	}
	return m, nil
}

func (m SettingsModel) updateBrowsing(key tea.KeyPressMsg) (SettingsModel, tea.Cmd) {
	rows := m.rows()
	cur := rows[m.cursor]
	switch key.String() {
	case "esc", "q":
		m.done = true
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(rows)-1 {
			m.cursor++
		}
	case "left", "h", "right", "l":
		if cur != "" && steppable(m.field(cur)) {
			dir := 1
			if s := key.String(); s == "left" || s == "h" {
				dir = -1
			}
			m.step(cur, dir)
		}
	case "delete", "backspace":
		if cur != "" {
			m.change(cur, func(c *OnboardResult) error { return resetSetting(m.reg, c, cur) })
		}
	case "d":
		if e, ok := m.missingCatalogModel(cur); ok && m.downloading == "" {
			m.downloading, m.notice, m.err = e.Name, "", nil
			return m, downloadCatalogModel(e)
		}
	case "enter", "space", " ":
		if cur == "" {
			m.done = true
			return m, tea.Quit
		}
		f := m.field(cur)
		switch {
		case f.Type == settings.Select && (len(m.options(cur)) > 0 || m.loading(cur)):
			m.picking, m.input, m.notice, m.err = true, "", "", nil
			m.pick = m.pickStart(cur)
		case typed(f):
			m.typeValue(cur, "")
		default:
			m.step(cur, 1)
		}
	}
	return m, nil
}

// typeValue opens the text input of a field, with text or else the current
// value in it. A secret is never shown.
func (m *SettingsModel) typeValue(key, text string) {
	m.picking, m.editing, m.notice, m.err, m.input = false, true, "", nil, text
	if text == "" && m.field(key).Type != settings.Secret {
		m.input = fmt.Sprint(m.reg.Value(m.cfg, key))
	}
}

func (m SettingsModel) updateEditing(key tea.KeyPressMsg) (SettingsModel, tea.Cmd) {
	cur := m.rows()[m.cursor]
	switch key.String() {
	case "esc":
		m.editing = false
	case "enter":
		v := m.input
		if v == "" && m.field(cur).Type == settings.Secret {
			// The field opens empty because a secret is never shown, so an
			// empty one means "no change"; del clears it.
			m.editing = false
			return m, nil
		}
		m.change(cur, func(c *OnboardResult) error { return m.reg.Set(c, cur, v) })
		if m.err == nil {
			m.editing = false
		}
	default:
		m.input = editText(m.input, key)
	}
	return m, nil
}

// step moves the value of key to the next (or previous) one.
func (m *SettingsModel) step(key string, dir int) {
	f := m.field(key)
	if f.OptionsFrom == nil {
		m.change(key, func(c *OnboardResult) error { return m.reg.Step(c, key, dir) })
		return
	}
	// Registry.Step would ask the server again, and wait for it.
	opts := m.options(key)
	switch {
	case m.loading(key):
		m.notice, m.err = "Still reading the model list…", nil
		return
	case len(opts) == 0:
		m.notice, m.err = "", m.lists[key].err
		if m.err == nil {
			m.err = fmt.Errorf("%s has no options to choose from", f.Label)
		}
		return
	}
	cur := fmt.Sprint(m.reg.Value(m.cfg, key))
	at := -1
	for i, o := range opts {
		if o.Value == cur {
			at = i
		}
	}
	switch {
	case at < 0 && dir < 0:
		at = len(opts) - 1
	case at < 0:
		at = 0
	default:
		at = (at + dir + len(opts)) % len(opts)
	}
	m.change(key, func(c *OnboardResult) error { return m.reg.Set(c, key, opts[at].Value) })
}

// updatePicking handles the option list of a select: typing filters it,
// enter takes the highlighted entry (for a field that accepts custom values
// the typed text is one of them).
func (m SettingsModel) updatePicking(key tea.KeyPressMsg) (SettingsModel, tea.Cmd) {
	cur := m.rows()[m.cursor]
	opts := m.choices(cur)
	switch key.String() {
	case "esc":
		m.picking = false
	case "up":
		if m.pick > 0 {
			m.pick--
		}
	case "down":
		if m.pick < len(opts)-1 {
			m.pick++
		}
	case "enter":
		if len(opts) == 0 {
			return m, nil
		}
		v := opts[max(0, min(m.pick, len(opts)-1))].Value
		m.change(cur, func(c *OnboardResult) error { return m.reg.Set(c, cur, v) })
		if m.err == nil {
			m.picking = false
			if e, ok := m.missingCatalogModel(cur); ok {
				m.notice = e.Name + " is not downloaded yet: press d to download it (" + settings.HumanSize(e.Bytes) + ")."
			}
		}
	default:
		m.input = editText(m.input, key)
		m.pick = m.pickStart(cur)
	}
	return m, nil
}

// pastedLine is pasted text for a one-line input: line breaks become spaces.
func pastedLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

func editText(s string, key tea.KeyPressMsg) string {
	switch key.String() {
	case "backspace":
		if r := []rune(s); len(r) > 0 {
			return string(r[:len(r)-1])
		}
		return s
	case "ctrl+u":
		return ""
	}
	if t := key.Key().Text; t != "" {
		return s + t
	}
	return s
}

func (m SettingsModel) field(key string) *settings.Field[OnboardResult] {
	f, _ := m.reg.Field(key)
	return f
}

// options are the fixed options of a field and the ones read at run time.
func (m SettingsModel) options(key string) []settings.Option {
	opts := append([]settings.Option(nil), m.field(key).Options...)
	if !m.loading(key) {
		for _, o := range m.lists[key].opts {
			dup := false
			for _, p := range opts {
				dup = dup || p.Value == o.Value
			}
			if !dup {
				opts = append(opts, o)
			}
		}
	}
	return opts
}

// filtered are the options whose value or label contains the picker filter.
func (m SettingsModel) filtered(key string) []settings.Option {
	q := strings.ToLower(strings.TrimSpace(m.input))
	var out []settings.Option
	for _, o := range m.options(key) {
		if q == "" || strings.Contains(strings.ToLower(o.Value), q) || strings.Contains(strings.ToLower(o.Label), q) {
			out = append(out, o)
		}
	}
	return out
}

// choices are the entries of the picker: the options that match the filter
// and, for a field that accepts custom values, the typed text itself unless
// it is the name of an option.
func (m SettingsModel) choices(key string) []settings.Option {
	opts, typed := m.filtered(key), strings.TrimSpace(m.input)
	if !m.field(key).AllowCustom || typed == "" {
		return opts
	}
	for _, o := range opts {
		if o.Value == typed || o.Label == typed {
			return opts
		}
	}
	return append(opts, settings.Option{Value: typed, Label: `use "` + typed + `"`})
}

// pickStart is the entry the picker highlights: the current value while
// nothing is typed, else the option whose name was typed in full, else the
// first match.
func (m SettingsModel) pickStart(key string) int {
	want := strings.TrimSpace(m.input)
	if want == "" {
		want = fmt.Sprint(m.reg.Value(m.cfg, key))
	}
	for i, o := range m.filtered(key) {
		if o.Value == want || o.Label == want {
			return i
		}
	}
	return 0
}

// display is the value of a field as the list shows it. It never waits for
// the run-time options, which only supply a nicer label.
func (m SettingsModel) display(key string) string {
	f := m.field(key)
	if f.OptionsFrom == nil {
		return m.reg.Display(m.cfg, key)
	}
	v := fmt.Sprint(m.reg.Value(m.cfg, key))
	for _, o := range append(append([]settings.Option(nil), f.Options...), m.lists[key].opts...) {
		if o.Value == v {
			return o.Label
		}
	}
	switch {
	case v != "":
		return v
	case f.Placeholder != nil:
		return "auto: " + f.Placeholder(m.cfg)
	}
	return "(not set)"
}

// listState is the line under a field whose options are still being read or
// could not be read ("" otherwise).
func (m SettingsModel) listState(key string) string {
	switch {
	case m.loading(key):
		return DescStyle.Render(wrapText("reading the model list…", m.width, "    "))
	case m.lists[key].err != nil:
		return ErrorBadge.Render(wrapText(m.lists[key].err.Error(), m.width, "    "))
	}
	return ""
}

// missingCatalogModel returns the catalog model a field names when it is not
// on disk yet.
func (m SettingsModel) missingCatalogModel(key string) (modelcatalog.Entry, bool) {
	if key == "" {
		return modelcatalog.Entry{}, false
	}
	e, ok := catalogEntryFor(fmt.Sprint(m.reg.Value(m.cfg, key)))
	return e, ok && !e.Installed()
}

func downloadCatalogModel(e modelcatalog.Entry) tea.Cmd {
	return func() tea.Msg {
		return settingsDownloadedMsg{name: e.Name, err: modelcatalog.Download(context.Background(), e, nil)}
	}
}

// steppable fields change with ←/→.
func steppable(f *settings.Field[OnboardResult]) bool {
	switch f.Type {
	case settings.Bool, settings.Select:
		return true
	case settings.Number:
		return f.Step != nil || len(f.Options) > 0
	}
	return false
}

// typed fields open a text input on enter.
func typed(f *settings.Field[OnboardResult]) bool {
	switch f.Type {
	case settings.Text, settings.Path, settings.Secret, settings.Number:
		return true
	case settings.Select:
		return f.AllowCustom
	}
	return false
}

// change applies one edit to the config on disk (re-read first, so edits made
// meanwhile from the web UI are kept) and saves it.
func (m *SettingsModel) change(key string, edit func(*OnboardResult) error) {
	cfg, err := m.reg.Load()
	if err == nil {
		err = edit(cfg)
	}
	if err == nil && m.reg.Validate != nil {
		err = m.reg.Validate(cfg)
	}
	if err == nil {
		if m.reg.BeforeSave != nil {
			m.reg.BeforeSave(cfg)
		}
		err = m.reg.Save(cfg)
	}
	if err != nil {
		m.err, m.notice = fmt.Errorf("%s: %w", m.field(key).Label, err), ""
		return
	}
	m.cfg, m.err, m.notice = cfg, nil, "Saved."
	m.invalidateOptions()
	if m.reg.NeedsRestart([]string{key}) {
		m.notice = "Saved. " + m.reg.Note
	}
	for _, n := range cfg.notices {
		m.notice += " " + n.Message
	}
	if n := len(m.rows()); m.cursor >= n {
		m.cursor = n - 1
	}
}

func (m SettingsModel) View() tea.View { return tea.NewView(m.render()) }

func (m SettingsModel) render() string {
	header := "\n" + TitleStyle.Render("  ⚙  Settings") + "\n" +
		SubtitleStyle.Render(wrapText("Each change is saved at once • the same settings as the web UI (System → Settings)", m.width, "  ")) + "\n\n"

	rows := m.rows()
	if m.picking {
		return header + m.viewPicker(rows[m.cursor], lipgloss.Height(header))
	}

	// One line per row plus a group header; keep the cursor in view.
	lines, cursorLine, group := []string{}, 0, ""
	for i, key := range rows {
		if key == "" {
			lines = append(lines, "")
			if i == m.cursor {
				cursorLine = len(lines)
				lines = append(lines, ActiveItemStyle.Render("▸ ← Back"))
			} else {
				lines = append(lines, NormalItemStyle.Render("  ← Back"))
			}
			continue
		}
		f := m.field(key)
		if f.Group != group {
			group = f.Group
			lines = append(lines, DescStyle.Render(strings.ToUpper(group)))
		}
		val := m.display(key)
		if _, ok := m.missingCatalogModel(key); ok {
			val += "  ⬇ not downloaded (d)"
		}
		if steppable(f) && i == m.cursor {
			val = "◂ " + val + " ▸"
		}
		if m.reg.IsDefault(m.cfg, key) && f.Default != nil {
			val += "  (default)"
		}
		line := cutLine(fmt.Sprintf("%-24s %s", f.Label, val), m.width, settingsIndent)
		switch {
		case i != m.cursor:
			lines = append(lines, NormalItemStyle.Render("  "+line))
		case m.editing:
			cursorLine = len(lines)
			shown := m.input
			if f.Type == settings.Secret {
				shown = strings.Repeat("•", len([]rune(m.input)))
			}
			label := fmt.Sprintf("▸ %-24s ", f.Label)
			lines = append(lines, ActiveItemStyle.Render(label)+
				lipgloss.NewStyle().Foreground(ColorAccent).Render(m.inputTail(shown, lipgloss.Width(label))+"█"))
		default:
			cursorLine = len(lines)
			lines = append(lines, ActiveItemStyle.Render("▸ "+line))
		}
		if i == m.cursor {
			if f.Help != "" {
				lines = append(lines, strings.Split(ActiveDescStyle.Render(wrapText(f.Help, m.width-settingsIndent, "  ")), "\n")...)
			}
			if state := m.listState(key); state != "" {
				lines = append(lines, strings.Split(state, "\n")...)
			}
		}
	}

	var f strings.Builder
	f.WriteString("\n\n")
	switch {
	case m.downloading != "":
		f.WriteString(lipgloss.NewStyle().Foreground(ColorAccent).Render("  ⬇ Downloading "+m.downloading+"…") + "\n")
	case m.notice != "":
		f.WriteString(lipgloss.NewStyle().Foreground(ColorSuccess).Render(wrapText(m.notice, m.width, "  ")) + "\n")
	}
	if m.err != nil {
		f.WriteString(ErrorBadge.Render(wrapText(m.err.Error(), m.width-settingsIndent, "  ")) + "\n")
	}
	f.WriteString(StatusBarStyle.Render(wrapText(m.hint(rows[m.cursor]), m.width-settingsIndent, "  ")))
	return header + fitLines(lines, cursorLine, m.height, header, f.String()) + f.String()
}

// settingsIndent is what the item, help and status styles add to the left and
// right of their text.
const settingsIndent = 6

// inputTail is the end of the typed text that fits behind used columns.
func (m SettingsModel) inputTail(s string, used int) string {
	room := max(m.width-used-settingsIndent, 10)
	if w := ansi.StringWidth(s); m.width > 0 && w > room {
		return "…" + ansi.TruncateLeft(s, w-room+1, "")
	}
	return s
}

func (m SettingsModel) viewPicker(key string, headerHeight int) string {
	f := m.field(key)
	var b strings.Builder
	b.WriteString(ActiveItemStyle.Render("  "+f.Label) + "\n")
	if f.Help != "" {
		b.WriteString(ActiveDescStyle.Render(wrapText(f.Help, m.width-settingsIndent, "  ")) + "\n")
	}
	if state := m.listState(key); state != "" {
		b.WriteString(state + "\n")
	}
	b.WriteString("\n  " + lipgloss.NewStyle().Foreground(ColorAccent).Render("filter: "+m.inputTail(m.input, 10)+"█") + "\n\n")
	opts := m.choices(key)
	cur := fmt.Sprint(m.reg.Value(m.cfg, key))
	var lines []string
	for i, o := range opts {
		mark := "  "
		if o.Value == cur {
			mark = "● "
		}
		label := o.Label
		if label != o.Value && !strings.Contains(label, o.Value) {
			label += "  [" + o.Value + "]"
		}
		label = cutLine(mark+label, m.width, settingsIndent)
		if i == m.pick {
			lines = append(lines, ActiveItemStyle.Render("▸ "+label))
		} else {
			lines = append(lines, NormalItemStyle.Render("  "+label))
		}
	}
	if len(opts) == 0 && !m.loading(key) {
		lines = append(lines, NormalItemStyle.Render("  (no match)"))
	}
	footer := "\n\n"
	if m.err != nil {
		footer += ErrorBadge.Render(wrapText(m.err.Error(), m.width-settingsIndent, "  ")) + "\n"
	}
	h := "↑/↓ choose • type to filter • enter select • esc cancel"
	if f.AllowCustom {
		h = "↑/↓ choose • type to filter or enter any name • enter select • esc cancel"
	}
	footer += StatusBarStyle.Render(wrapText(h, m.width-settingsIndent, "  "))
	above := strings.Repeat("\n", headerHeight-1) + b.String()
	return b.String() + fitLines(lines, m.pick, m.height, above, footer) + footer
}

func (m SettingsModel) hint(key string) string {
	switch {
	case m.editing && m.field(key).Type == settings.Secret:
		return "enter save, empty keeps the current one • esc cancel"
	case m.editing:
		return "enter save • ctrl+u clear • esc cancel"
	case key == "":
		return "↑/↓ navigate • enter back • esc back"
	}
	f := m.field(key)
	h := "↑/↓ navigate"
	if steppable(f) {
		h += " • ←/→ change"
	}
	switch {
	case f.Type == settings.Select && (len(m.options(key)) > 0 || m.loading(key)):
		h += " • enter choose"
	case typed(f):
		h += " • enter type a value"
	}
	if _, ok := m.missingCatalogModel(key); ok {
		h += " • d download"
	}
	if f.Default != nil || f.Type != settings.Bool {
		h += " • del reset"
	}
	return h + " • esc back"
}
