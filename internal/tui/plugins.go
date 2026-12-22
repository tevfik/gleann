package tui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tevfik/gleann/pkg/gleann"
)

type pluginStatus int

const (
	statusNotInstalled pluginStatus = iota
	statusInstalled
	statusRunning
)

func (s pluginStatus) String() string {
	switch s {
	case statusRunning:
		return "Running"
	case statusInstalled:
		return "Installed"
	default:
		return "Not installed"
	}
}

func (s pluginStatus) Badge() string {
	switch s {
	case statusRunning:
		return SuccessBadge.Render("● Running")
	case statusInstalled:
		return lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Render("● Installed")
	default:
		return lipgloss.NewStyle().Foreground(ColorMuted).Render("○ Not installed")
	}
}

// --- Layer 0 status (markitdown CLI) ---

type markitdownStatus struct {
	available bool
	path      string
}

func detectMarkitdown() markitdownStatus {
	path, err := gleann.FindMarkItDown()
	if err != nil {
		return markitdownStatus{}
	}
	return markitdownStatus{available: true, path: path}
}

// --- Plugin screen states ---

type pluginScreenState int

const (
	psMain   pluginScreenState = iota // plugin list
	psDetail                          // plugin detail view
	psAction                          // action in progress
	psResult                          // action result
)

// --- Messages ---

type pluginActionMsg struct {
	plugin string
	action string
	err    error
	output string
}

type pluginInstallProgressMsg struct {
	plugin      string
	message     string
	continueCmd tea.Cmd // Cmd to continue listening
}

// --- Model ---

// PluginModel is the TUI screen for plugin management.
type PluginModel struct {
	plugins       []gleann.PluginMeta
	statuses      []pluginStatus
	markitdown    markitdownStatus
	registry      *gleann.PluginRegistry
	manager       *gleann.PluginManager
	cursor        int
	state         pluginScreenState
	width         int
	height        int
	quitting      bool
	status        string              // transient message
	actionMsg     string              // action in progress
	progressLines []string            // detailed progress log
	settings      []settingRow        // current settings of the plugin in the detail view
	missing       []gleann.PluginTool // programs the selected plugin lacks (see fetchMissingTools)
}

// missingToolsMsg carries the external programs a plugin lacks.
type missingToolsMsg struct {
	plugin string
	tools  []gleann.PluginTool
}

// missingPluginTools is a variable so tests need no plugin binary.
var missingPluginTools = gleann.MissingPluginTools

// fetchMissingTools asks the selected plugin which programs it lacks.
func (m PluginModel) fetchMissingTools() tea.Cmd {
	info := m.plugins[m.cursor]
	bin := gleann.PluginBinary(m.registry, info.Name)
	if bin == "" {
		return nil
	}
	return func() tea.Msg { return missingToolsMsg{plugin: info.Name, tools: missingPluginTools(bin)} }
}

// installableTool returns the first missing program with a known install command.
func (m PluginModel) installableTool() (gleann.PluginTool, bool) {
	for _, t := range m.missing {
		if len(t.Install) > 0 {
			return t, true
		}
	}
	return gleann.PluginTool{}, false
}

// startToolInstall hands the terminal to the install command shown on screen
// (it may ask for a password) and checks again afterwards.
func (m PluginModel) startToolInstall() (tea.Model, tea.Cmd) {
	t, ok := m.installableTool()
	if !ok {
		return m, nil
	}
	name := m.plugins[m.cursor].Name
	return m, tea.ExecProcess(exec.Command(t.Install[0], t.Install[1:]...), func(err error) tea.Msg {
		if err != nil {
			err = fmt.Errorf("%s was not installed (%w); run it yourself: %s", t.Name, err, t.Hint())
		}
		return pluginActionMsg{plugin: name, action: "tools", output: t.Name + " installed", err: err}
	})
}

// viewMissing lists the missing programs with their commands ("" for none).
func (m PluginModel) viewMissing() string {
	var b strings.Builder
	for _, t := range m.missing {
		b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorError).Render("⚠ "+t.Name+" is not installed") + ": needed for " + t.NeededFor + "\n")
		b.WriteString("    " + lipgloss.NewStyle().Foreground(ColorDimFg).Render(t.Hint()) + "\n")
	}
	if _, ok := m.installableTool(); ok {
		b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorSuccess).Render("Press d to run the command") + "\n")
	}
	return b.String()
}

// settingRow is one setting shown in the detail view.
type settingRow struct{ label, value string }

// settingsSummaryMsg carries a plugin's current settings, read from its
// GET /settings form (the one the web UI edits).
type settingsSummaryMsg struct {
	plugin string
	rows   []settingRow
}

// NewPluginModel creates a new plugin management screen.
func NewPluginModel() PluginModel {
	catalog := gleann.FetchPluginCatalog()
	m := PluginModel{
		plugins:    catalog,
		markitdown: detectMarkitdown(),
	}
	m.statuses = make([]pluginStatus, len(catalog))
	m.refreshStatuses()
	return m
}

// refreshStatuses checks the status of each plugin.
func (m *PluginModel) refreshStatuses() {
	reg, err := gleann.LoadPlugins()
	if err == nil {
		m.registry = reg
	} else {
		m.registry = &gleann.PluginRegistry{}
	}
	if mgr, err := gleann.NewPluginManager(); err == nil {
		if m.manager != nil {
			m.manager.Close()
		}
		m.manager = mgr
	}

	for i, info := range m.plugins {
		m.statuses[i] = m.checkPluginStatus(info)
	}

	m.markitdown = detectMarkitdown()
}

// pluginAliases accepts legacy short-form names (e.g. "gleann-sound" →
// "gleann-plugin-sound") so plugins installed before the v2 rename are still
// recognised.
var pluginAliases = map[string][]string{
	"gleann-plugin-docs":   {"gleann-docs"},
	"gleann-plugin-marker": {"gleann-marker"},
	"gleann-plugin-sound":  {"gleann-sound"},
	"gleann-plugin-vision": {"gleann-vision"},
}

// registered returns the plugins.json entry of a catalog plugin, or nil.
func registered(reg *gleann.PluginRegistry, info gleann.PluginMeta) *gleann.Plugin {
	if reg == nil {
		return nil
	}
	candidates := append([]string{info.Name}, pluginAliases[info.Name]...)
	for i := range reg.Plugins {
		for _, c := range candidates {
			if reg.Plugins[i].Name == c {
				return &reg.Plugins[i]
			}
		}
	}
	return nil
}

func (m *PluginModel) checkPluginStatus(info gleann.PluginMeta) pluginStatus {
	if m.registry == nil {
		return statusNotInstalled
	}

	if p := registered(m.registry, info); p != nil {
		if p.URL != "" && m.manager != nil {
			if h, err := m.manager.PingPlugin(p); err == nil && h != nil && (h.Ready || h.Status == "ok") {
				return statusRunning
			}
		}
		return statusInstalled
	}

	// Check if the plugin dir exists in <configDir>/plugins/.
	candidates := append([]string{info.Name}, pluginAliases[info.Name]...)
	for _, c := range candidates {
		pluginDir := filepath.Join(gleannConfigDir(), "plugins", c)
		if _, err := os.Stat(pluginDir); err == nil {
			return statusInstalled
		}
	}

	return statusNotInstalled
}

// --- Tea interface ---

func (m PluginModel) Init() tea.Cmd { return nil }

func (m PluginModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case pluginInstallProgressMsg:
		// Append progress message to log.
		m.progressLines = append(m.progressLines, msg.message)
		// Keep only last 10 lines.
		if len(m.progressLines) > 10 {
			m.progressLines = m.progressLines[len(m.progressLines)-10:]
		}
		// Continue listening.
		return m, msg.continueCmd

	case settingsSummaryMsg:
		if m.state == psDetail && m.cursor >= 0 && m.cursor < len(m.plugins) && msg.plugin == m.plugins[m.cursor].Name {
			m.settings = msg.rows
		}
		return m, nil

	case missingToolsMsg:
		if (m.state == psDetail || m.state == psResult) && m.cursor >= 0 && m.cursor < len(m.plugins) && msg.plugin == m.plugins[m.cursor].Name {
			m.missing = msg.tools
		}
		return m, nil

	case pluginActionMsg:
		if msg.err != nil {
			m.status = ErrorBadge.Render(fmt.Sprintf("✗ %s", msg.err))
		} else {
			m.status = SuccessBadge.Render(fmt.Sprintf("✓ %s", msg.output))
		}
		m.refreshStatuses()
		m.progressLines, m.missing = nil, nil
		m.state = psResult
		if m.cursor >= 0 && m.cursor < len(m.plugins) && msg.plugin == m.plugins[m.cursor].Name {
			return m, m.fetchMissingTools()
		}
		return m, nil

	case tea.KeyPressMsg:
		if m.status != "" && m.state == psMain {
			m.status = ""
		}

		switch m.state {
		case psMain:
			return m.updateMain(msg)
		case psDetail:
			return m.updateDetail(msg)
		case psResult:
			return m.updateResult(msg)
		}
	}
	return m, nil
}

func (m PluginModel) updateMain(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "esc", "q":
		m.quitting = true
		return m, tea.Quit

	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}

	case "down", "j":
		if m.cursor < len(m.plugins)-1 {
			m.cursor++
		}

	case "enter", "right", "l":
		if m.cursor < 0 || m.cursor >= len(m.plugins) || m.cursor >= len(m.statuses) {
			break
		}
		m.state, m.settings, m.missing = psDetail, nil, nil
		if m.statuses[m.cursor] == statusRunning {
			if p := registered(m.registry, m.plugins[m.cursor]); p != nil {
				return m, tea.Batch(m.fetchMissingTools(), fetchSettingsSummary(m.plugins[m.cursor].Name, p.URL, m.manager.TokenFor(p)))
			}
		}
		return m, m.fetchMissingTools()

	case "i":
		// Quick install.
		if m.cursor >= 0 && m.cursor < len(m.statuses) && m.statuses[m.cursor] == statusNotInstalled {
			return m.startInstall()
		}

	case "u":
		// Quick uninstall.
		if m.cursor >= 0 && m.cursor < len(m.statuses) && m.statuses[m.cursor] != statusNotInstalled {
			return m.startUninstall()
		}

	case "m":
		// Install markitdown CLI when the selected plugin requires it.
		if m.cursor >= 0 && m.cursor < len(m.plugins) && m.plugins[m.cursor].RequiresMarkitdown && !m.markitdown.available {
			return m.startMarkitdownInstall()
		}

	case "r":
		m.refreshStatuses()
		m.status = "↻ Refreshed"
	}

	return m, nil
}

func (m PluginModel) updateDetail(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		m.quitting = true
		return m, tea.Quit

	case "esc", "q", "left", "h":
		m.state = psMain

	case "i":
		if m.statuses[m.cursor] == statusNotInstalled {
			return m.startInstall()
		}

	case "d":
		return m.startToolInstall()

	case "c":
		// Open the plugin's own configuration TUI as a subprocess.
		if m.statuses[m.cursor] != statusNotInstalled && m.plugins[m.cursor].HasSettings {
			return m.startConfigure()
		}

	case "m":
		// Install markitdown when this plugin requires it.
		if m.plugins[m.cursor].RequiresMarkitdown && !m.markitdown.available {
			return m.startMarkitdownInstall()
		}

	case "u":
		if m.statuses[m.cursor] != statusNotInstalled {
			return m.startUninstall()
		}
	}

	return m, nil
}

func (m PluginModel) updateResult(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "d":
		if _, ok := m.installableTool(); ok {
			return m.startToolInstall()
		}
	}
	m.state = psMain
	m.status = ""
	return m, nil
}

// --- Actions ---

func (m PluginModel) startInstall() (tea.Model, tea.Cmd) {
	info := m.plugins[m.cursor]
	m.state = psAction
	m.actionMsg = fmt.Sprintf("Installing %s...", info.Name)
	m.progressLines = nil

	// Create a channel for progress updates.
	progressCh := make(chan string, 10)

	// Start install in goroutine.
	go func() {
		output, err := gleann.InstallPlugin(info, progressCh)
		if err != nil {
			progressCh <- fmt.Sprintf("ERROR: %v", err)
		} else {
			progressCh <- fmt.Sprintf("SUCCESS: %s", output)
		}
		close(progressCh)
	}()

	// Return a Cmd that continuously listens to the progress channel.
	return m, listenForProgress(info.Name, progressCh)
}

// listenForProgress creates a Cmd that listens to a progress channel.
func listenForProgress(plugin string, ch chan string) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			// Channel closed without final message - shouldn't happen.
			return pluginActionMsg{
				plugin: plugin,
				action: "install",
				err:    fmt.Errorf("installation interrupted"),
			}
		}

		// Check if it's a completion message.
		if strings.HasPrefix(msg, "ERROR: ") {
			return pluginActionMsg{
				plugin: plugin,
				action: "install",
				err:    fmt.Errorf("%s", strings.TrimPrefix(msg, "ERROR: ")),
			}
		}
		if strings.HasPrefix(msg, "SUCCESS: ") {
			return pluginActionMsg{
				plugin: plugin,
				action: "install",
				output: strings.TrimPrefix(msg, "SUCCESS: "),
			}
		}

		// Regular progress message - return it with continuation Cmd.
		return pluginInstallProgressMsg{
			plugin:      plugin,
			message:     msg,
			continueCmd: listenForProgress(plugin, ch), // Recursive: keep listening
		}
	}
}

// startConfigure launches the plugin's own configuration TUI as a subprocess.
// Bubble Tea hands the terminal to the child process and resumes when it exits.
func (m PluginModel) startConfigure() (tea.Model, tea.Cmd) {
	info := m.plugins[m.cursor]
	if !info.HasSettings || len(info.SettingsCmd) == 0 {
		return m, nil
	}

	binary := resolveBinary(info, registered(m.registry, info))
	if binary == "" {
		return m, func() tea.Msg {
			return pluginActionMsg{
				plugin: info.Name,
				action: "configure",
				err:    fmt.Errorf("binary %q not found in PATH or plugin directory", info.SettingsCmd[0]),
			}
		}
	}

	cmd := exec.Command(binary, info.SettingsCmd[1:]...)
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return pluginActionMsg{plugin: info.Name, action: "configure", err: err}
		}
		return pluginActionMsg{plugin: info.Name, action: "configure", output: info.Name + " setup closed."}
	})
}

// resolveBinary finds the executable for a plugin's settings command.
// Search order:
//  0. The registered command (plugins.json), when it is that binary: the
//     plugin gleann runs, which may differ from an older copy on PATH
//  1. PATH
//  2. ~/.gleann/plugins/<name>/<binary>  (directory layout)
//  3. Repo root resolved via symlink     (binary-in-repo-root layout)
func resolveBinary(info gleann.PluginMeta, reg *gleann.Plugin) string {
	binary := info.SettingsCmd[0]

	// 0. The registered command.
	if reg != nil && len(reg.Command) > 0 && filepath.Base(reg.Command[0]) == binary {
		if fi, err := os.Stat(reg.Command[0]); err == nil && !fi.IsDir() {
			return reg.Command[0]
		}
	}

	// 1. PATH.
	if p, err := exec.LookPath(binary); err == nil {
		return p
	}

	pluginDir := filepath.Join(gleannConfigDir(), "plugins", info.Name)

	// 2. Standard directory layout: <configDir>/plugins/<name>/<binary>.
	for _, name := range executableNames(binary) {
		candidate := filepath.Join(pluginDir, name)
		if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() {
			return candidate
		}
	}

	// 3. Binary-in-repo-root layout: pluginDir is a symlink to the binary file
	// itself; resolve the symlink and search the parent directory.
	if fi, err := os.Lstat(pluginDir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		realPath, err := filepath.EvalSymlinks(pluginDir)
		if err == nil {
			// realPath may itself be the binary; check parent directory.
			repoRoot := filepath.Dir(realPath)
			// Try the exact SettingsCmd binary name first.
			for _, name := range append(executableNames(binary), executableNames(info.Name)...) {
				c := filepath.Join(repoRoot, name)
				if fi2, err := os.Stat(c); err == nil && !fi2.IsDir() {
					return c
				}
			}
		}
	}

	return ""
}

// executableNames returns the file names a plugin binary called name may have:
// name itself and, on Windows, name with ".exe" (exec.LookPath adds the
// extension for PATH, a direct stat does not).
func executableNames(name string) []string {
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(name), ".exe") {
		return []string{name, name + ".exe"}
	}
	return []string{name}
}

// fetchSettingsSummary reads a running plugin's settings from its GET
// /settings form, so the detail view shows the same values the web UI and the
// plugin's own TUI edit, for any plugin, without knowing its config file.
func fetchSettingsSummary(name, url, token string) tea.Cmd {
	return func() tea.Msg {
		client := &http.Client{Timeout: 2 * time.Second}
		req, err := http.NewRequest(http.MethodGet, strings.TrimRight(url, "/")+"/settings", nil)
		if err != nil {
			return settingsSummaryMsg{plugin: name}
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return settingsSummaryMsg{plugin: name}
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return settingsSummaryMsg{plugin: name}
		}
		var form struct {
			Fields []struct {
				Key, Label, Type string
				Value            any
				Placeholder      string
				VisibleIf        *struct {
					Key    string
					Equals any
				} `json:"visible_if"`
			}
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&form) != nil {
			return settingsSummaryMsg{plugin: name}
		}
		values := map[string]string{}
		for _, f := range form.Fields {
			values[f.Key] = fmt.Sprint(f.Value)
		}
		var rows []settingRow
		for _, f := range form.Fields {
			if f.Type == "secret" || (f.VisibleIf != nil && values[f.VisibleIf.Key] != fmt.Sprint(f.VisibleIf.Equals)) {
				continue
			}
			v := values[f.Key]
			switch {
			case f.Type == "bool" && v == "true":
				v = "on"
			case f.Type == "bool":
				v = "off"
			case v == "" && f.Placeholder != "":
				v = "auto: " + f.Placeholder
			case v == "" || v == "<nil>":
				continue
			}
			rows = append(rows, settingRow{f.Label, v})
		}
		return settingsSummaryMsg{plugin: name, rows: rows}
	}
}

func (m PluginModel) startUninstall() (tea.Model, tea.Cmd) {
	info := m.plugins[m.cursor]
	m.state = psAction
	m.actionMsg = fmt.Sprintf("Uninstalling %s...", info.Name)

	return m, func() tea.Msg {
		output, err := gleann.UninstallPlugin(info.Name)
		return pluginActionMsg{
			plugin: info.Name,
			action: "uninstall",
			err:    err,
			output: output,
		}
	}
}

func (m PluginModel) startMarkitdownInstall() (tea.Model, tea.Cmd) {
	m.state = psAction
	m.actionMsg = "Installing markitdown CLI..."

	return m, func() tea.Msg {
		path, err := gleann.InstallMarkItDown()
		if err != nil {
			return pluginActionMsg{
				plugin: "markitdown",
				action: "install",
				err:    err,
			}
		}
		return pluginActionMsg{
			plugin: "markitdown",
			action: "install",
			output: fmt.Sprintf("markitdown installed at %s", path),
		}
	}
}

// Quitting returns whether the user wants to leave.
func (m PluginModel) Quitting() bool {
	return m.quitting
}

// --- View ---

func (m PluginModel) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}

	switch m.state {
	case psDetail:
		return tea.NewView(m.viewDetail())
	case psAction:
		return tea.NewView(m.viewAction())
	case psResult:
		return tea.NewView(m.viewResult())
	default:
		return tea.NewView(m.viewMain())
	}
}

func (m PluginModel) viewMain() string {
	var b strings.Builder

	b.WriteString("\n")
	b.WriteString(TitleStyle.Render(" 🔌 Plugins "))
	b.WriteString("\n\n")

	// Plugin list.
	for i, info := range m.plugins {
		cursor := "  "
		style := NormalItemStyle
		descSt := DescStyle

		if i == m.cursor {
			cursor = ActiveItemStyle.Render("▸ ")
			style = ActiveItemStyle
			descSt = ActiveDescStyle
		}

		title := style.Render(fmt.Sprintf("%s %s", info.Icon, info.Name))
		status := m.statuses[i].Badge()
		desc := descSt.Render(info.Description)

		b.WriteString(cursor + title + "  " + status + "\n")
		b.WriteString("    " + desc + "\n")

		// Show extensions.
		exts := lipgloss.NewStyle().Foreground(ColorDimFg).Render(
			"    " + strings.Join(info.Extensions, " "),
		)
		b.WriteString(exts + "\n")

		// Inline dependency warning for plugins that need markitdown.
		if info.RequiresMarkitdown && !m.markitdown.available {
			warn := lipgloss.NewStyle().Foreground(ColorError).Render("    ⚠ markitdown not installed  (press m to install)")
			b.WriteString(warn + "\n")
		}
		b.WriteString("\n")
	}

	// Status message.
	if m.status != "" {
		b.WriteString("  " + m.status + "\n\n")
	}

	// Footer.
	helpMain := "  ↑/↓ navigate • enter detail • i install • u uninstall • r refresh • q back"
	if m.plugins[m.cursor].RequiresMarkitdown && !m.markitdown.available {
		helpMain = "  ↑/↓ navigate • enter detail • i install • m markitdown • r refresh • q back"
	}
	help := HelpStyle.Render(helpMain)
	b.WriteString(help + "\n")

	return b.String()
}

func (m PluginModel) viewDetail() string {
	info := m.plugins[m.cursor]
	status := m.statuses[m.cursor]

	var b strings.Builder

	b.WriteString("\n")
	b.WriteString(TitleStyle.Render(fmt.Sprintf(" %s %s ", info.Icon, info.Name)))
	b.WriteString("\n\n")

	// Description.
	b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorFg).Render(info.Description) + "\n\n")

	// Details table.
	labelSt := lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Width(16)
	valueSt := lipgloss.NewStyle().Foreground(ColorFg)

	b.WriteString("  " + labelSt.Render("Status:") + " " + status.Badge() + "\n")
	b.WriteString("  " + labelSt.Render("Language:") + " " + valueSt.Render(info.Language) + "\n")
	b.WriteString("  " + labelSt.Render("Repository:") + " " + valueSt.Render(info.RepoURL) + "\n")
	b.WriteString("  " + labelSt.Render("Extensions:") + " " + valueSt.Render(strings.Join(info.Extensions, ", ")) + "\n")

	// Install location.
	pluginDir := filepath.Join(gleannConfigDir(), "plugins", info.Name)
	b.WriteString("  " + labelSt.Render("Location:") + " " + lipgloss.NewStyle().Foreground(ColorDimFg).Render(pluginDir) + "\n")

	b.WriteString("\n")

	// Dependencies section (e.g. markitdown for gleann-docs).
	if info.RequiresMarkitdown {
		b.WriteString("\n")
		b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Render("Dependencies") + "\n")
		if m.markitdown.available {
			b.WriteString("  " + labelSt.Render("markitdown:") + " " + SuccessBadge.Render("✓ "+m.markitdown.path) + "\n")
		} else {
			b.WriteString("  " + labelSt.Render("markitdown:") + " " +
				lipgloss.NewStyle().Foreground(ColorError).Render("○ Not installed") +
				lipgloss.NewStyle().Foreground(ColorDimFg).Render("  (press m to install)") + "\n")
		}
	}

	b.WriteString(m.viewMissing())

	// Current settings, read from the running plugin (see fetchSettingsSummary).
	if status != statusNotInstalled && len(m.settings) > 0 {
		b.WriteString("\n")
		b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Render("Settings") + "\n")
		// Setting labels are longer than the fixed-width labels above.
		w := 0
		for _, r := range m.settings {
			w = max(w, lipgloss.Width(r.label)+1)
		}
		setLabel := labelSt.Width(w)
		for _, r := range m.settings {
			b.WriteString("  " + setLabel.Render(r.label+":") + " " + valueSt.Render(r.value) + "\n")
		}
	}

	b.WriteString("\n")

	// Actions.
	if status == statusNotInstalled {
		b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorSuccess).Render("Press i to install") + "\n")
	} else {
		if info.HasSettings {
			b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorAccent).Render("Press c to configure") + "\n")
		}
		b.WriteString("  " + lipgloss.NewStyle().Foreground(ColorError).Render("Press u to uninstall") + "\n")
	}

	b.WriteString("\n")

	helpText := "  esc back • i install • u uninstall"
	if status != statusNotInstalled && info.HasSettings {
		helpText = "  esc back • c configure • u uninstall"
	}
	b.WriteString(HelpStyle.Render(helpText) + "\n")

	return b.String()
}

func (m PluginModel) viewAction() string {
	var b strings.Builder

	b.WriteString("\n\n")
	b.WriteString("  " + SpinnerStyle.Render("⣾") + " " + m.actionMsg + "\n")
	b.WriteString("\n")

	// Show progress log.
	if len(m.progressLines) > 0 {
		for _, line := range m.progressLines {
			style := lipgloss.NewStyle().Foreground(ColorDimFg)
			// Highlight success/info lines.
			if strings.HasPrefix(line, "✓") {
				style = style.Foreground(ColorSuccess)
			} else if strings.HasPrefix(line, "🔍") || strings.HasPrefix(line, "📦") ||
				strings.HasPrefix(line, "🔗") || strings.HasPrefix(line, "🐍") ||
				strings.HasPrefix(line, "📚") || strings.HasPrefix(line, "📝") ||
				strings.HasPrefix(line, "🔨") {
				style = style.Foreground(ColorAccent)
			}
			b.WriteString("  " + style.Render(line) + "\n")
		}
		b.WriteString("\n")
	} else {
		b.WriteString(HelpStyle.Render("  Please wait...") + "\n")
	}

	return b.String()
}

func (m PluginModel) viewResult() string {
	var b strings.Builder

	b.WriteString("\n\n")
	b.WriteString("  " + m.status + "\n")
	b.WriteString("\n")
	if miss := m.viewMissing(); miss != "" {
		b.WriteString(miss + "\n")
	}
	b.WriteString(HelpStyle.Render("  Press any key to continue") + "\n")

	return b.String()
}
