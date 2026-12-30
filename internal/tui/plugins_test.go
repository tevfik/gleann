package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tevfik/gleann/pkg/gleann"
)

// testPluginServer is a running plugin: /health answers ready, /settings
// returns a small form and requires the plugin token.
func testPluginServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok","ready":true}`))
		case "/settings":
			if r.Header.Get("Authorization") != "Bearer tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"fields":[
				{"key":"ocr","label":"OCR","type":"bool","value":true},
				{"key":"lang","label":"Language","type":"text","value":"tr"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// testRegisterPlugins writes ~/.gleann/plugins.json.
func testRegisterPlugins(t *testing.T, home string, plugins ...gleann.Plugin) {
	t.Helper()
	data, err := json.Marshal(gleann.PluginRegistry{Plugins: plugins})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// testPluginModel is a plugin screen over the given catalog entries with
// statuses computed the way Init does.
func testPluginModel(plugins ...gleann.PluginMeta) PluginModel {
	m := PluginModel{width: 100, height: 40}
	m.setList(readPluginList(plugins))
	return m
}

func testEmptyPath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	// Windows also looks for pip-installed scripts under %APPDATA%.
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
}

func TestPluginRunningShowsItsSettings(t *testing.T) {
	home := testHome(t)
	srv := testPluginServer(t)
	testRegisterPlugins(t, home, gleann.Plugin{Name: "gleann-plugin-docs", URL: srv.URL})

	m := testPluginModel(gleann.PluginMeta{Name: "gleann-plugin-docs", Description: "docs", HasSettings: true})
	if m.statuses[0] != statusRunning {
		t.Fatalf("a registered plugin answering /health ready is running, got %v", m.statuses[0])
	}
	registered(m.registry, m.plugins[0]).Token = "tok"

	r, cmd := m.Update(testKey("enter"))
	pm := r.(PluginModel)
	if pm.state != psDetail || cmd == nil {
		t.Fatalf("enter on a running plugin opens the detail view and reads its settings: state=%v cmd=%v", pm.state, cmd)
	}
	msg := cmd().(settingsSummaryMsg)
	r, _ = pm.Update(msg)
	pm = r.(PluginModel)
	want := []settingRow{{"OCR", "on"}, {"Language", "tr"}}
	if len(pm.settings) != 2 || pm.settings[0] != want[0] || pm.settings[1] != want[1] {
		t.Fatalf("settings = %+v, want %+v", pm.settings, want)
	}
	view := pm.View().Content
	for _, s := range []string{"Settings", "OCR:", "Language:", "Press c to configure", "c configure"} {
		if !strings.Contains(view, s) {
			t.Errorf("detail view lacks %q:\n%s", s, view)
		}
	}

	// A late summary for another plugin, or outside the detail view, is dropped.
	r, _ = pm.Update(settingsSummaryMsg{plugin: "other", rows: []settingRow{{"x", "y"}}})
	if got := r.(PluginModel).settings; len(got) != 2 {
		t.Errorf("summary of another plugin replaced the rows: %+v", got)
	}
	pm.state = psMain
	r, _ = pm.Update(settingsSummaryMsg{plugin: "gleann-plugin-docs"})
	if got := r.(PluginModel).settings; len(got) != 2 {
		t.Errorf("summary outside the detail view must be ignored: %+v", got)
	}
}

func TestPluginRegisteredButDownIsInstalled(t *testing.T) {
	home := testHome(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens any more
	testRegisterPlugins(t, home, gleann.Plugin{Name: "gleann-docs", URL: url})
	m := testPluginModel(gleann.PluginMeta{Name: "gleann-plugin-docs"}) // legacy alias registered
	if m.statuses[0] != statusInstalled {
		t.Fatalf("status = %v, want installed", m.statuses[0])
	}
	r, cmd := m.Update(testKey("enter"))
	if r.(PluginModel).state != psDetail || cmd != nil {
		t.Error("an installed but stopped plugin opens the detail view without reading settings")
	}
}

func TestPluginBrokenRegistryCountsAsEmpty(t *testing.T) {
	home := testHome(t)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := testPluginModel(gleann.PluginMeta{Name: "p"})
	if m.registry == nil || len(m.registry.Plugins) != 0 || m.statuses[0] != statusNotInstalled {
		t.Errorf("registry=%+v status=%v", m.registry, m.statuses[0])
	}
}

func TestPluginMainKeys(t *testing.T) {
	testHome(t)
	testEmptyPath(t) // no git: installs fail at once, offline

	t.Run("u uninstalls only installed plugins", func(t *testing.T) {
		m := actionTestModel(statusNotInstalled, statusInstalled)
		m.state = psMain
		if r, cmd := m.Update(testKey("u")); cmd != nil || r.(PluginModel).state != psMain {
			t.Error("u on a missing plugin must do nothing")
		}
		m.cursor = 1
		r, cmd := m.Update(testKey("u"))
		if pm := r.(PluginModel); pm.state != psConfirm || cmd != nil {
			t.Fatalf("u must ask first: state=%v", pm.state)
		}
		for _, no := range []string{"n", "enter", "esc", "u"} {
			back, cmd := r.Update(testKey(no))
			if pm := back.(PluginModel); pm.state != psMain || cmd != nil {
				t.Errorf("%s must mean no: state=%v", no, pm.state)
			}
		}
		r, cmd = r.Update(testKey("y"))
		if pm := r.(PluginModel); pm.state != psAction || cmd == nil || !strings.Contains(pm.actionMsg, "Uninstalling plug-b") {
			t.Fatalf("state=%v msg=%q", pm.state, pm.actionMsg)
		}
		if msg := cmd().(pluginActionMsg); msg.action != "uninstall" || msg.plugin != "plug-b" {
			t.Errorf("uninstall result %+v", msg)
		}
	})

	t.Run("i installs only missing plugins", func(t *testing.T) {
		m := actionTestModel(statusInstalled)
		m.state = psMain
		if _, cmd := m.Update(testKey("i")); cmd != nil {
			t.Error("i on an installed plugin must do nothing")
		}
		m = actionTestModel(statusNotInstalled)
		m.state = psMain
		m.plugins[0].RepoURL = filepath.Join(t.TempDir(), "no-such-repo")
		r, cmd := m.Update(testKey("i"))
		if pm := r.(PluginModel); pm.state != psAction || cmd == nil || !strings.Contains(pm.actionMsg, "Installing plug-a") {
			t.Fatalf("state=%v msg=%q", pm.state, pm.actionMsg)
		}
		for i := 0; i < 100; i++ {
			switch msg := cmd().(type) {
			case pluginInstallProgressMsg:
				cmd = msg.continueCmd
				continue
			case pluginActionMsg:
				if msg.err == nil {
					t.Errorf("install from a missing repository succeeded: %+v", msg)
				}
			}
			break
		}
	})

	t.Run("keys are ignored while an action runs", func(t *testing.T) {
		m := actionTestModel(statusInstalled)
		m.state = psAction
		r, cmd := m.Update(testKey("q"))
		if cmd != nil || r.(PluginModel).state != psAction || r.(PluginModel).quitting {
			t.Error("q during an action must be ignored")
		}
	})
}

func TestPluginViews(t *testing.T) {
	testHome(t)
	m := actionTestModel(statusNotInstalled)
	m.state = psMain
	m.plugins[0].Extensions = []string{".pdf", ".docx"}
	m.status = "↻ Refreshed"

	main := m.viewMain()
	for _, s := range []string{".pdf .docx", "↻ Refreshed"} {
		if !strings.Contains(main, s) {
			t.Errorf("main view lacks %q:\n%s", s, main)
		}
	}
	detail := m.viewDetail()
	for _, s := range []string{"Press i to install", "esc back • i install"} {
		if !strings.Contains(detail, s) {
			t.Errorf("detail view lacks %q:\n%s", s, detail)
		}
	}

	m.statuses[0] = statusInstalled
	m.plugins[0].HasSettings = false
	detail = m.viewDetail()
	if !strings.Contains(detail, "Press u to uninstall") {
		t.Errorf("detail view of an installed plugin:\n%s", detail)
	}
	if strings.Contains(detail, "configure") {
		t.Errorf("a plugin without settings offers configure:\n%s", detail)
	}
}

func TestFetchSettingsSummaryFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad/settings":
			_, _ = w.Write([]byte("{not json"))
		case "/auth/settings":
			if r.Header.Get("Authorization") != "Bearer secret" {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"fields":[{"key":"a","label":"A","type":"text","value":"x"},
				{"key":"b","label":"B","type":"text","value":null}]}`))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	cases := []struct {
		name, url, token string
		rows             []settingRow
	}{
		{"invalid url", "http://bad\x7fhost", "", nil},
		{"connection refused", closedURL, "", nil},
		{"server error", srv.URL + "/err", "", nil},
		{"invalid json", srv.URL + "/bad", "", nil},
		{"token sent, empty values skipped", srv.URL + "/auth/", "secret", []settingRow{{"A", "x"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := fetchSettingsSummary("p", tc.url, tc.token)().(settingsSummaryMsg)
			if msg.plugin != "p" || len(msg.rows) != len(tc.rows) {
				t.Fatalf("msg = %+v, want rows %+v", msg, tc.rows)
			}
			for i := range tc.rows {
				if msg.rows[i] != tc.rows[i] {
					t.Errorf("row %d = %+v, want %+v", i, msg.rows[i], tc.rows[i])
				}
			}
		})
	}
}

// A plugin that answers but is still loading its models is not running yet.
func TestPluginNotReadyIsNotRunning(t *testing.T) {
	home := testHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","ready":false}`))
	}))
	t.Cleanup(srv.Close)
	testRegisterPlugins(t, home, gleann.Plugin{Name: "gleann-plugin-docs", URL: srv.URL})

	m := testPluginModel(gleann.PluginMeta{Name: "gleann-plugin-docs"})
	if m.statuses[0] == statusRunning {
		t.Errorf("a plugin that answers ready:false is shown as %v", m.statuses[0])
	}
}

// The question before an uninstall names what goes, what stays, and that a
// running plugin is not stopped; the result says so again.
func TestPluginUninstallQuestion(t *testing.T) {
	home := testHome(t)
	srv := testPluginServer(t)
	dir := filepath.Join(home, ".gleann", "plugins", "gleann-docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Installed under the old name, and it runs.
	testRegisterPlugins(t, home, gleann.Plugin{Name: "gleann-docs", URL: srv.URL}, gleann.Plugin{Name: "other"})
	m := testPluginModel(gleann.PluginMeta{Name: "gleann-plugin-docs"})
	m.width = 300 // no line breaks inside the texts
	r, _ := m.Update(testKey("u"))
	view := r.(PluginModel).View().Content
	for _, s := range []string{dir, "Its settings and models stay", "keeps running until you stop it", "[y/N]"} {
		if !strings.Contains(view, s) {
			t.Errorf("the question lacks %q:\n%s", s, view)
		}
	}
	r, cmd := r.Update(testKey("y"))
	r, cmd = r.Update(cmd())
	pm := r.(PluginModel)
	if pm.state != psResult || !strings.Contains(pm.status, "✓ Uninstalled gleann-docs") || !strings.Contains(pm.status, "keeps running") {
		t.Fatalf("state=%v status=%q", pm.state, pm.status)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s must be gone: %v", dir, err)
	}
	reg, err := gleann.LoadPlugins()
	if err != nil || len(reg.Plugins) != 1 || reg.Plugins[0].Name != "other" {
		t.Errorf("plugins.json = %+v, %v", reg, err)
	}
	r, _ = pm.Update(cmd())
	if pm = r.(PluginModel); pm.statuses[0] != statusNotInstalled {
		t.Errorf("status = %v", pm.statuses[0])
	}
}

// A plugin that only plugins.json knows is listed, and can be removed but not
// updated or installed.
func TestPluginOutsideTheCatalogIsListed(t *testing.T) {
	home := testHome(t)
	testRegisterPlugins(t, home,
		gleann.Plugin{Name: "gleann-docs"}, // the old name of a catalog plugin
		gleann.Plugin{Name: "my-reader", Version: "0.3.0", Extensions: []string{".xyz"}, Command: []string{"/opt/my-reader"}})
	m := testPluginModel(gleann.PluginMeta{Name: "gleann-plugin-docs"})
	if len(m.plugins) != 2 || m.plugins[1].Name != "my-reader" || m.statuses[1] != statusInstalled || m.versions[1] != "0.3.0" {
		t.Fatalf("plugins = %+v, statuses %v, versions %v", m.plugins, m.statuses, m.versions)
	}
	r, _ := m.Update(testKey("down"))
	if r, cmd := r.Update(testKey("U")); cmd != nil || r.(PluginModel).state != psMain {
		t.Error("U must do nothing without a repository")
	}
	r, _ = r.Update(testKey("enter"))
	view := r.(PluginModel).View().Content
	if !strings.Contains(view, "0.3.0") || !strings.Contains(view, gleann.UnknownPluginDescription) || strings.Contains(view, "U update") {
		t.Errorf("detail view:\n%s", view)
	}
	r, _ = r.Update(testKey("u"))
	if view := r.(PluginModel).View().Content; !strings.Contains(view, "was not installed by gleann") {
		t.Errorf("the question must not promise to remove the program:\n%s", view)
	}
	r, cmd := r.Update(testKey("y"))
	r, cmd = r.Update(cmd())
	r, _ = r.Update(cmd())
	if pm := r.(PluginModel); len(pm.plugins) != 1 || pm.cursor != 0 {
		t.Errorf("after the uninstall: %+v, cursor %d", pm.plugins, pm.cursor)
	}
}

// U looks first, shows both versions and asks; nothing is installed before y.
func TestPluginUpdateAsksWithTheVersions(t *testing.T) {
	testHome(t)
	m := actionTestModel(statusRunning)
	r, cmd := m.Update(testKey("U"))
	pm := r.(PluginModel)
	if pm.state != psAction || cmd == nil || !strings.Contains(pm.actionMsg, "latest release") {
		t.Fatalf("state=%v msg=%q", pm.state, pm.actionMsg)
	}
	answer := func(u gleann.PluginUpdate, err error) PluginModel {
		r, _ := pm.Update(pluginUpdateCheckMsg{plugin: "plug-a", update: u, err: err})
		return r.(PluginModel)
	}
	if got := answer(gleann.PluginUpdate{}, os.ErrDeadlineExceeded); got.state != psResult || !strings.HasPrefix(got.status, "✗ could not look up") {
		t.Errorf("failed check: %v %q", got.state, got.status)
	}
	if got := answer(gleann.PluginUpdate{Installed: "v1.2.3", Latest: "v1.2.3"}, nil); got.state != psResult || !strings.Contains(got.status, "up to date (v1.2.3)") {
		t.Errorf("same version: %v %q", got.state, got.status)
	}
	asked := answer(gleann.PluginUpdate{Installed: "v1.2.3", Latest: "v1.3.0", Newer: true}, nil)
	view := asked.View().Content
	for _, s := range []string{"v1.2.3", "v1.3.0", "Update plug-a? [y/N]", "running copy keeps the old version"} {
		if !strings.Contains(view, s) {
			t.Errorf("the question lacks %q:\n%s", s, view)
		}
	}
	back, cmd := asked.Update(testKey("enter"))
	if got := back.(PluginModel); got.state != psDetail || cmd != nil || got.update.Newer {
		t.Errorf("enter must mean no: state=%v", got.state)
	}
	// An answer that comes after the screen was left is dropped.
	if late, _ := back.Update(pluginUpdateCheckMsg{plugin: "plug-a", update: gleann.PluginUpdate{Newer: true}}); late.(PluginModel).state != psDetail {
		t.Error("a late answer opened the question")
	}
}

// ctrl+c leaves a running action, whose goroutine must not hang on a progress
// line that nobody takes.
func TestPluginActionCanBeLeft(t *testing.T) {
	testHome(t)
	m := actionTestModel(statusInstalled)
	finished := make(chan struct{})
	r, _ := m.startWork("plug-a", "Updating", func(progress chan<- string) (string, error) {
		for range 100 {
			progress <- "line"
		}
		close(finished)
		return "", nil
	})
	r, cmd := r.Update(testKey("ctrl+c"))
	if !r.(PluginModel).Quitting() || cmd == nil {
		t.Fatal("ctrl+c must leave the screen")
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the action hangs")
	}
}

func TestPluginScreensFitTheTerminal(t *testing.T) {
	testHome(t)
	statuses := []pluginStatus{statusInstalled, statusNotInstalled, statusRunning, statusInstalled, statusInstalled, statusInstalled, statusInstalled}
	m := actionTestModel(statuses...)
	for i := range m.plugins {
		m.plugins[i].Icon = "🔌"
		m.plugins[i].Description = strings.Repeat("a long description ", 12)
		m.plugins[i].Extensions = strings.Split(strings.Repeat(".ext ", 60), " ")
	}
	for i := range 30 {
		m.settings = append(m.settings, settingRow{"Setting " + strconv.Itoa(i), strings.Repeat("value ", 30)})
	}
	for _, state := range []pluginScreenState{psMain, psDetail, psConfirm, psResult} {
		for i := range m.plugins {
			m.state, m.cursor, m.status = state, i, ""
			if state == psResult {
				m.status = "✗ " + strings.Repeat("a long error ", 20)
			}
			out := ansi.Strip(m.View().Content)
			if w, h := lipgloss.Width(out), lipgloss.Height(out); w > 80 || h > 24 {
				t.Errorf("state %v, plugin %d: %dx%d", state, i, w, h)
			}
			if name := m.plugins[i].Name; state != psResult && !strings.Contains(out, name) {
				t.Errorf("state %v: %s is not on screen", state, name)
			}
		}
	}
	m.state, m.cursor = psDetail, 0
	if strings.Contains(m.View().Content, "Setting 29") {
		t.Fatal("the last setting cannot fit without scrolling")
	}
	for range 200 {
		m = testPress(m, "down").(PluginModel)
	}
	if !strings.Contains(m.View().Content, "Setting 29") {
		t.Errorf("down must scroll to the end:\n%s", m.View().Content)
	}
}
