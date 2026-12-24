package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

const gleannRepoOwner, gleannRepoName = "tevfik", "gleann"

// Network seams, replaced by tests: the GitHub release lookup and the plugin
// catalog, check, update and install calls. gleannUpdateTarget is the file
// `gleann update` replaces.
var (
	fetchLatestRelease = gleann.FetchLatestRelease
	pluginCatalog      = gleann.FetchPluginCatalog
	checkPluginUpdate  = gleann.CheckPluginUpdate
	updatePlugin       = gleann.UpdatePlugin
	installPlugin      = gleann.InstallPlugin
	gleannUpdateTarget = updateTarget
)

// cmdUpdate implements `gleann update [--check] [--force]`: it replaces the
// running gleann with the latest GitHub release of the same build variant.
func cmdUpdate(args []string) {
	rejectUnknownFlags("update", args, updateFlags)
	check, force := false, false
	for _, a := range args {
		switch {
		case a == "--check":
			check = true
		case strings.HasPrefix(a, "--check="):
			check = parseBoolFlag(strings.TrimPrefix(a, "--check="))
		case a == "--force":
			force = true
		case strings.HasPrefix(a, "--force="):
			force = parseBoolFlag(strings.TrimPrefix(a, "--force="))
		case a == "-h" || a == "--help" || a == "help":
			fmt.Println(`usage: gleann update [--check] [--force]

  gleann update           download the latest release and replace this binary
  gleann update --check   only report whether a newer release exists
  gleann update --force   reinstall even when already up to date (or a dev build)

The download is checked against the checksum of the release and started once
before it replaces this binary. A release without a checksum for the file is
refused; GLEANN_SKIP_CHECKSUM=1 accepts it.

Installed plugins are updated with: gleann plugin update`)
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown flag %q\n", a)
			exitFunc(2)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	rel, err := fetchLatestRelease(ctx, gleannRepoOwner, gleannRepoName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot check for updates: %v\n", err)
		exitFunc(1)
	}
	newer, comparable := gleann.IsNewer(version, rel.Tag)
	fmt.Printf("installed %s, latest %s\n", version, rel.Tag)
	switch {
	case !comparable && (check || !force):
		fmt.Println("This is a development build; use --force to replace it with the release.")
		return
	case comparable && !newer && (check || !force):
		fmt.Println("gleann is up to date.")
		return
	}

	dest, variant, err := gleannUpdateTarget()
	if check {
		if err == nil {
			_, err = selectGleannAsset(rel, variant)
		}
		if err != nil {
			fmt.Printf("A newer release is available, but it cannot be installed here: %v\n", err)
			return
		}
		fmt.Println("A newer release is available: run `gleann update`.")
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot update: %v\n", err)
		exitFunc(1)
	}
	idx, err := selectGleannAsset(rel, variant)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot update: %v\n", err)
		exitFunc(1)
	}
	fmt.Printf("Downloading %s...\n", rel.Assets[idx].Name)
	newPath, verified, err := gleann.DownloadReleaseBinary(ctx, rel, idx, variant, dest)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update failed: %v\n", err)
		exitFunc(1)
	}
	if err := checkNewGleann(ctx, newPath, rel.Tag); err != nil {
		_ = os.Remove(newPath)
		fmt.Fprintf(os.Stderr, "update failed: %v\n%s was not changed.\n", err, dest)
		exitFunc(1)
	}
	if err := gleann.ReplaceBinary(dest, newPath); err != nil {
		_ = os.Remove(newPath)
		fmt.Fprintf(os.Stderr, "update failed: %v\n", err)
		exitFunc(1)
	}
	if verified {
		fmt.Println("Checksum verified.")
	} else {
		fmt.Println("Warning: installed without a checksum (GLEANN_SKIP_CHECKSUM=1).")
	}
	fmt.Printf("Updated %s to %s.\n", dest, rel.Tag)
	fmt.Println("Restart running `gleann serve` / MCP processes to use the new version.")
}

// selectGleannAsset returns the index of the release file for this system.
func selectGleannAsset(rel *gleann.Release, variant string) (int, error) {
	names := make([]string, len(rel.Assets))
	for i, a := range rel.Assets {
		names[i] = a.Name
	}
	return gleann.SelectGleannAsset(names, variant, rel.Tag, runtime.GOOS, runtime.GOARCH)
}

// checkNewGleann starts the downloaded binary once and compares its version
// with the release, so that a file that does not run here never replaces the
// installed one.
func checkNewGleann(ctx context.Context, path, tag string) error {
	out, err := gleann.RunBinaryVersion(ctx, path, "version")
	if err != nil {
		return fmt.Errorf("the downloaded binary does not run on this system: %w", err)
	}
	got, okGot := gleann.ParseVersion(out)
	want, okWant := gleann.ParseVersion(tag)
	if !okGot || okWant && got != want {
		return fmt.Errorf("the downloaded binary reports %q instead of %s", out, tag)
	}
	return nil
}

// updateTarget returns the file to replace and the release variant to fetch.
// In-process EIF builds update to "gleann-eif" so self-update never silently
// downgrades them to the pure-Go binary.
func updateTarget() (dest, variant string, err error) {
	if l := os.Getenv("GLEANN_LAUNCHER"); l != "" {
		return l, "", fmt.Errorf("gleann-full launcher is no longer published in releases; reinstall with scripts/install.sh (use GLEANN_VARIANT=bitllm for in-process models)")
	}
	self, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	if strings.Contains(filepath.Base(self), "gleann-full-bin") {
		return "", "", fmt.Errorf("running from an extracted runtime without its launcher; reinstall with scripts/install.sh")
	}
	if gleann.IsEIFSupported() {
		return self, "gleann-eif", nil
	}
	return self, "gleann", nil
}

// updateReleasePlugins updates (or with check, reports on) every installed
// binary plugin of the catalog that matches names (all when empty). It returns
// the plugin names it took care of and those it failed on.
func updateReleasePlugins(names []string, check, force bool) (handled, failed map[string]bool) {
	handled, failed = map[string]bool{}, map[string]bool{}
	catalog := pluginCatalog()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	for _, meta := range catalog {
		if len(names) > 0 {
			match := false
			for _, n := range names {
				if m, ok := catalogPluginFor(n, []gleann.PluginMeta{meta}); ok && m.Name == meta.Name {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		if check {
			res, _, err := checkPluginUpdate(ctx, meta)
			if err != nil {
				if !strings.Contains(err.Error(), "not installed") {
					fmt.Printf("[check]  %s: %v\n", meta.Name, err)
					failed[meta.Name] = true
				}
				continue
			}
			handled[meta.Name] = true
			if res.Newer {
				fmt.Printf("[check]  %s: %s → %s available\n", meta.Name, orUnknown(res.Installed), res.Latest)
			} else {
				fmt.Printf("[check]  %s: up to date (%s)\n", meta.Name, res.Installed)
			}
			continue
		}
		progress := make(chan string, 16)
		done := make(chan struct{})
		go func() {
			for line := range progress {
				fmt.Println("[update]", line)
			}
			close(done)
		}()
		res, err := updatePlugin(ctx, meta, force, progress)
		close(progress)
		<-done
		if err != nil {
			if !strings.Contains(err.Error(), "not installed") {
				fmt.Fprintf(os.Stderr, "[update] %s failed: %v\n", meta.Name, err)
				failed[meta.Name] = true
			}
			continue
		}
		handled[meta.Name] = true
		if res.Newer || force {
			fmt.Printf("[update] %s updated to %s. Restart gleann (or the plugin) to use it.\n", meta.Name, res.Latest)
		}
	}
	return handled, failed
}

func orUnknown(v string) string {
	if v == "" {
		return "unknown version"
	}
	return v
}
