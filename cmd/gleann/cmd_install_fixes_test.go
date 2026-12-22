package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func iWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func iJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(fReadFile(t, path)), &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

// iGet walks nested objects; nil when a step is missing.
func iGet(m map[string]any, keys ...string) any {
	var v any = m
	for _, k := range keys {
		o, _ := v.(map[string]any)
		v = o[k]
	}
	return v
}

func TestInstallAcceptsNullJSON(t *testing.T) {
	for name, patch := range map[string]func(string) error{
		"gemini":         patchGeminiSettings,
		"opencode":       patchOpenCodeJSON,
		"opencodeRemote": func(p string) error { return patchOpenCodeRemoteMCPServer(p, "gleann", "http://h/mcp", true) },
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "c.json")
			iWrite(t, p, "null\n")
			if err := patch(p); err != nil {
				t.Fatal(err)
			}
			mustContain(t, name, fReadFile(t, p), "gleann")
		})
	}
}

func TestOpenCodeMigratesCleanFlatEntry(t *testing.T) {
	const bin = "gleann" // a name on PATH is never stale, so nothing but the move needs an edit
	const flat = `{"type":"local","environment":{"K":"v"},"timeout":5,"command":["gleann","mcp","--clean-names"]}`
	for name, in := range map[string]string{
		"alone":                `{"theme":"x","mcp":{"gleann":` + flat + `}}`,
		"beside V2 servers":    `{"theme":"x","mcp":{"gleann":` + flat + `,"servers":{"other":{"type":"local"}}}}`,
		"switched off by user": `{"theme":"x","mcp":{"gleann":{"enabled":false,` + flat[1:] + `}}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "opencode.json")
			iWrite(t, p, in)
			// The global config sets no codemode, so nothing else needs an edit.
			if err := patchOpenCodeMCPServer(p, "gleann", bin, nil, false); err != nil {
				t.Fatal(err)
			}
			m := iJSON(t, p)
			if iGet(m, "mcp", "gleann") != nil {
				t.Error("flat entry still there")
			}
			if iGet(m, "mcp", "servers", "gleann", "environment", "K") != "v" || iGet(m, "mcp", "servers", "gleann", "timeout") != 5.0 || m["theme"] != "x" {
				t.Errorf("user keys lost: %v", m)
			}
			if strings.Contains(in, `"other"`) && iGet(m, "mcp", "servers", "other") == nil {
				t.Error("other server lost")
			}
			if off := iGet(m, "mcp", "servers", "gleann", "disabled") == true; off != strings.Contains(in, "enabled") {
				t.Errorf("disabled = %v", off)
			}
		})
	}

	// Headers of a flat remote entry survive a switch to --mcp-url.
	p := filepath.Join(t.TempDir(), "opencode.json")
	iWrite(t, p, `{"mcp":{"gleann":{"type":"remote","url":"http://old","headers":{"Authorization":"Bearer t"}}}}`)
	if err := patchOpenCodeRemoteMCPServer(p, "gleann", "http://new/mcp", false); err != nil {
		t.Fatal(err)
	}
	if m := iJSON(t, p); iGet(m, "mcp", "servers", "gleann", "headers", "Authorization") != "Bearer t" {
		t.Errorf("headers lost: %v", m)
	}
}

func TestEphemeralAndStalePaths(t *testing.T) {
	abs := func(parts ...string) string {
		p, err := filepath.Abs(filepath.Join(append([]string{string(filepath.Separator)}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for p, want := range map[string]bool{
		abs("home", "u", "tmp", "gleann"):                     false,
		abs("home", "u", "x", "tmp-tools", "gleann"):          false,
		abs("tmpfiles", "gleann"):                             false,
		"gleann":                                              false,
		filepath.Join(os.TempDir(), "x", "gleann"):            true,
		abs("home", "u", ".gleann", "runtime", "1", "gleann"): true,
	} {
		if got := isEphemeralPath(p); got != want {
			t.Errorf("isEphemeralPath(%q) = %v, want %v", p, got, want)
		}
	}
	if runtime.GOOS != "windows" && !isEphemeralPath("/tmp/old/gleann") {
		t.Error("/tmp/old/gleann must count as ephemeral")
	}
	if !isStaleBinPath(abs("no-such-dir", "gleann")) {
		t.Error("a missing binary must count as stale")
	}
	if isStaleBinPath("gleann") {
		t.Error("a bare command name is looked up on PATH, never stale")
	}
}

// A working binary whose path merely contains "/tmp" stays registered.
func TestOpenCodeKeepsCustomBinaryPath(t *testing.T) {
	cwd, _ := os.Getwd()
	dir := ""
	for _, base := range []string{cwd, "/dev/shm"} {
		if isEphemeralPath(base) {
			continue
		}
		if d, err := os.MkdirTemp(base, "tmp-tools-"); err == nil {
			dir = d
			break
		}
	}
	if dir == "" {
		t.Skip("no writable directory outside the temporary directories")
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bin := filepath.Join(dir, "gleann")
	iWrite(t, bin, "x")
	cmd, _ := json.Marshal([]string{bin, "mcp", "--clean-names"})
	p := filepath.Join(t.TempDir(), "opencode.json")
	iWrite(t, p, `{"mcp":{"servers":{"gleann":{"type":"local","command":`+string(cmd)+`}}}}`)
	if err := patchOpenCodeMCPServer(p, "gleann", "gleann", nil, true); err != nil {
		t.Fatal(err)
	}
	if got := iGet(iJSON(t, p), "mcp", "servers", "gleann", "command").([]any)[0]; got != bin {
		t.Errorf("command = %v, want %s", got, bin)
	}
}

func TestInstallMergesIntoExistingMCPConfig(t *testing.T) {
	for name, file := range map[string]string{"cursor": ".cursor/mcp.json", "cline": ".cline/mcp.json"} {
		t.Run(name, func(t *testing.T) {
			e := newCLIEnv(t)
			proj := t.TempDir()
			p := filepath.Join(proj, filepath.FromSlash(file))
			const in = "{\n  \"z\": 12345678901234567890,\n  \"mcpServers\": {\n    \"other\": {\n      \"command\": \"a > b\"\n    }\n  }\n}\n"
			iWrite(t, p, in)
			r := e.run("install", name, "--dir", proj)
			wantExit(t, r, 0)
			m := iJSON(t, p)
			if iGet(m, "mcpServers", "gleann", "command") != "gleann" || iGet(m, "mcpServers", "other", "command") != "a > b" {
				t.Errorf("not merged: %v", m)
			}
			mustContain(t, "unknown key", fReadFile(t, p), "12345678901234567890")
			merged := fReadFile(t, p)
			wantExit(t, e.run("install", name, "--dir", proj), 0)
			if fReadFile(t, p) != merged {
				t.Error("second install changed the file")
			}
			// Uninstall gives the user's file back.
			wantExit(t, e.run("install", "uninstall", name, "--dir", proj), 0)
			if got := fReadFile(t, p); got != in {
				t.Errorf("after uninstall:\n%s\nwant:\n%s", got, in)
			}
			// A customised gleann entry is the user's.
			iWrite(t, p, `{"mcpServers":{"gleann":{"command":"/opt/g"}}}`)
			wantExit(t, e.run("install", name, "--dir", proj), 0)
			if iGet(iJSON(t, p), "mcpServers", "gleann", "command") != "/opt/g" {
				t.Error("existing gleann entry replaced")
			}
		})
	}
}

func TestInstallLeavesUnreadableConfigAlone(t *testing.T) {
	for name, tc := range map[string]struct{ file, content string }{
		"cursor": {".cursor/mcp.json", "{ // comment\n  \"mcpServers\": {} }"},
		"cline":  {".cline/mcp.json", `{"mcpServers": ["x"]}`},
		"codex":  {".codex/hooks.json", `{"hooks": `},
		"gemini": {".gemini/settings.json", `{"hooks": "x"}`},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCLIEnv(t)
			proj := t.TempDir()
			p := filepath.Join(proj, filepath.FromSlash(tc.file))
			iWrite(t, p, tc.content)
			r := e.run("install", name, "--dir", proj)
			wantExit(t, r, 1)
			mustContain(t, "error", r.Err, "left unchanged")
			mustNotContain(t, "output", r.Out, "Done")
			if fReadFile(t, p) != tc.content {
				t.Error("file was rewritten")
			}
		})
	}
}

func TestInstallSkipsSymlinkedOwnedFiles(t *testing.T) {
	for name, file := range map[string]string{
		"cursor":   ".cursor/rules/gleann.mdc",
		"windsurf": ".windsurf/rules/gleann.md",
		"kiro":     ".kiro/rules/gleann.md",
		"claw":     ".openclaw/skills/gleann/SKILL.md",
		"copilot":  ".copilot/skills/gleann/SKILL.md",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir() // project and home at once
			t.Setenv("GLEANN_INDEX", "x")
			real := filepath.Join(root, "real.md")
			iWrite(t, real, "mine\n")
			link := filepath.Join(root, filepath.FromSlash(file))
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			p := platformByName(name)
			if err := p.Install(root, root); err != nil {
				t.Fatal(err)
			}
			if err := p.Uninstall(root, root); err != nil {
				t.Fatal(err)
			}
			if fReadFile(t, real) != "mine\n" {
				t.Error("symlink target overwritten")
			}
			if sym, _, _ := isSymlink(link); !sym {
				t.Error("symlink removed")
			}
			iWrite(t, real, "") // the skill writers keep a user's text even then
			followSymlinkFlag = true
			defer func() { followSymlinkFlag = false }()
			if err := p.Install(root, root); err != nil {
				t.Fatal(err)
			}
			mustContain(t, "followed", fReadFile(t, real), "gleann")
		})
	}
}

func TestInstallCopilotProjectStaysOutOfHome(t *testing.T) {
	e := newCLIEnv(t)
	personal := filepath.Join(e.Home, ".copilot", "skills", "gleann", "SKILL.md")
	iWrite(t, personal, "personal")
	proj := t.TempDir()
	r := e.run("install", "copilot", "--dir", proj)
	wantExit(t, r, 0)
	skill := filepath.Join(proj, ".github", "skills", "gleann", "SKILL.md")
	if s := fReadFile(t, skill); !strings.HasPrefix(s, "---\nname: gleann\ndescription: ") {
		t.Errorf("project skill without frontmatter:\n%.80s", s)
	}
	wantExit(t, e.run("install", "uninstall", "copilot", "--dir", proj), 0)
	if _, err := os.Stat(skill); !os.IsNotExist(err) {
		t.Errorf("project skill not removed: %v", err)
	}
	if fReadFile(t, personal) != "personal" {
		t.Error("project install or uninstall touched the home directory")
	}
}

func TestPlatformDescriptionsMatchFilesWritten(t *testing.T) {
	if d := platformByName("cline").Description; strings.Contains(d, ".clinerules") {
		t.Errorf("cline writes no .clinerules, described as %q", d)
	}
	for _, name := range []string{"zed", "neovim"} {
		if d := platformByName(name).Description; strings.Contains(d, "MCP") || !strings.Contains(d, "AGENTS.md") {
			t.Errorf("%s only writes AGENTS.md, described as %q", name, d)
		}
	}
}

func TestResolveIndexNamePicksClosestIndex(t *testing.T) {
	ws := t.TempDir()
	idxDir := t.TempDir()
	t.Setenv("GLEANN_INDEX_DIR", idxDir)
	t.Setenv("GLEANN_INDEX", "")
	mk := func(parts ...string) string {
		d := filepath.Join(append([]string{ws}, parts...)...)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for name, src := range map[string]string{
		"a-wide":  mk("mono"),
		"b-proj":  mk("mono", "proj"),
		"c-deep":  mk("other", "x", "y"),
		"d-child": mk("other", "z"),
	} {
		iWriteIndex(t, idxDir, name, src)
	}
	for dir, want := range map[string]string{
		mk("mono", "proj", "sub"): "b-proj",
		mk("mono", "elsewhere"):   "a-wide",
		mk("other"):               "d-child",
		mk("mono", "..dots"):      "a-wide",
	} {
		if got := resolveIndexNameForDir(dir, ""); got != want {
			t.Errorf("resolveIndexNameForDir(%s) = %q, want %q", dir, got, want)
		}
	}
}

func TestUninstallKeepsSharedAgentsSection(t *testing.T) {
	e := newCLIEnv(t)
	for _, other := range []string{"codex", "cline", "jetbrains", "opencode"} {
		t.Run(other, func(t *testing.T) {
			proj := t.TempDir()
			agents := filepath.Join(proj, "AGENTS.md")
			iWrite(t, agents, "# Mine\n")
			wantExit(t, e.run("install", other, "--no-index", "--dir", proj), 0)
			wantExit(t, e.run("install", "aider", "--dir", proj), 0)
			r := e.run("install", "uninstall", "aider", "--dir", proj)
			wantExit(t, r, 0)
			mustContain(t, "kept", r.Out, other+" still uses it")
			mustContain(t, "AGENTS.md", fReadFile(t, agents), agentsSectionStart)
			// The last user takes the section with it.
			r = e.run("install", "uninstall", other, "--dir", proj)
			wantExit(t, r, 0)
			mustContain(t, "note", r.Out, "AGENTS.md is shared")
			if s := fReadFile(t, agents); s != "# Mine\n" {
				t.Errorf("AGENTS.md = %q", s)
			}
		})
	}
	proj := t.TempDir()
	wantExit(t, e.run("install", "codex", "--dir", proj), 0)
	wantExit(t, e.run("install", "uninstall", "agents", "--dir", proj), 0)
	if _, err := os.Stat(filepath.Join(proj, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("uninstall agents must always remove the section: %v", err)
	}
}

// Both CLIs document event -> matcher groups -> "hooks" list.
func TestSessionHooksFormatMigrationAndUninstall(t *testing.T) {
	const oldCodex = `{"command":"if [ -f GRAPH_REPORT.md ]; then echo '[gleann] GRAPH_REPORT.md exists. Check god nodes before exploring files.' >&2; fi","matcher":"Bash"}`
	const mine = `{"hooks":[{"type":"command","command":"gleann-lint"}]}`
	for name, tc := range map[string]struct{ file, legacy string }{
		"codex":  {".codex/hooks.json", `{"description":"d","hooks":{"PreToolUse":[` + oldCodex + `,` + mine + `]}}`},
		"gemini": {".gemini/settings.json", `{"description":"d","hooks":{"gleann":{"event":"BeforeTool","command":"x"},"PreToolUse":[` + mine + `]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCLIEnv(t)
			proj := t.TempDir()
			p := filepath.Join(proj, filepath.FromSlash(tc.file))
			iWrite(t, p, tc.legacy)
			wantExit(t, e.run("install", name, "--dir", proj), 0)
			m := iJSON(t, p)
			start, _ := iGet(m, "hooks", "SessionStart").([]any)
			if len(start) != 1 {
				t.Fatalf("SessionStart = %v", start)
			}
			inner, _ := start[0].(map[string]any)["hooks"].([]any)
			h, _ := inner[0].(map[string]any)
			if cmd, _ := h["command"].(string); h["type"] != "command" || !strings.Contains(cmd, gleannHookMarker) {
				t.Errorf("handler = %v", h)
			}
			mustNotContain(t, "legacy", fReadFile(t, p), "god nodes", `"gleann":`)
			first := fReadFile(t, p)
			wantExit(t, e.run("install", name, "--dir", proj), 0)
			if fReadFile(t, p) != first {
				t.Error("second install changed the file")
			}
			wantExit(t, e.run("install", "uninstall", name, "--dir", proj), 0)
			var want map[string]any
			_ = json.Unmarshal([]byte(`{"description":"d","hooks":{"PreToolUse":[`+mine+`]}}`), &want)
			got, _ := json.Marshal(iJSON(t, p))
			if w, _ := json.Marshal(want); string(got) != string(w) {
				t.Errorf("after uninstall %s, want %s", got, w)
			}

			// Uninstall also removes the old format without an install first,
			// and a file that held only gleann's hook.
			iWrite(t, p, tc.legacy)
			wantExit(t, e.run("install", "uninstall", name, "--dir", proj), 0)
			mustNotContain(t, "old format", fReadFile(t, p), "god nodes", `"gleann":`)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			wantExit(t, e.run("install", name, "--dir", proj), 0)
			wantExit(t, e.run("install", "uninstall", name, "--dir", proj), 0)
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("file with only gleann's hook not removed: %v", err)
			}
		})
	}
}

func TestSessionHookOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell needed")
	}
	dir := t.TempDir()
	run := func(cmd string) string {
		c := exec.Command("sh", "-c", cmd)
		c.Dir = dir
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gem := geminiHookCommand("linux")
	cod := codexSessionHook()["command"].(string)
	if g, c := run(gem), run(cod); g != "{}" || c != "" {
		t.Errorf("without a report: gemini %q, codex %q", g, c)
	}
	iWrite(t, filepath.Join(dir, "GRAPH_REPORT.md"), "r")
	var m map[string]any
	if err := json.Unmarshal([]byte(run(gem)), &m); err != nil || iGet(m, "hookSpecificOutput", "additionalContext") != reportHintText {
		t.Errorf("gemini output: %v %v", err, m)
	}
	if run(cod) != reportHintText {
		t.Error("codex output")
	}
}

// iWriteIndex writes the metadata that makes src's index discoverable.
func iWriteIndex(t *testing.T, idxDir, name, src string) {
	t.Helper()
	b, err := json.Marshal(gleann.IndexMeta{Name: name, SourceDir: src})
	if err != nil {
		t.Fatal(err)
	}
	iWrite(t, filepath.Join(idxDir, name, name+".meta.json"), string(b))
}

// Copilot and OpenClaw load a skill only with name and description. Install
// updates a file any gleann version wrote and leaves an edited one alone.
func TestInstallSkillFrontmatterAndUpdate(t *testing.T) {
	t.Setenv("GLEANN_INDEX", "px4")
	// Copied from a v1.29.2 install without an index.
	released := strings.ReplaceAll(fReadFile(t, filepath.Join("testdata", "skill_v1.29.2.md")), "\r\n", "\n")
	for name, dir := range map[string]string{"copilot": ".copilot", "claw": ".openclaw"} {
		t.Run(name, func(t *testing.T) {
			home, proj := t.TempDir(), t.TempDir()
			p := filepath.Join(home, dir, "skills", "gleann", "SKILL.md")
			install := func() string {
				t.Helper()
				if err := platformByName(name).Install(proj, home); err != nil {
					t.Fatal(err)
				}
				return fReadFile(t, p)
			}
			current := install()
			lines := strings.SplitN(current, "\n", 5)
			desc := strings.TrimPrefix(lines[2], "description: ")
			if lines[0] != "---" || lines[1] != "name: gleann" || desc == lines[2] || desc == "" || len(desc) >= 160 || lines[3] != "---" {
				t.Fatalf("frontmatter = %q", lines[:4])
			}
			if install() != current {
				t.Error("second install changed the file")
			}
			// What releases without frontmatter wrote, for any index name.
			for _, idx := range []string{"<name>", "gleann", "other-index"} {
				iWrite(t, p, strings.ReplaceAll(released, "<name>", idx))
				if install() != current {
					t.Errorf("old file (index %q) not updated", idx)
				}
			}
			for what, edited := range map[string]string{
				"current": strings.Replace(current, "## When to use", "My rule.\n\n## When to use", 1),
				"old":     released + "My rule.\n",
				"after":   current + "My rule.\n",
				"foreign": "# Mine\n",
			} {
				iWrite(t, p, edited)
				if install() != edited {
					t.Errorf("%s: a file changed by the user was overwritten", what)
				}
			}
		})
	}
}

func TestOpenCodeEntryWithoutCommandGetsOne(t *testing.T) {
	for _, entry := range []string{`{"type":"local","timeout":5}`, `{"type":"local","timeout":5,"command":[]}`} {
		p := filepath.Join(t.TempDir(), "opencode.json")
		iWrite(t, p, `{"mcp":{"servers":{"gleann":`+entry+`}}}`)
		if err := patchOpenCodeMCPServer(p, "gleann", "gleann", nil, true); err != nil {
			t.Fatal(err)
		}
		m := iJSON(t, p)
		cmd, _ := json.Marshal(iGet(m, "mcp", "servers", "gleann", "command"))
		if string(cmd) != `["gleann","mcp","--clean-names"]` || iGet(m, "mcp", "servers", "gleann", "timeout") != 5.0 {
			t.Errorf("%s: %v", entry, m)
		}
	}
}
