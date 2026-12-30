package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Both uninstall entries ask first, name the data directory and do nothing
// unless the answer is y. The wizard and the settings menu share the step.
func TestUninstallAsksFirst(t *testing.T) {
	home := testHome(t)
	for _, menu := range []bool{false, true} {
		for i, opt := range installOptionsFor("linux") {
			if !opt.uninstall {
				continue
			}
			open := func() OnboardModel {
				m := NewOnboardModel()
				if menu {
					m = testMenu(t, ollamaCfg())
				}
				m.installOptions = installOptionsFor("linux")
				m.phase, m.installOptionIdx = phaseInstall, i
				m, _ = step(t, m, "enter")
				return m
			}
			m := open()
			view := m.View().Content
			if m.done || !strings.Contains(view, "[y/N]") || !strings.Contains(strings.ReplaceAll(view, "\n  ", ""), filepath.Join(home, ".gleann")) {
				t.Fatalf("%q must ask and name the directory:\n%s", opt.label, view)
			}
			if strings.Contains(view, "cannot be undone") != opt.uninstallData {
				t.Errorf("%q: the question says the wrong thing about the data:\n%s", opt.label, view)
			}
			for _, key := range []string{"n", "esc", "enter", "q"} {
				got, cmd := step(t, open(), key)
				if got.done || cmd != nil || got.askUninstall || got.phase != phaseInstall || got.installChosen.uninstall {
					t.Errorf("%q answered %s must go back to the list: %+v", opt.label, key, got.installChosen)
				}
			}
			m, cmd := step(t, m, "y")
			if r := m.Result(); !m.done || cmd == nil || !r.Uninstall || r.UninstallData != opt.uninstallData {
				t.Errorf("%q answered y: %+v", opt.label, r)
			}
		}
	}
}

// A data directory with files of the user is refused before anything is
// removed, as on the command line.
func TestUninstallRefusesAForeignDataDir(t *testing.T) {
	testHome(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "thesis.tex"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GLEANN_CONFIG_DIR", dir)
	m := NewOnboardModel()
	m.installOptions = installOptionsFor("linux")
	m.phase, m.installOptionIdx = phaseInstall, len(m.installOptions)-1
	m, _ = step(t, m, "enter")
	if m.askUninstall || m.done || !strings.Contains(m.View().Content, "Nothing was removed") {
		t.Errorf("ask=%v done=%v\n%s", m.askUninstall, m.done, m.View().Content)
	}
}

// Uninstall takes the line the installer added to .bashrc out again and leaves
// every other byte alone.
func TestRemoveCompletionsCleansTheRcFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no shell completions on Windows")
	}
	const before = "export A=1\n# gleann shell completion is great\nalias g=gleann\n"
	for _, c := range []struct{ name, after string }{
		{"last", ""},
		{"text added below", "export B=2\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := testHome(t)
			// The rc file may be a link into a dotfiles repository.
			real := filepath.Join(home, "dotfiles-bashrc")
			if err := os.WriteFile(real, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			rc := filepath.Join(home, ".bashrc")
			if err := os.Symlink(real, rc); err != nil {
				t.Skip("no symlinks here")
			}
			InstallCompletions()
			f, err := os.ReadFile(rc)
			if err != nil || !strings.Contains(string(f), "# gleann completion") {
				t.Fatalf("the installer adds the line: %q %v", f, err)
			}
			if err := os.WriteFile(rc, append(f, c.after...), 0o600); err != nil {
				t.Fatal(err)
			}
			removed := RemoveCompletions()
			if !strings.Contains(strings.Join(removed, "\n"), "completion line in "+rc) {
				t.Errorf("not reported: %v", removed)
			}
			if got, _ := os.ReadFile(rc); string(got) != before+c.after {
				t.Errorf("rc file = %q, want %q", got, before+c.after)
			}
			if fi, _ := os.Lstat(rc); fi.Mode()&os.ModeSymlink == 0 {
				t.Error("the link was replaced")
			}
			if again := RemoveCompletions(); len(again) != 0 {
				t.Errorf("a second run changes something: %v", again)
			}
		})
	}
	// The comment was removed by hand: only our own line goes.
	home := testHome(t)
	rc := filepath.Join(home, ".bashrc")
	path := filepath.Join(home, ".local", "share", "bash-completion", "completions", "gleann")
	if err := os.WriteFile(rc, []byte("a\n"+sourceLine(path)+"\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	RemoveCompletions()
	if got, _ := os.ReadFile(rc); string(got) != "a\nb\n" {
		t.Errorf("rc file = %q", got)
	}
}
