package gleann

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fakePluginBinary(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	p := filepath.Join(t.TempDir(), "gleann-plugin-x")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMissingPluginTools(t *testing.T) {
	bin := fakePluginBinary(t, `[ "$1 $2" = "deps --json" ] || exit 9
echo '{"tools":[{"name":"poppler","ok":true},{"name":"ffmpeg","ok":false,"needed_for":"audio","install":["sudo","apt-get","install","-y","ffmpeg"]},{"name":"other","ok":false}]}'
exit 1`)
	got := MissingPluginTools(bin)
	if len(got) != 2 || got[0].Name != "ffmpeg" || got[0].Hint() != "sudo apt-get install -y ffmpeg" ||
		got[1].Hint() != "install other with your package manager" {
		t.Fatalf("got %+v", got)
	}
	// A plugin from before the command prints its usage.
	if got := MissingPluginTools(fakePluginBinary(t, "echo usage; exit 2")); got != nil {
		t.Errorf("old plugin: %+v", got)
	}
	if got := MissingPluginTools(filepath.Join(t.TempDir(), "absent")); got != nil {
		t.Errorf("absent binary: %+v", got)
	}
}

func TestPluginBinary(t *testing.T) {
	reg := &PluginRegistry{Plugins: []Plugin{
		{Name: "gleann-plugin-a", Command: []string{"/opt/gleann-plugin-a", "--serve"}},
		{Name: "gleann-plugin-b", Command: []string{"python3", "main.py"}},
		{Name: "gleann-plugin-c", URL: "http://localhost:1"},
	}}
	for name, want := range map[string]string{"gleann-plugin-a": "/opt/gleann-plugin-a", "gleann-plugin-b": "", "gleann-plugin-c": "", "x": ""} {
		if got := PluginBinary(reg, name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if PluginBinary(nil, "x") != "" {
		t.Error("nil registry")
	}
}

func TestSetupFailureNamesTheCause(t *testing.T) {
	err := errors.New("exit status 1")
	if got := setupFailure(err, []byte("4 of 9 MB\nerror: no space left on device\n")); !strings.HasSuffix(got, "no space left on device") {
		t.Errorf("got %q", got)
	}
	if got := setupFailure(err, nil); got != "exit status 1" {
		t.Errorf("got %q", got)
	}
}
