package doccheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// The release workflow only runs for a tag, so a mistake in it shows up when
// it is too late. These tests keep the rules that can be read from the file.

func readWorkflow(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

var workflowJob = regexp.MustCompile(`(?m)^  ([a-z][a-z0-9-]*):\n`)

// workflowJobs returns the text of every job by name.
func workflowJobs(t *testing.T, text string) map[string]string {
	t.Helper()
	_, text, ok := strings.Cut(text, "\njobs:\n")
	if !ok {
		t.Fatal("no jobs in the workflow")
	}
	jobs := map[string]string{}
	at := workflowJob.FindAllStringSubmatchIndex(text, -1)
	for i, m := range at {
		end := len(text)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		jobs[text[m[2]:m[3]]] = text[m[0]:end]
	}
	return jobs
}

var workflowNeeds = regexp.MustCompile(`(?m)^    needs: \[?([^\]\n]*)\]?$`)

// needsMacOS reports whether job, or a job it waits for, runs on macOS.
func needsMacOS(jobs map[string]string, job string) bool {
	if strings.Contains(jobs[job], "macos-") {
		return true
	}
	if m := workflowNeeds.FindStringSubmatch(jobs[job]); m != nil {
		for _, n := range strings.Split(m[1], ",") {
			if needsMacOS(jobs, strings.TrimSpace(n)) {
				return true
			}
		}
	}
	return false
}

// macOS runners can be missing for hours: publishing must not wait for one,
// and the macOS files must be started before they are added to the release.
func TestReleaseDoesNotWaitForMacOS(t *testing.T) {
	jobs := workflowJobs(t, readWorkflow(t, "release.yml"))
	for _, name := range []string{"publish-release", "verify-go-install", "release-kuzu-memory-export", "release-eif"} {
		if jobs[name] == "" {
			t.Fatalf("release.yml has no job %s", name)
		}
		if needsMacOS(jobs, name) {
			t.Errorf("%s waits for a macOS runner", name)
		}
	}
	if !needsMacOS(jobs, "publish-macos") || !strings.Contains(jobs["publish-macos"], "gh release upload") {
		t.Error("publish-macos must add the files release-macos built")
	}
	for _, run := range []string{"pure/gleann version", `"build/${NAME}" version`, "kuzu-memory-export\" -h"} {
		if !strings.Contains(jobs["release-macos"], run) {
			t.Errorf("release-macos does not run %s", run)
		}
	}
}

func TestReleaseChecksTagAndFiles(t *testing.T) {
	text := readWorkflow(t, "release.yml")
	jobs := workflowJobs(t, text)
	for job, want := range map[string]string{
		"check-tag":       `scripts/check-release-tag.sh "$GITHUB_REF_NAME"`,
		"publish-release": "scripts/release-checksums.sh core",
		"publish-macos":   "scripts/release-checksums.sh full",
		"test":            "needs: check-tag",
	} {
		if !strings.Contains(jobs[job], want) {
			t.Errorf("job %s lacks %q", job, want)
		}
	}
	if strings.Contains(text, "retention-days: 1\n") {
		t.Error("artifacts kept for one day are gone when a failed release job is re-run later")
	}
	if n, off := strings.Count(text, "actions/setup-go@"), strings.Count(text, "cache: false"); n != off {
		t.Errorf("%d setup-go steps, %d with cache: false: release builds must not use the CI build cache", n, off)
	}
}

var (
	workflowUses = regexp.MustCompile(`(?m)^\s*(?:- )?uses: *(\S+)`)
	pinnedAction = regexp.MustCompile(`@[0-9a-f]{40}$`)
)

// Actions from outside GitHub are pinned to a commit: a tag can be moved.
func TestThirdPartyActionsArePinned(t *testing.T) {
	for _, name := range []string{"ci.yml", "release.yml"} {
		text := readWorkflow(t, name)
		for _, m := range workflowUses.FindAllStringSubmatch(text, -1) {
			if !strings.HasPrefix(m[1], "actions/") && !strings.HasPrefix(m[1], "./") && !pinnedAction.MatchString(m[1]) {
				t.Errorf("%s: %s is not pinned to a commit", name, m[1])
			}
		}
		if regexp.MustCompile(`go install \S+@latest`).MatchString(text) {
			t.Errorf("%s installs a tool at @latest", name)
		}
	}
}

// A tag name is chosen by whoever pushes it: inside a script it must come from
// the environment, not be pasted into the shell text.
func TestReleaseScriptsDoNotPasteTheTag(t *testing.T) {
	pasted := regexp.MustCompile(`\$\{\{ *(github\.(ref_name|ref|head_ref)|steps\.version\.[a-z.]+) *\}\}`)
	inRun, indent := false, 0
	for i, line := range strings.Split(readWorkflow(t, "release.yml"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		at := len(line) - len(strings.TrimLeft(line, " "))
		if inRun && at <= indent {
			inRun = false
		}
		key := strings.TrimPrefix(strings.TrimSpace(line), "- ")
		if strings.HasPrefix(key, "run:") {
			inRun, indent = true, at
		}
		if inRun && pasted.MatchString(line) {
			t.Errorf("release.yml:%d: %s", i+1, strings.TrimSpace(line))
		}
	}
}

func runScript(t *testing.T, dir, script string, args ...string) (string, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("release scripts run on Linux")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	path, err := filepath.Abs(filepath.Join("..", "..", "scripts", script))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, append([]string{path}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// releaseFiles lists the files of a release, from the jobs that make them.
func releaseFiles(t *testing.T, version string) (core, mac []string) {
	t.Helper()
	jobs := workflowJobs(t, readWorkflow(t, "release.yml"))
	suffix := regexp.MustCompile(`(?m)^            suffix: (\S+)$`)
	for job, program := range map[string]string{
		"release-pure": "gleann", "release-eif": "gleann-eif", "release-kuzu-memory-export": "kuzu-memory-export",
	} {
		for _, m := range suffix.FindAllStringSubmatch(jobs[job], -1) {
			ext := ".tar.gz"
			if strings.HasPrefix(m[1], "windows-") {
				ext = ".zip"
			}
			core = append(core, program+"-"+version+"-"+m[1]+ext)
		}
	}
	for _, m := range regexp.MustCompile(`(gleann-eif|kuzu-memory-export)-\$\{VERSION\}-(darwin-[a-z0-9]+)`).FindAllStringSubmatch(jobs["release-macos"], -1) {
		mac = append(mac, m[1]+"-"+version+"-"+m[2]+".tar.gz")
	}
	if strings.Contains(jobs["third-party-notices"], "dist/THIRD_PARTY_NOTICES.txt") {
		core = append(core, "THIRD_PARTY_NOTICES.txt")
	}
	sort.Strings(core)
	return core, mac
}

func TestReleaseFileListMatchesWorkflow(t *testing.T) {
	core, mac := releaseFiles(t, "v9.9.9")
	if len(core) != 11 || len(mac) != 2 {
		t.Fatalf("files read from release.yml: %v and %v", core, mac)
	}
	dir := t.TempDir()
	write := func(names ...string) {
		t.Helper()
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("content of "+n), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(set, wantErr string) {
		t.Helper()
		out, err := runScript(t, "", "release-checksums.sh", set, "v9.9.9", dir)
		sums, _ := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
		if wantErr != "" {
			if err == nil || !strings.Contains(out, wantErr) || sums != nil {
				t.Errorf("%s: err %v, output %q, SHA256SUMS %q; want an error with %q and no sums", set, err, out, sums, wantErr)
			}
			return
		}
		if err != nil {
			t.Fatalf("%s: %v\n%s", set, err, out)
		}
		want := core
		if set == "full" {
			want = append(append([]string{}, core...), mac...)
		}
		if got := strings.Count(string(sums), "\n"); got != len(want) {
			t.Errorf("%s: %d lines in SHA256SUMS, want %d", set, got, len(want))
		}
		for _, n := range want {
			if !strings.Contains(string(sums), "  "+n+"\n") {
				t.Errorf("%s: %s is not in SHA256SUMS", set, n)
			}
		}
	}
	write(core...)
	check("core", "")
	check("full", "missing release file: "+mac[0])
	write(mac...)
	check("full", "")
	check("core", "unexpected release file: "+mac[0])
	if err := os.WriteFile(filepath.Join(dir, core[0]), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	check("full", "empty release file: "+core[0])
}

func TestCheckReleaseTag(t *testing.T) {
	for _, tool := range []string{"git", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not available")
		}
	}
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(changelog string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "CHANGELOG.md"), []byte(changelog), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "CHANGELOG.md")
		git("commit", "-q", "-m", "c")
	}
	git("init", "-q", "-b", "main")
	commit("# Changelog\n\n## [Unreleased]\n\n## [1.0.0]\n\n- First.\n")
	git("tag", "v1.0.0")
	git("tag", "-a", "-m", "annotated", "v1.0.1") // no CHANGELOG section
	git("tag", "nightly")
	commit("# Changelog\n\n## [2.0.0]\n\n- Second.\n\n## [1.0.0]\n\n- First.\n")
	git("tag", "-a", "-m", "annotated", "v2.0.0")
	git("checkout", "-q", "-b", "lane")
	commit("# Changelog\n\n## [3.0.0]\n\n- Third.\n")
	git("tag", "v3.0.0")

	for tag, wantErr := range map[string]string{
		"v1.0.0":  "", // an older commit of main
		"v2.0.0":  "",
		"v1.0.1":  "no section for v1.0.1",
		"v3.0.0":  "is not on main",
		"v4.0.0":  "does not exist",
		"nightly": "is not a version tag",
	} {
		out, err := runScript(t, repo, "check-release-tag.sh", tag, "main")
		if (err != nil) != (wantErr != "") || !strings.Contains(out, wantErr) {
			t.Errorf("%s: err %v, output %q, want %q", tag, err, out, wantErr)
		}
	}
}
