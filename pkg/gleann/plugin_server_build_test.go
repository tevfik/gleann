package gleann

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The files of a gleann-plugin-sound release that has a server build: it is
// published as gleann-sound-server-*, the build with the desktop commands
// under the names it always had.
var soundSplitRelease = []string{
	"checksums.txt",
	"gleann-asr-helper-v1.6.0-linux-amd64.tar.gz",
	"gleann-plugin-sound-onnx-v1.6.0-linux-amd64.tar.gz",
	"gleann-plugin-sound-stub-v1.6.0-darwin-arm64.tar.gz",
	"gleann-plugin-sound-stub-v1.6.0-linux-amd64.tar.gz",
	"gleann-plugin-sound-stub-v1.6.0-windows-amd64.zip",
	"gleann-plugin-sound-v1.6.0-darwin-arm64.tar.gz",
	"gleann-plugin-sound-v1.6.0-linux-amd64.tar.gz",
	"gleann-plugin-sound-v1.6.0-windows-amd64.zip",
	"gleann-plugin-sound-whisper-onnx-v1.6.0-linux-amd64.tar.gz",
	"gleann-sound-server-v1.6.0-darwin-arm64.tar.gz",
	"gleann-sound-server-v1.6.0-linux-amd64.tar.gz",
	"gleann-sound-server-v1.6.0-windows-amd64.zip",
}

func TestSelectPluginAssetTakesTheServerBuild(t *testing.T) {
	const repo = "gleann-plugin-sound"
	for _, c := range []struct {
		goos, goarch string
		keepDesktop  bool
		want, binary string
	}{
		{"linux", "amd64", false, "gleann-sound-server-v1.6.0-linux-amd64.tar.gz", "gleann-sound-server"},
		{"darwin", "arm64", false, "gleann-sound-server-v1.6.0-darwin-arm64.tar.gz", "gleann-sound-server"},
		{"windows", "amd64", false, "gleann-sound-server-v1.6.0-windows-amd64.zip", "gleann-sound-server"},
		{"linux", "amd64", true, "gleann-plugin-sound-whisper-onnx-v1.6.0-linux-amd64.tar.gz", repo},
		{"darwin", "arm64", true, "gleann-plugin-sound-v1.6.0-darwin-arm64.tar.gz", repo},
		{"windows", "amd64", true, "gleann-plugin-sound-v1.6.0-windows-amd64.zip", repo},
	} {
		i, binary, err := selectPluginAsset(soundSplitRelease, repo, c.goos, c.goarch, c.keepDesktop)
		if err != nil || soundSplitRelease[i] != c.want || binary != c.binary {
			t.Errorf("%s/%s keepDesktop=%v: selected %d as %q (%v), want %s as %q", c.goos, c.goarch, c.keepDesktop, i, binary, err, c.want, c.binary)
		}
	}

	// A release from before the server build, and a platform the server
	// build is not published for: what was chosen before.
	var old []string
	for _, n := range soundSplitRelease {
		if !strings.HasPrefix(n, "gleann-sound-server-") {
			old = append(old, n)
		}
	}
	i, binary, err := selectPluginAsset(old, repo, "linux", "amd64", false)
	if err != nil || old[i] != "gleann-plugin-sound-whisper-onnx-v1.6.0-linux-amd64.tar.gz" || binary != repo {
		t.Errorf("release without a server build: selected %d as %q (%v)", i, binary, err)
	}

	// A plugin without a server build is chosen as before.
	i, binary, err = selectPluginAsset(docsReleaseAssets, "gleann-plugin-docs", "linux", "arm64", false)
	if err != nil || docsReleaseAssets[i] != "gleann-plugin-docs-linux-arm64.tar.gz" || binary != "gleann-plugin-docs" {
		t.Errorf("docs: selected %d as %q (%v)", i, binary, err)
	}
}

// soundScript is a plugin binary that names its build in --version, as
// gleann-plugin-sound does since it has two; build "" is a binary from before.
func soundScript(version, build string) string {
	line := "gleann-plugin-sound version v" + version
	if build != "" {
		line += " (" + build + " build)"
	}
	return "#!/bin/sh\ncase \"$1\" in\n  --version) echo '" + line + "';;\nesac\nexit 0\n"
}

func soundRelease(t *testing.T) {
	t.Helper()
	pattern := platformOrSkip(t)
	server := "gleann-sound-server-v9.9.9-" + pattern
	desktop := "gleann-plugin-sound-v9.9.9-" + pattern
	newFakeGitHub(t, &fakeRelease{
		assets: map[string]http.HandlerFunc{
			server + ".tar.gz":  serveBytes(tgzWith(t, server, soundScript("9.9.9", "server"))),
			desktop + ".tar.gz": serveBytes(tgzWith(t, desktop, soundScript("9.9.9", "desktop"))),
		},
		order: []string{desktop + ".tar.gz", server + ".tar.gz"},
	})
}

// A new installation gets the server build.
func TestInstallTakesTheServerBuild(t *testing.T) {
	requireShell(t)
	soundRelease(t)
	dest := filepath.Join(t.TempDir(), "gleann-plugin-sound")
	ch, done := drainProgress()
	defer done()
	if err := downloadBinaryFromGitHub("tevfik", "gleann-plugin-sound", dest, ch); err != nil {
		t.Fatal(err)
	}
	if !reportsServerBuild(context.Background(), dest) {
		got, _ := os.ReadFile(dest)
		t.Errorf("installed:\n%s", got)
	}
}

// An update keeps the build that is installed: a desktop build, and a binary
// from before there were two builds, must not lose dictation to an update.
func TestUpdateKeepsTheInstalledBuild(t *testing.T) {
	requireShell(t)
	const name = "gleann-plugin-sound"
	for _, tc := range []struct {
		installed  string
		wantServer bool
	}{
		{"server", true},
		{"desktop", false},
		{"", false},
	} {
		t.Run("installed "+tc.installed, func(t *testing.T) {
			bin := fakePluginHome(t, name, "1.5.2")
			if err := os.WriteFile(bin, []byte(soundScript("1.5.2", tc.installed)), 0o755); err != nil {
				t.Fatal(err)
			}
			soundRelease(t)
			ch, done := drainProgress()
			defer done()
			res, err := UpdatePlugin(context.Background(), PluginMeta{Name: name, RepoURL: "https://github.com/tevfik/" + name}, false, ch)
			if err != nil || !res.Verified {
				t.Fatalf("update: %+v, %v", res, err)
			}
			if v := installedPluginVersion(bin); v != "v9.9.9" {
				t.Fatalf("installed version = %q", v)
			}
			if got := reportsServerBuild(context.Background(), bin); got != tc.wantServer {
				t.Errorf("server build after the update: %v, want %v", got, tc.wantServer)
			}
		})
	}
}
