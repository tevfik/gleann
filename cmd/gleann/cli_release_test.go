package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// releaseVariant is the build `gleann update` looks for from this test binary.
func releaseVariant() string {
	if gleann.IsEIFSupported() {
		return "gleann-eif"
	}
	return "gleann"
}

// releaseForThisSystem is a release that has a build for the test's platform.
func releaseForThisSystem(tag string) *gleann.Release {
	return &gleann.Release{Tag: tag, Assets: []gleann.ReleaseAsset{
		{Name: fmt.Sprintf("%s-%s-%s-%s.tar.gz", releaseVariant(), tag, runtime.GOOS, runtime.GOARCH)},
	}}
}

// serveRelease publishes a gleann release whose archive holds body and points
// the updater at an installed "old" binary. Without sums there is no checksum
// file. It returns the installed file.
func serveRelease(t *testing.T, e *cliEnv, tag, body string, sums bool) string {
	t.Helper()
	rel := releaseForThisSystem(tag)
	archive := d1TarGz(t, releaseVariant(), []byte(body))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/SHA256SUMS" {
			fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(archive), rel.Assets[0].Name)
			return
		}
		_, _ = w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	rel.Assets[0].URL = srv.URL + "/archive"
	if sums {
		rel.Assets = append(rel.Assets, gleann.ReleaseAsset{Name: "SHA256SUMS", URL: srv.URL + "/SHA256SUMS"})
	}
	d1StubRelease(t, rel, nil)
	d1SetVersion(t, "v1.0.0")

	dest := filepath.Join(e.Home, "bin", "gleann")
	d1WriteFile(t, dest, "old")
	orig := gleannUpdateTarget
	t.Cleanup(func() { gleannUpdateTarget = orig })
	gleannUpdateTarget = func() (string, string, error) { return dest, releaseVariant(), nil }
	return dest
}

func skipWithoutReleaseOrShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("needs a shell and a platform with release files")
	}
}

// `gleann update` installed whatever the archive held: a text file became the
// new gleann, with no way back.
func TestCLIUpdateChecksTheNewBinaryBeforeReplacing(t *testing.T) {
	skipWithoutReleaseOrShell(t)
	good := "#!/bin/sh\necho gleann v2.0.0\n"
	for _, tc := range []struct {
		name, body string
		sums       bool
		skip       string
		code       int
		want       string
	}{
		{"no program", "this is only text", true, "", 1, "does not run on this system"},
		{"fails to start", "#!/bin/sh\necho GLIBC_2.99 not found >&2\nexit 1\n", true, "", 1, "GLIBC_2.99 not found"},
		{"another version", "#!/bin/sh\necho gleann v1.0.0\n", true, "", 1, `reports "gleann v1.0.0" instead of v2.0.0`},
		{"no checksum", good, false, "", 1, "publishes no SHA-256 checksum"},
		{"no checksum, accepted", good, false, "1", 0, "installed without a checksum"},
		{"good", good, true, "", 0, "Checksum verified."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newCLIEnv(t)
			dest := serveRelease(t, e, "v2.0.0", tc.body, tc.sums)
			t.Setenv("GLEANN_SKIP_CHECKSUM", tc.skip)
			r := e.run("update")
			wantExit(t, r, tc.code)
			mustContain(t, tc.name, r.combined(), tc.want)
			b, _ := os.ReadFile(dest)
			if want := map[bool]string{true: tc.body, false: "old"}[tc.code == 0]; string(b) != want {
				t.Errorf("installed file holds %q, want %q", b, want)
			}
			if files, _ := os.ReadDir(filepath.Dir(dest)); len(files) != 1 {
				t.Errorf("files left beside the binary: %v", files)
			}
		})
	}
}

// --check only reports, whatever --force says; with it an up-to-date gleann was
// told that a newer release is available.
func TestCLIUpdateCheckWithForce(t *testing.T) {
	skipWithoutReleaseOrShell(t)
	e := newCLIEnv(t)
	dest := serveRelease(t, e, "v2.0.0", "#!/bin/sh\necho gleann v2.0.0\n", true)
	for _, c := range []struct{ version, want string }{
		{"v2.0.0", "gleann is up to date."},
		{"dev", "This is a development build"},
		{"v1.0.0", "A newer release is available: run `gleann update`."},
	} {
		d1SetVersion(t, c.version)
		r := e.run("update", "--check", "--force")
		wantExit(t, r, 0)
		mustContain(t, c.version, r.Out, c.want)
		if c.version != "v1.0.0" {
			mustNotContain(t, c.version, r.Out, "newer release")
		}
	}
	if b, _ := os.ReadFile(dest); string(b) != "old" {
		t.Errorf("--check replaced the binary: %q", b)
	}
}

// The macOS files of a release can arrive after the others.
func TestCLIUpdateCheckWithoutABuildForThisSystem(t *testing.T) {
	skipWithoutReleaseOrShell(t)
	e := newCLIEnv(t)
	serveRelease(t, e, "v2.0.0", "x", true)
	d1StubRelease(t, &gleann.Release{Tag: "v2.0.0", Assets: []gleann.ReleaseAsset{{Name: "gleann-v2.0.0-plan9-arm.tar.gz"}}}, nil)
	r := e.run("update", "--check")
	wantExit(t, r, 0)
	mustContain(t, "check", r.Out, "A newer release is available, but it cannot be installed here", "has no "+releaseVariant()+" build")
	r = e.run("update")
	wantExit(t, r, 1)
}

// ── plugins ────────────────────────────────────────────────────────────────

func TestCLIPluginUpdateGitCheckoutMovesToTheNewestTag(t *testing.T) {
	d1NeedGit(t)
	e := newCLIEnv(t)
	d1StubPlugins(t, &d1PluginStub{})
	repos := filepath.Join(e.Home, ".gleann", "plugins", "_repos")
	if err := os.MkdirAll(repos, 0o755); err != nil {
		t.Fatal(err)
	}
	origin := d1Origin(t, map[string]string{"a.txt": "old"}, "v1.9.0")
	clone := filepath.Join(repos, "gleann-plugin-foo")
	d1Git(t, repos, "clone", "-q", origin, clone)
	commit := func(text string, tags ...string) {
		d1WriteFile(t, filepath.Join(origin, "a.txt"), text)
		d1Git(t, origin, "commit", "-q", "-am", text)
		for _, tag := range tags {
			d1Git(t, origin, "tag", tag)
		}
	}
	commit("new", "v1.10.0", "nightly")
	commit("candidate", "v2.0.0-rc1")

	r := e.run("plugin", "update", "foo") // the short name
	wantExit(t, r, 0)
	mustContain(t, "update", r.Out, "checked out tag v1.10.0", "Done. 1 updated")
	if b, _ := os.ReadFile(filepath.Join(clone, "a.txt")); string(b) != "new" {
		t.Errorf("the checkout holds %q, want the newest release", b)
	}

	// A tag that was moved upstream is no error.
	commit("again")
	d1Git(t, origin, "tag", "-f", "v1.10.0")
	r = e.run("plugin", "update", "gleann-foo")
	wantExit(t, r, 0)
	if b, _ := os.ReadFile(filepath.Join(clone, "a.txt")); string(b) != "again" {
		t.Errorf("the checkout holds %q, want the moved tag", b)
	}

	r = e.run("plugin", "update", "--check", "foo")
	wantExit(t, r, 0)
	mustContain(t, "check", r.Out, "[check]  gleann-plugin-foo: a git checkout")
}

func TestNewestVersionTag(t *testing.T) {
	for want, tags := range map[string][]string{
		"v1.10.0": {"v1.9.0", "v1.10.0", "v1.2.0", "v2.0.0-rc1", "nightly"},
		"2.0.0":   {"1.0.0", "2.0.0"},
		"":        {"nightly", "v2"},
	} {
		if got := newestVersionTag(tags); got != want {
			t.Errorf("newestVersionTag(%v) = %q, want %q", tags, got, want)
		}
	}
}

func TestCLIPluginUpdateExitStatus(t *testing.T) {
	e := newCLIEnv(t)
	notInstalled := errors.New("plugin is not installed as a binary")
	stub := &d1PluginStub{
		catalog:   []gleann.PluginMeta{{Name: "gleann-plugin-docs"}, {Name: "gleann-plugin-sound"}},
		checkErr:  map[string]error{"gleann-plugin-docs": errors.New("no network"), "gleann-plugin-sound": notInstalled},
		updateErr: map[string]error{"gleann-plugin-docs": errors.New("no network"), "gleann-plugin-sound": notInstalled},
	}
	d1StubPlugins(t, stub)

	// A failed lookup was "Done. 0 updated" or "no plugin repos found", and 0.
	r := e.run("plugin", "update")
	wantExit(t, r, 1)
	mustContain(t, "failed lookup", r.Err, "gleann-plugin-docs failed: no network")
	mustNotContain(t, "failed lookup", r.combined(), "no plugin repos", "Done.")
	if err := os.MkdirAll(filepath.Join(e.Home, ".gleann", "plugins", "_repos"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantExit(t, e.run("plugin", "update"), 1)
	wantExit(t, e.run("plugin", "update", "--check"), 1)

	for _, name := range []string{"nosuch", "sound"} {
		r = e.run("plugin", "update", name)
		wantExit(t, r, 1)
		mustContain(t, name, r.Err, fmt.Sprintf("cannot update %q: no installed plugin of that name", name))
		wantExit(t, e.run("plugin", "update", "--check", name), 1)
	}
}

func TestCLIPluginInstallUnknownLeavesNothing(t *testing.T) {
	e := newCLIEnv(t)
	d1StubPlugins(t, &d1PluginStub{})
	r := e.run("plugin", "install", "nosuch")
	wantExit(t, r, 1)
	if _, err := os.Stat(filepath.Join(e.Home, ".gleann", "plugins")); !os.IsNotExist(err) {
		t.Errorf("an unknown plugin left a directory behind: %v", err)
	}
}

func TestCLIPluginListStatus(t *testing.T) {
	e := newCLIEnv(t)
	release := make(chan struct{})
	serve := func(h http.HandlerFunc) string {
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	text := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
	}
	slow := serve(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(20 * time.Second):
		}
	})
	t.Cleanup(func() { close(release) }) // before the server waits for its handlers
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := "http://" + l.Addr().String()
	l.Close()

	var plugins []string
	for _, p := range [][2]string{
		{"a-one", serve(text(200, `{"ready":true}`))},
		{"b-two", serve(text(200, `{"status":"ok","ready":false}`))},
		{"c-slow", slow},
		{"d-refused", refused},
		{"e-broken", serve(text(503, "down"))},
	} {
		plugins = append(plugins, fmt.Sprintf(`{"name":%q,"url":%q}`, p[0], p[1]))
	}
	d1WriteFile(t, filepath.Join(e.Home, ".gleann", "plugins.json"), `{"plugins":[`+strings.Join(plugins, ",")+`]}`)

	r := e.run("plugin", "list")
	wantExit(t, r, 0)
	lines := strings.Split(strings.TrimSpace(r.Out), "\n")
	want := []string{"ready", "loading", "unresponsive", "stopped", "unhealthy"}
	if len(lines) != len(want)+1 {
		t.Fatalf("output:\n%s", r.Out)
	}
	col := strings.Index(lines[0], "STATUS")
	schema := strings.Index(lines[0], "SCHEMA")
	for i, status := range want {
		line := lines[i+1]
		if f := strings.Fields(line); len(f) < 2 || f[1] != status {
			t.Errorf("%q: want status %s", line, status)
		}
		// The header stands above its columns.
		if strings.Index(line, status) != col || strings.Index(line, "schema=") != schema {
			t.Errorf("columns do not line up:\n%s\n%s", lines[0], line)
		}
	}
}
