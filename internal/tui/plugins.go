package tui

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tevfik/gleann/pkg/gleann"
)

type pluginStatus int

const (
	statusNotInstalled pluginStatus = iota
	statusInstalled
	statusRunning
	statusNotReady // it runs, but its /health says that it cannot work yet
)

func (s pluginStatus) String() string {
	switch s {
	case statusRunning:
		return "Running"
	case statusNotReady:
		return "Not ready"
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
	case statusNotReady:
		return ErrorBadge.Render("● Not ready")
	case statusInstalled:
		return lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Render("● Installed")
	default:
		return lipgloss.NewStyle().Foreground(ColorMuted).Render("○ Not installed")
	}
}

// --- Plugin screen states ---

type pluginScreenState int

const (
	psMain    pluginScreenState = iota // plugin list
	psDetail                           // plugin detail view
	psAction                           // action in progress
	psResult                           // action result
	psConfirm                          // y/N question before an uninstall or an update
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

// pluginListMsg is the plugin list as it is on disk now.
type pluginListMsg struct {
	plugins  []gleann.PluginMeta
	extra    map[string]bool // the names only plugins.json knows
	statuses []pluginStatus
	versions []string
	registry *gleann.PluginRegistry
}

// pluginUpdateCheckMsg answers whether a plugin has a newer release.
type pluginUpdateCheckMsg struct {
	plugin string
	update gleann.PluginUpdate
	err    error
}

// --- Model ---

// PluginModel is the TUI screen for plugin management.
type PluginModel struct {
	plugins       []gleann.PluginMeta
	extra         map[string]bool // registered plugins that are not in the catalog
	statuses      []pluginStatus
	versions      []string // installed version of each plugin, "" when unknown
	registry      *gleann.PluginRegistry
	loading       bool // the list is being read
	cursor        int
	scroll        int // first line of the detail view
	state         pluginScreenState
	width         int
	height        int
	quitting      bool
	status        string              // transient message, or the result ("✓ ..." or "✗ ...")
	actionMsg     string              // action in progress
	progressLines []string            // detailed progress log
	progress      chan string         // of the action in progress, nil when it has none
	actionOn      string              // the plugin of the action
	update        gleann.PluginUpdate // the newer release psConfirm asks about; Newer false = it asks to uninstall
	askedFrom     pluginScreenState   // where psConfirm goes back to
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

// NewPluginModel creates a new plugin management screen. Init reads the list.
func NewPluginModel() PluginModel { return PluginModel{loading: true} }

// readPluginList asks for the state of every plugin of the catalog and of the
// registered plugins it does not know, as GET /api/plugins does.
func readPluginList(catalog []gleann.PluginMeta) pluginListMsg {
	l := pluginListMsg{plugins: slices.Clone(catalog), extra: map[string]bool{}}
	reg, err := gleann.LoadPlugins()
	if err != nil {
		reg = &gleann.PluginRegistry{}
	}
	l.registry = reg
	for i := range reg.Plugins {
		p := &reg.Plugins[i]
		if p.Name == "" || slices.ContainsFunc(catalog, func(info gleann.PluginMeta) bool { return slices.Contains(pluginNames(info), p.Name) }) {
			continue
		}
		l.extra[p.Name] = true
		l.plugins = append(l.plugins, gleann.PluginMeta{
			Name: p.Name, Icon: "🔌", Extensions: p.Extensions, Description: gleann.UnknownPluginDescription,
		})
	}
	l.statuses = make([]pluginStatus, len(l.plugins))
	l.versions = make([]string, len(l.plugins))
	// The health requests are short, but slow ones must not add up.
	var wg sync.WaitGroup
	for i := range l.plugins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.statuses[i], l.versions[i] = checkPluginStatus(reg, l.plugins[i])
		}()
	}
	wg.Wait()
	return l
}

// refresh reads the states again.
func (m PluginModel) refresh() tea.Cmd {
	catalog := slices.DeleteFunc(slices.Clone(m.plugins), func(info gleann.PluginMeta) bool { return m.extra[info.Name] })
	return func() tea.Msg { return readPluginList(catalog) }
}

// setList shows a list that was read; the cursor stays on its plugin.
func (m *PluginModel) setList(l pluginListMsg) {
	name := ""
	if m.selected() {
		name = m.plugins[m.cursor].Name
	}
	m.plugins, m.extra, m.statuses, m.versions, m.registry, m.loading = l.plugins, l.extra, l.statuses, l.versions, l.registry, false
	at := slices.IndexFunc(m.plugins, func(info gleann.PluginMeta) bool { return info.Name == name })
	switch {
	case at >= 0:
		m.cursor = at
	default: // an uninstalled plugin that the catalog does not know
		m.cursor = max(0, min(m.cursor, len(m.plugins)-1))
		if name != "" && (m.state == psDetail || m.state == psConfirm) {
			m.state = psMain
		}
	}
}

// selected reports whether the cursor is on a plugin.
func (m PluginModel) selected() bool {
	return m.cursor >= 0 && m.cursor < len(m.plugins) && m.cursor < len(m.statuses)
}

// installedVersion is the version of the selected plugin, "" when unknown.
func (m PluginModel) installedVersion() string {
	if m.cursor < len(m.versions) {
		return m.versions[m.cursor]
	}
	return ""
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

// pluginNames are the names a catalog plugin may be installed under.
func pluginNames(info gleann.PluginMeta) []string {
	return append([]string{info.Name}, pluginAliases[info.Name]...)
}

// registered returns the plugins.json entry of a catalog plugin, or nil.
func registered(reg *gleann.PluginRegistry, info gleann.PluginMeta) *gleann.Plugin {
	if reg == nil {
		return nil
	}
	for i := range reg.Plugins {
		for _, c := range pluginNames(info) {
			if reg.Plugins[i].Name == c {
				return &reg.Plugins[i]
			}
		}
	}
	return nil
}

// checkPluginStatus returns the state of a plugin and its installed version.
func checkPluginStatus(reg *gleann.PluginRegistry, info gleann.PluginMeta) (pluginStatus, string) {
	if reg == nil {
		return statusNotInstalled, ""
	}

	if p := registered(reg, info); p != nil {
		if p.URL == "" {
			return statusInstalled, p.Version
		}
		state, version := gleann.PluginState(p)
		switch state {
		case gleann.PluginReady:
			return statusRunning, version
		case gleann.PluginNotReady:
			return statusNotReady, version
		}
		return statusInstalled, version
	}

	// Check if the plugin dir exists in <configDir>/plugins/.
	for _, c := range pluginNames(info) {
		if _, err := os.Stat(filepath.Join(gleannConfigDir(), "plugins", c)); err == nil {
			return statusInstalled, ""
		}
	}

	return statusNotInstalled, ""
}

// --- Tea interface ---

func (m PluginModel) Init() tea.Cmd {
	if !m.loading {
		return nil
	}
	// The catalog comes from the network (up to 3 s), so not in NewPluginModel.
	return func() tea.Msg { return readPluginList(gleann.FetchPluginCatalog()) }
}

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

	case pluginListMsg:
		if m.loading && m.state == psMain && m.status != "" {
			m.status = "↻ Refreshed"
		}
		m.setList(msg)
		// An action may have changed which programs the plugin lacks.
		if m.state == psResult && m.selected() && m.plugins[m.cursor].Name == m.actionOn {
			return m, m.fetchMissingTools()
		}
		return m, nil

	case pluginUpdateCheckMsg:
		if m.state != psAction || msg.plugin != m.actionOn {
			return m, nil
		}
		switch {
		case msg.err != nil:
			m.state, m.status = psResult, fmt.Sprintf("✗ could not look up the latest release of %s: %s", msg.plugin, msg.err)
		case !msg.update.Newer:
			m.state, m.status = psResult, fmt.Sprintf("✓ %s is up to date (%s)", msg.plugin, msg.update.Installed)
		default:
			m.state, m.update = psConfirm, msg.update
		}
		return m, nil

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
			m.status = fmt.Sprintf("✗ %s", msg.err)
		} else {
			m.status = fmt.Sprintf("✓ %s", msg.output)
		}
		m.progressLines, m.missing, m.progress = nil, nil, nil
		m.state, m.actionOn = psResult, msg.plugin
		return m, m.refresh() // then the programs it lacks, see pluginListMsg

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
		case psConfirm:
			return m.updateConfirm(msg)
		case psAction:
			if msg.String() == "ctrl+c" {
				// The action itself cannot be stopped half-way; keep taking
				// its progress lines, or it would wait for a reader.
				if ch := m.progress; ch != nil {
					go func() {
						for range ch {
						}
					}()
				}
				m.quitting = true
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

// updateConfirm answers the question of psConfirm: only y starts the action.
func (m PluginModel) updateConfirm(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	update := m.update.Newer
	m.state, m.update = m.askedFrom, gleann.PluginUpdate{}
	switch {
	case key == "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case !saysYes(key):
		return m, nil
	case update:
		return m.startUpdate()
	}
	return m.startUninstall()
}

// askUninstall asks before the selected plugin is removed.
func (m PluginModel) askUninstall() (tea.Model, tea.Cmd) {
	m.askedFrom, m.state, m.update = m.state, psConfirm, gleann.PluginUpdate{}
	return m, nil
}

// updatable reports whether the selected plugin has releases to update from.
func (m PluginModel) updatable() bool {
	return m.selected() && m.statuses[m.cursor] != statusNotInstalled && !m.extra[m.plugins[m.cursor].Name]
}

// checkUpdate looks up the latest release of the selected plugin; the answer
// is shown and, when it is newer, asked about (pluginUpdateCheckMsg).
func (m PluginModel) checkUpdate() (tea.Model, tea.Cmd) {
	info := m.installedMeta()
	m.askedFrom, m.state, m.actionOn = m.state, psAction, info.Name
	m.actionMsg, m.progressLines, m.progress = fmt.Sprintf("Looking up the latest release of %s...", info.Name), nil, nil
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		u, _, err := gleann.CheckPluginUpdate(ctx, info)
		return pluginUpdateCheckMsg{plugin: info.Name, update: u, err: err}
	}
}

// installedMeta is the catalog entry of the selected plugin under the name it
// is registered with (an old installation may have the old name).
func (m PluginModel) installedMeta() gleann.PluginMeta {
	info := m.plugins[m.cursor]
	if p := registered(m.registry, info); p != nil {
		info.Name = p.Name
	}
	return info
}

// runs reports whether the selected plugin runs now.
func (m PluginModel) runs() bool {
	s := m.statuses[m.cursor]
	return s == statusRunning || s == statusNotReady
}

// startUpdate installs the latest release of the selected plugin.
func (m PluginModel) startUpdate() (tea.Model, tea.Cmd) {
	info, note := m.installedMeta(), ""
	if m.runs() {
		note = ". The running copy keeps the old version until it is restarted."
	}
	return m.startWork(info.Name, "Updating", func(progress chan<- string) (string, error) {
		u, err := gleann.UpdatePlugin(context.Background(), info, false, progress)
		switch {
		case err != nil:
			return "", err
		case !u.Newer:
			return fmt.Sprintf("%s is up to date (%s)", info.Name, u.Installed), nil
		}
		return fmt.Sprintf("%s updated to %s", info.Name, u.Latest) + note, nil
	})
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
		if !m.selected() {
			break
		}
		m.state, m.settings, m.missing, m.scroll = psDetail, nil, nil, 0
		if m.runs() {
			if p := registered(m.registry, m.plugins[m.cursor]); p != nil {
				return m, tea.Batch(m.fetchMissingTools(), fetchSettingsSummary(m.plugins[m.cursor].Name, p.URL, (&gleann.PluginManager{}).TokenFor(p)))
			}
		}
		return m, m.fetchMissingTools()

	case "i":
		// Quick install.
		if m.selected() && m.statuses[m.cursor] == statusNotInstalled {
			return m.startInstall()
		}

	case "u":
		// Quick uninstall.
		if m.selected() && m.statuses[m.cursor] != statusNotInstalled {
			return m.askUninstall()
		}

	case "U":
		if m.updatable() {
			return m.checkUpdate()
		}

	case "r":
		if !m.loading {
			m.loading, m.status = true, "↻ Refreshing…"
			return m, m.refresh()
		}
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

	case "up", "k":
		m.scroll = max(0, min(m.scroll, m.maxScroll())-1)

	case "down", "j":
		m.scroll = min(m.scroll+1, m.maxScroll())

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

	case "u":
		if m.statuses[m.cursor] != statusNotInstalled {
			return m.askUninstall()
		}

	case "U":
		if m.updatable() {
			return m.checkUpdate()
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
	return m.startWork(info.Name, "Installing", func(progress chan<- string) (string, error) {
		return gleann.InstallPlugin(info, progress)
	})
}

// startWork runs an installation or an update and shows its progress lines;
// work returns the line to end with.
func (m PluginModel) startWork(name, doing string, work func(progress chan<- string) (string, error)) (tea.Model, tea.Cmd) {
	// Create a channel for progress updates.
	progressCh := make(chan string, 10)
	m.state, m.actionOn = psAction, name
	m.actionMsg = fmt.Sprintf("%s %s...", doing, name)
	m.progressLines, m.progress = nil, progressCh

	// Start the work in a goroutine.
	go func() {
		output, err := work(progressCh)
		if err != nil {
			progressCh <- fmt.Sprintf("ERROR: %v", err)
		} else {
			progressCh <- fmt.Sprintf("SUCCESS: %s", output)
		}
		close(progressCh)
	}()

	// Return a Cmd that continuously listens to the progress channel.
	return m, listenForProgress(name, progressCh)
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

// installedNames are the names the selected plugin is installed under: usually
// one, two when an old installation was never removed.
func (m PluginModel) installedNames() []string {
	var names []string
	for _, n := range pluginNames(m.plugins[m.cursor]) {
		if ok, err := gleann.PluginInstalled(n); ok || err != nil {
			names = append(names, n) // on an error the uninstall reports it
		}
	}
	if len(names) == 0 {
		names = []string{m.plugins[m.cursor].Name}
	}
	return names
}

func (m PluginModel) startUninstall() (tea.Model, tea.Cmd) {
	name, names, note := m.plugins[m.cursor].Name, m.installedNames(), ""
	if m.runs() {
		note = ". " + stillRuns
	}
	m.state, m.actionOn, m.progress = psAction, name, nil
	m.actionMsg = fmt.Sprintf("Uninstalling %s...", name)

	return m, func() tea.Msg {
		for _, n := range names {
			if _, err := gleann.UninstallPlugin(n); err != nil {
				return pluginActionMsg{plugin: name, action: "uninstall", err: fmt.Errorf("uninstall %s: %w", n, err)}
			}
		}
		return pluginActionMsg{plugin: name, action: "uninstall", output: "Uninstalled " + strings.Join(names, " and ") + note}
	}
}

// stillRuns is said about an uninstalled plugin that runs: this screen starts
// no plugins, so the process belongs to a gleann server or to the user.
const stillRuns = "It is running and was not started by this screen, so it keeps running until you stop it."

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
	case psConfirm:
		return tea.NewView(m.viewConfirm())
	default:
		return tea.NewView(m.viewMain())
	}
}

// colored renders a result line by its mark.
func colored(status string) string {
	switch mark := strings.TrimSpace(status); {
	case strings.HasPrefix(mark, "✗"):
		return ErrorBadge.Render(status)
	case strings.HasPrefix(mark, "✓"):
		return SuccessBadge.Render(status)
	}
	return status
}

func (m PluginModel) viewMain() string {
	header := "\n" + TitleStyle.Render(" 🔌 Plugins ") + "\n\n"

	// Plugin list.
	cut := func(s string) string { return cutLine(s, m.width, 8) }
	var lines []string
	cursorLine := 0
	for i, info := range m.plugins {
		cursor := "  "
		style := NormalItemStyle
		descSt := DescStyle

		if i == m.cursor {
			cursor = ActiveItemStyle.Render("▸ ")
			style = ActiveItemStyle
			descSt = ActiveDescStyle
			cursorLine = len(lines)
		}

		title := style.Render(fmt.Sprintf("%s %s", info.Icon, info.Name))
		status := m.statuses[i].Badge()
		if i < len(m.versions) && m.versions[i] != "" {
			status += lipgloss.NewStyle().Foreground(ColorDimFg).Render("  " + m.versions[i])
		}
		exts := lipgloss.NewStyle().Foreground(ColorDimFg).Render("    " + cut(strings.Join(info.Extensions, " ")))
		lines = append(lines, cursor+title+"  "+status, "    "+descSt.Render(cut(info.Description)), exts, "")
	}
	switch {
	case m.loading && len(lines) == 0:
		lines = append(lines, "  "+DescStyle.Render("Reading the plugin list…"), "")
	case len(lines) == 0:
		lines = append(lines, "  "+DescStyle.Render("No plugins."), "")
	}

	// Status message and footer.
	footer := "\n"
	if m.status != "" {
		footer += "  " + colored(m.status) + "\n\n"
	}
	help := "↑/↓ navigate • enter detail"
	if m.selected() {
		if m.statuses[m.cursor] == statusNotInstalled {
			help += " • i install"
		} else {
			help += " • u uninstall"
		}
		if m.updatable() {
			help += " • U update"
		}
	}
	footer += HelpStyle.Render(wrapText(help+" • r refresh • q back", cmp.Or(m.width, defaultWidth)-4, "  "))
	return header + fitLines(lines, cursorLine, m.height, header, footer) + footer
}

// location is where the selected plugin is (or would be) installed.
func (m PluginModel) location() string {
	plugins := filepath.Join(gleannConfigDir(), "plugins")
	for _, n := range pluginNames(m.plugins[m.cursor]) {
		if _, err := os.Lstat(filepath.Join(plugins, n)); err == nil {
			return filepath.Join(plugins, n)
		}
	}
	if p := registered(m.registry, m.plugins[m.cursor]); p != nil && len(p.Command) > 0 {
		return p.Command[0]
	}
	return filepath.Join(plugins, m.plugins[m.cursor].Name)
}

// detailLines are the scrollable lines of the detail view.
func (m PluginModel) detailLines() []string {
	info := m.plugins[m.cursor]
	status := m.statuses[m.cursor]
	valueSt := lipgloss.NewStyle().Foreground(ColorFg)
	var lines []string
	block := func(s string) { lines = append(lines, strings.Split(strings.TrimSuffix(s, "\n"), "\n")...) }

	// Description.
	for _, l := range strings.Split(wrapText(info.Description, m.width, "  "), "\n") {
		lines = append(lines, valueSt.Render(l))
	}
	lines = append(lines, "")

	// Details table.
	const labelWidth = 16
	row := func(label, value string) {
		if value != "" {
			lines = append(lines, labelledRow(label, value, labelWidth, m.width, valueSt)...)
		}
	}
	lines = append(lines, labelledRow("Status:", "", labelWidth, m.width, valueSt)[0]+status.Badge())
	if status != statusNotInstalled {
		row("Version:", cmp.Or(m.installedVersion(), "unknown"))
	}
	row("Language:", info.Language)
	row("Repository:", info.RepoURL)
	row("Extensions:", strings.Join(info.Extensions, ", "))
	row("Location:", m.location())
	lines = append(lines, "")

	if miss := m.viewMissing(); miss != "" {
		block(miss)
	}

	// Current settings, read from the running plugin (see fetchSettingsSummary).
	if status != statusNotInstalled && len(m.settings) > 0 {
		lines = append(lines, "", "  "+lipgloss.NewStyle().Foreground(ColorAccent).Bold(true).Render("Settings"))
		// Setting labels are longer than the fixed-width labels above.
		w := 0
		for _, r := range m.settings {
			w = max(w, lipgloss.Width(r.label)+1)
		}
		w = min(w, cmp.Or(m.width, defaultWidth)/2)
		for _, r := range m.settings {
			label := ansi.Truncate(r.label+":", w, "…")
			lines = append(lines, labelledRow(label, r.value, w, m.width, valueSt)...)
		}
	}
	return append(lines, "")
}

// detailFrame is what stays in place around the scrolled lines.
func (m PluginModel) detailFrame() (header, footer string) {
	info := m.plugins[m.cursor]
	status := m.statuses[m.cursor]
	header = "\n" + TitleStyle.Render(fmt.Sprintf(" %s %s ", info.Icon, info.Name)) + "\n\n"

	// Actions.
	action := func(c color.Color, s string) { footer += "\n  " + lipgloss.NewStyle().Foreground(c).Render(s) }
	help := "esc back"
	if status == statusNotInstalled {
		action(ColorSuccess, "Press i to install")
		help += " • i install"
	} else {
		if info.HasSettings {
			action(ColorAccent, "Press c to configure")
			help += " • c configure"
		}
		if m.updatable() {
			action(ColorAccent, "Press U to look for an update")
			help += " • U update"
		}
		action(ColorError, "Press u to uninstall")
		help += " • u uninstall"
	}
	footer += "\n\n" + HelpStyle.Render(wrapText("↑/↓ scroll • "+help, cmp.Or(m.width, defaultWidth)-4, "  "))
	return header, footer
}

// detailRoom is how many of the detail lines the screen shows (0 = all).
func (m PluginModel) detailRoom() int {
	if m.height <= 0 {
		return 0
	}
	header, footer := m.detailFrame()
	return max(m.height-strings.Count(header, "\n")-strings.Count(footer, "\n"), 5)
}

// maxScroll is the last useful value of scroll.
func (m PluginModel) maxScroll() int {
	if n := m.detailRoom(); n > 0 {
		return max(0, len(m.detailLines())-n)
	}
	return 0
}

func (m PluginModel) viewDetail() string {
	lines, room := m.detailLines(), m.detailRoom()
	header, footer := m.detailFrame()
	if room > 0 && len(lines) > room {
		start := min(m.scroll, len(lines)-room)
		lines = lines[start : start+room]
	}
	return header + strings.Join(lines, "\n") + footer
}

// viewConfirm is the question before an uninstall or an update.
func (m PluginModel) viewConfirm() string {
	name := m.plugins[m.cursor].Name
	var b strings.Builder
	para := func(s string) { b.WriteString(wrapText(s, m.width, "  ") + "\n\n") }
	b.WriteString("\n\n")
	question := "Uninstall " + name + "?"
	if m.update.Newer {
		question = "Update " + name + "?"
		b.WriteString(ActiveItemStyle.Render("  "+question) + "\n\n")
		b.WriteString("  Installed:  " + cmp.Or(m.update.Installed, "unknown") + "\n")
		b.WriteString("  Latest:     " + m.update.Latest + "\n\n")
		para("The release is downloaded from GitHub and replaces the installed program. Settings stay.")
		if m.runs() {
			para("The plugin is running: the running copy keeps the old version until it is restarted.")
		}
	} else {
		b.WriteString(ActiveItemStyle.Render("  "+question) + "\n\n")
		p, dir := registered(m.registry, m.plugins[m.cursor]), m.location()
		inside := strings.HasPrefix(dir, filepath.Join(gleannConfigDir(), "plugins")+string(filepath.Separator))
		switch {
		case !inside:
			para("This removes its entry in plugins.json. The program itself was not installed by gleann and stays: " + dir)
		case p != nil:
			para("This removes " + dir + " and its entry in plugins.json. Its settings and models stay.")
		default:
			para("This removes " + dir + ". Its settings and models stay.")
		}
		if m.runs() {
			para(stillRuns)
		}
	}
	b.WriteString("  " + question + " [y/N] \n\n")
	b.WriteString(HelpStyle.Render("  y yes • any other key no") + "\n")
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
			b.WriteString(style.Render(wrapText(line, m.width, "  ")) + "\n")
		}
		b.WriteString("\n")
	} else {
		b.WriteString(HelpStyle.Render("  Please wait...") + "\n")
	}
	leave := "  ctrl+c leave"
	if m.progress != nil {
		leave += " (the work goes on while gleann runs)"
	}
	b.WriteString(HelpStyle.Render(leave) + "\n")

	return b.String()
}

func (m PluginModel) viewResult() string {
	var b strings.Builder

	b.WriteString("\n\n")
	b.WriteString(colored(wrapText(m.status, m.width-2, "  ")) + "\n")
	b.WriteString("\n")
	if miss := m.viewMissing(); miss != "" {
		b.WriteString(miss + "\n")
	}
	b.WriteString(HelpStyle.Render("  Press any key to continue") + "\n")

	return b.String()
}
