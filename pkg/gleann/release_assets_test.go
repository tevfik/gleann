package gleann

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The files of gleann-plugin-docs v1.10.1 in the order of its release: every
// build is there twice, as a bare executable and as an archive.
var docsReleaseAssets = []string{
	"checksums.txt",
	"gleann-plugin-docs-darwin-arm64",
	"gleann-plugin-docs-darwin-arm64.tar.gz",
	"gleann-plugin-docs-linux-amd64",
	"gleann-plugin-docs-linux-amd64.tar.gz",
	"gleann-plugin-docs-linux-arm64",
	"gleann-plugin-docs-linux-arm64.tar.gz",
}

func updateDocs(t *testing.T) (PluginUpdate, error) {
	t.Helper()
	name := "gleann-plugin-docs"
	ch, done := drainProgress()
	defer done()
	return UpdatePlugin(context.Background(), PluginMeta{Name: name, RepoURL: "https://github.com/tevfik/" + name}, false, ch)
}

// `gleann plugin update docs` took the bare executable for a tar.gz and failed
// with "gzip: invalid header".
func TestUpdatePluginFromReleaseWithBareExecutables(t *testing.T) {
	requireShell(t)
	pattern := platformOrSkip(t)
	raw := "gleann-plugin-docs-" + pattern
	script := pluginScript("1.10.1")
	for _, tc := range []struct {
		name   string
		assets func(name string) bool
	}{
		{"archive beside the executable", func(string) bool { return true }},
		{"only the executable", func(n string) bool { return !strings.HasSuffix(n, ".tar.gz") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := fakePluginHome(t, "gleann-plugin-docs", "1.10.0")
			fr := &fakeRelease{assets: map[string]http.HandlerFunc{
				raw:             serveBytes([]byte(script)),
				raw + ".tar.gz": serveBytes(tgzWith(t, raw, script)),
			}}
			for _, n := range docsReleaseAssets {
				if n != "checksums.txt" && tc.assets(n) {
					fr.order = append(fr.order, n)
				}
			}
			newFakeGitHub(t, fr)
			res, err := updateDocs(t)
			if err != nil || !res.Verified {
				t.Fatalf("update: %+v, %v", res, err)
			}
			if v := installedPluginVersion(bin); v != "v1.10.1" {
				t.Fatalf("installed version = %q", v)
			}
		})
	}
}

func TestSelectReleaseAssetDocsRelease(t *testing.T) {
	for _, p := range []struct{ goos, goarch string }{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "arm64"}} {
		want := fmt.Sprintf("gleann-plugin-docs-%s-%s.tar.gz", p.goos, p.goarch)
		i, err := selectReleaseAsset(docsReleaseAssets, "gleann-plugin-docs", p.goos, p.goarch)
		if err != nil || docsReleaseAssets[i] != want {
			t.Errorf("%s/%s selected %d (%v), want %s", p.goos, p.goarch, i, err, want)
		}
	}
}

// The sound release also carries gleann-asr-helper, which is not the plugin.
func TestSelectReleaseAssetIgnoresOtherPrograms(t *testing.T) {
	names := []string{
		"checksums.txt",
		"gleann-asr-helper-v1.5.0-linux-amd64.tar.gz",
		"gleann-plugin-sound-stub-v1.5.0-linux-amd64.tar.gz",
		"gleann-plugin-soundboard-v1.5.0-linux-amd64.tar.gz",
	}
	i, err := selectReleaseAsset(names, "gleann-plugin-sound", "linux", "amd64")
	if err != nil || names[i] != "gleann-plugin-sound-stub-v1.5.0-linux-amd64.tar.gz" {
		t.Errorf("selected %d (%v), want the stub build", i, err)
	}
	if i, err := selectReleaseAsset(names[:2], "gleann-plugin-sound", "linux", "amd64"); err == nil {
		t.Errorf("selected %s as the plugin", names[i])
	}
}

func TestMissingMacOSBuildSaysTryLater(t *testing.T) {
	names := []string{"gleann-eif-v1.30.0-linux-arm64.tar.gz", "gleann-plugin-docs-linux-arm64.tar.gz"}
	_, err := SelectGleannAsset(names, "gleann-eif", "v1.30.0", "darwin", "arm64")
	if err == nil || !strings.Contains(err.Error(), "try again later") {
		t.Errorf("gleann: %v", err)
	}
	_, err = selectReleaseAsset(names, "gleann-plugin-docs", "darwin", "arm64")
	if err == nil || !strings.Contains(err.Error(), "try again later") {
		t.Errorf("plugin: %v", err)
	}
	if _, err = SelectGleannAsset(names, "gleann-eif", "v1.30.0", "linux", "amd64"); err == nil || strings.Contains(err.Error(), "later") {
		t.Errorf("linux: %v", err)
	}
}

// A release whose checksum file does not name the file, or that has none, was
// installed as "not verified".
func TestUnlistedReleaseFileIsRefused(t *testing.T) {
	requireShell(t)
	pattern := platformOrSkip(t)
	asset := "gleann-plugin-docs-" + pattern + ".tar.gz"
	archive := tgzWith(t, "gleann-plugin-docs", pluginScript("1.4.0"))
	other := []byte(strings.Repeat("1", 64) + "  other.tar.gz\n")
	wrong := []byte(strings.Repeat("1", 64) + "  " + asset + "\n")

	setup := func(t *testing.T, sums []byte) string {
		bin := fakePluginHome(t, "gleann-plugin-docs", "1.3.0")
		fr := &fakeRelease{noSums: true, order: []string{asset}, assets: map[string]http.HandlerFunc{asset: serveBytes(archive)}}
		if sums != nil {
			fr.order = append(fr.order, "checksums.txt")
			fr.assets["checksums.txt"] = serveBytes(sums)
		}
		newFakeGitHub(t, fr)
		return bin
	}
	for name, sums := range map[string][]byte{"no checksum file": nil, "file not listed": other} {
		t.Run(name, func(t *testing.T) {
			bin := setup(t, sums)
			_, err := updateDocs(t)
			if err == nil || !strings.Contains(err.Error(), "publishes no SHA-256 checksum for "+asset) || !strings.Contains(err.Error(), "GLEANN_SKIP_CHECKSUM=1") {
				t.Fatalf("update: %v", err)
			}
			if v := installedPluginVersion(bin); v != "v1.3.0" {
				t.Errorf("installed version = %q", v)
			}

			// A fresh install follows the same rule.
			dest := filepath.Join(t.TempDir(), "gleann-plugin-docs")
			ch, done := drainProgress()
			err = downloadBinaryFromGitHub("tevfik", "gleann-plugin-docs", dest, ch)
			done()
			if err == nil || !strings.Contains(err.Error(), "publishes no SHA-256 checksum") {
				t.Errorf("install: %v", err)
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Errorf("the unverified binary was installed: %v", err)
			}

			t.Setenv("GLEANN_SKIP_CHECKSUM", "1")
			res, err := updateDocs(t)
			if err != nil || res.Verified {
				t.Fatalf("with GLEANN_SKIP_CHECKSUM=1: %+v, %v", res, err)
			}
			if v := installedPluginVersion(bin); v != "v1.4.0" {
				t.Errorf("installed version = %q", v)
			}
		})
	}
	t.Run("a wrong checksum is refused", func(t *testing.T) {
		setup(t, wrong)
		for _, skip := range []string{"", "1"} {
			t.Setenv("GLEANN_SKIP_CHECKSUM", skip)
			dest := filepath.Join(t.TempDir(), "gleann-plugin-docs")
			ch, done := drainProgress()
			err := downloadBinaryFromGitHub("tevfik", "gleann-plugin-docs", dest, ch)
			done()
			if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
				t.Errorf("install with GLEANN_SKIP_CHECKSUM=%q: %v", skip, err)
			}
		}
	})
}

func TestUpdatePluginKeepsTheOldBinaryWhenTheNewOneDoesNotRun(t *testing.T) {
	requireShell(t)
	bin := fakePluginHome(t, "gleann-plugin-docs", "1.3.0")
	serveFakeRelease(t, "gleann-plugin-docs", "v1.4.0", "this is no program", true, "")
	_, err := updateDocs(t)
	if err == nil || !strings.Contains(err.Error(), "does not run on this system") {
		t.Fatalf("update: %v", err)
	}
	if v := installedPluginVersion(bin); v != "v1.3.0" {
		t.Errorf("installed version = %q", v)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(bin), ".*.new")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestRunBinaryVersion(t *testing.T) {
	requireShell(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ctx := context.Background()
	if out, err := RunBinaryVersion(ctx, write("ok", "#!/bin/sh\necho \"tool $1\"\n"), "version"); err != nil || out != "tool version" {
		t.Errorf("ok: %q, %v", out, err)
	}
	if _, err := RunBinaryVersion(ctx, write("libc", "#!/bin/sh\necho GLIBC_2.99 not found >&2\nexit 1\n"), "version"); err == nil || !strings.Contains(err.Error(), "GLIBC_2.99") {
		t.Errorf("a failing program: %v", err)
	}
	if _, err := RunBinaryVersion(ctx, write("text", "just some text"), "version"); err == nil {
		t.Error("a text file counted as a program")
	}
}

func TestDoclingModelNeedsAChecksum(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", "")
	model := "granite_docling_bitnet_dense.eifm"
	fr := &fakeRelease{noSums: true, order: []string{model}, assets: map[string]http.HandlerFunc{model: serveBytes([]byte("M"))}}
	newFakeGitHub(t, fr)
	path := filepath.Join(home, ".gleann", "models", "granite-docling", model)
	run := func() string {
		ch := make(chan string, 32)
		stop := drain(ch)
		ensureDoclingModel("o", "gleann-plugin-docs", ch)
		return strings.Join(stop(), "\n")
	}
	if msgs := run(); !strings.Contains(msgs, "publishes no SHA-256 checksum") {
		t.Errorf("messages: %s", msgs)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(left) != 0 {
		t.Errorf("unverified model kept: %v", left)
	}
	fr.mu.Lock()
	fr.noSums = false
	fr.mu.Unlock()
	run()
	if b, err := os.ReadFile(path); err != nil || string(b) != "M" {
		t.Errorf("verified model: %q, %v", b, err)
	}
}
