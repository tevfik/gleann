package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
)

// mainCommands returns the case values of `switch cmd` in main.go, one slice
// per case.
func mainCommands(t *testing.T) [][]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var cases [][]string
	ast.Inspect(file, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		if id, ok := sw.Tag.(*ast.Ident); !ok || id.Name != "cmd" {
			return true
		}
		for _, stmt := range sw.Body.List {
			var names []string
			for _, e := range stmt.(*ast.CaseClause).List {
				if lit, ok := e.(*ast.BasicLit); ok {
					s, _ := strconv.Unquote(lit.Value)
					names = append(names, s)
				}
			}
			if len(names) > 0 {
				cases = append(cases, names)
			}
		}
		return false
	})
	if len(cases) < 20 {
		t.Fatalf("read only %d commands from main.go", len(cases))
	}
	return cases
}

// The completions offer every command and subcommand that exists, and nothing
// else.
func TestCompletionCommandsMatchTheCLI(t *testing.T) {
	offered := map[string]tui.CompletionCommand{}
	for _, c := range tui.CompletionCommands {
		offered[c.Name] = c
		if strings.ContainsAny(c.Description, `'":`) || c.Description == "" {
			t.Errorf("%s: description %q cannot be pasted into the scripts", c.Name, c.Description)
		}
	}
	for _, names := range mainCommands(t) {
		found := 0
		for _, n := range names {
			if _, ok := offered[n]; ok {
				found++
				delete(offered, n)
			}
		}
		want := 1
		if names[0] == "quickstart" {
			want = 0 // only prints that it is gone
		}
		if found != want {
			t.Errorf("the completions offer %d names of the command %v, want %d", found, names, want)
		}
	}
	for n := range offered {
		t.Errorf("the completions offer %q, which is not a command", n)
	}

	aliases := []string{"plugin ls", "plugin add", "plugin upgrade", "plugin uninstall", "plugin rm"}
	for _, c := range tui.CompletionCommands {
		sets, ok := completionSubcommands[c.Name]
		if !ok {
			continue
		}
		var want []string
		for sub := range sets {
			if !slices.Contains(aliases, c.Name+" "+sub) {
				want = append(want, sub)
			}
		}
		if c.Name == "plugin" {
			want = append(want, "models") // its arguments belong to the plugin
		}
		got := slices.Clone(c.Subcommands)
		sort.Strings(got)
		sort.Strings(want)
		if !slices.Equal(got, want) {
			t.Errorf("gleann %s: the completions offer %v, the command has %v", c.Name, got, want)
		}
		for _, sub := range c.SubTakesIndex {
			if !slices.Contains(c.Subcommands, sub) {
				t.Errorf("gleann %s: %q takes an index but is not a subcommand", c.Name, sub)
			}
		}
	}
}

func TestCompletionScriptsHaveCommandsAndFlags(t *testing.T) {
	for shell, script := range map[string]string{
		"bash": tui.BashCompletion(), "zsh": tui.ZshCompletion(), "fish": tui.FishCompletion(),
	} {
		for _, c := range tui.CompletionCommands {
			if !strings.Contains(script, c.Name) {
				t.Errorf("%s: no command %q", shell, c.Name)
			}
		}
		flag := func(name string) string {
			if shell == "fish" {
				return " " + name
			}
			return "--" + name
		}
		for _, name := range []string{"hybrid-alpha", "max-minutes", "follow-symlink", "one-per-file"} {
			if !strings.Contains(script, flag(name)) {
				t.Errorf("%s: no flag --%s", shell, name)
			}
		}
		for _, gone := range []string{"extensions", "anthropic-api-key", "unset"} {
			if strings.Contains(script, flag(gone)+" ") {
				t.Errorf("%s: offers --%s, which no command has", shell, gone)
			}
		}
	}
}

// The bash script is run: words in, suggestions out.
func TestBashCompletionSuggestions(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("bash not available")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "gleann.bash")
	if err := os.WriteFile(script, []byte(tui.BashCompletion()), 0o644); err != nil {
		t.Fatal(err)
	}
	indexes := filepath.Join(dir, "idx")
	if err := os.MkdirAll(filepath.Join(indexes, "demo-index"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		line       string // the last word is the one being completed
		want, deny []string
	}{
		{"gleann ", []string{"plugin", "update", "def", "doc", "token", "models", "agents", "tokens", "multimodal", "uninstall"}, []string{"build", "watch"}},
		{"gleann to", []string{"token", "tokens"}, []string{"plugin"}},
		{"gleann index ", []string{"build", "sync", "repair"}, []string{"demo-index"}},
		{"gleann index sync ", []string{"demo-index"}, []string{"idx"}},
		{"gleann index build x --max", []string{"--max-minutes"}, []string{"--metric"}},
		{"gleann search ", []string{"demo-index"}, nil},
		{"gleann search demo-index --hy", []string{"--hybrid", "--hybrid-alpha"}, []string{"--json"}},
		{"gleann def X --index ", []string{"demo-index"}, nil},
		{"gleann memory search --", []string{"--json", "--help"}, []string{"--hybrid"}},
		{"gleann plugin ", []string{"list", "install", "update"}, nil},
	} {
		words := strings.Split(tc.line, " ")
		cmd := exec.Command(bash, append([]string{"--norc", "--noprofile", "-c",
			`source "$1"; shift; COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); _gleann; printf '%s\n' "${COMPREPLY[@]}"`, "bash", script}, words...)...)
		cmd.Env = append(os.Environ(), "GLEANN_INDEX_DIR="+indexes)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", tc.line, err, out)
		}
		got := strings.Fields(string(out))
		for _, w := range tc.want {
			if !slices.Contains(got, w) {
				t.Errorf("%q: no %q in %v", tc.line, w, got)
			}
		}
		for _, d := range tc.deny {
			if slices.Contains(got, d) {
				t.Errorf("%q: offers %q", tc.line, d)
			}
		}
	}
}
