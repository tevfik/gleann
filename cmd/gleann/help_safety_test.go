package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenSubcommandHelpHasNoSideEffects(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", cfgDir)

	// Create initial token.
	out1 := captureStdout(t, func() { cmdToken([]string{"show"}) })
	origToken := strings.TrimSpace(out1)
	if !strings.HasPrefix(origToken, "gl_") {
		t.Fatalf("expected admin token starting with gl_, got %q", origToken)
	}

	// token show --help must print usage, NOT the secret token.
	showHelp := captureStdout(t, func() { cmdToken([]string{"show", "--help"}) })
	if strings.Contains(showHelp, origToken) || !strings.Contains(showHelp, "Usage: gleann token") {
		t.Fatalf("token show --help leaked token or omitted usage: %q", showHelp)
	}

	// token rotate --help must print usage and leave admin.token unchanged.
	rotateHelp := captureStdout(t, func() { cmdToken([]string{"rotate", "--help"}) })
	if !strings.Contains(rotateHelp, "Usage: gleann token") {
		t.Fatalf("token rotate --help omitted usage: %q", rotateHelp)
	}
	afterRaw, err := os.ReadFile(filepath.Join(cfgDir, "auth", "admin.token"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(afterRaw)); got != origToken {
		t.Fatalf("token rotate --help mutated admin.token!")
	}
}

func TestPluginSubcommandHelpHasNoSideEffects(t *testing.T) {
	t.Setenv("GLEANN_CONFIG_DIR", t.TempDir())
	for _, sub := range []string{"update", "install"} {
		out := captureStdout(t, func() { cmdPlugin([]string{sub, "--help"}) })
		if !strings.Contains(out, "gleann plugin") {
			t.Fatalf("plugin %s --help did not print usage: %q", sub, out)
		}
	}
}

func TestWantsHelpInMCPFlag(t *testing.T) {
	if !wantsHelpIn([]string{"foo", "--docs", ".", "--mcp", "--help"}, buildFlags) {
		t.Fatal("expected bare --mcp followed by --help to request help")
	}
	if !wantsHelpIn([]string{"foo", "--docs", ".", "--mcp", "false", "--help"}, buildFlags) {
		t.Fatal("expected --mcp false --help to request help")
	}
	if wantsHelpIn([]string{"--model", "--help", "q"}, askFlags) {
		t.Fatal("expected --model --help to treat --help as model value")
	}
}
