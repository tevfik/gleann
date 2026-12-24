package gleann

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ReleaseAsset is one downloadable file of a GitHub release.
type ReleaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// Release is the part of a GitHub release the updaters need.
type Release struct {
	Tag    string         `json:"tag_name"`
	Assets []ReleaseAsset `json:"assets"`
}

// FetchLatestRelease returns the latest published release of owner/repo.
func FetchLatestRelease(ctx context.Context, owner, repo string) (*Release, error) {
	var rel Release
	if err := fetchLatestRelease(ctx, owner, repo, &rel); err != nil {
		return nil, fmt.Errorf("latest release of %s/%s: %w", owner, repo, err)
	}
	if rel.Tag == "" {
		return nil, fmt.Errorf("latest release of %s/%s has no tag", owner, repo)
	}
	return &rel, nil
}

var versionRe = regexp.MustCompile(`v?(\d+)\.(\d+)\.(\d+)`)

var pseudoVersionRe = regexp.MustCompile(`^v?\d+\.(0\.0-|\d+\.\d+-([^+]*\.)?0\.)\d{14}-[0-9a-fA-F]+`)

// IsPseudoVersion reports whether s is a Go module pseudo-version
// (e.g. "v0.0.0-20261120000000-abcdef123456" or
// "v1.2.4-0.20261120000000-abcdef123456").
func IsPseudoVersion(s string) bool {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "gleann ")
	return pseudoVersionRe.MatchString(s)
}

// ParseVersion reads the first MAJOR.MINOR.PATCH in s ("v1.8.6",
// "gleann v1.8.6-arm64-ab12"). ok is false for "dev", pseudo-versions,
// builds of a modified tree ("v1.8.6+dirty", as the go command stamps a
// local build) and other strings.
func ParseVersion(s string) (v [3]int, ok bool) {
	if IsPseudoVersion(s) || strings.Contains(s, "+dirty") {
		return v, false
	}
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	for i := 0; i < 3; i++ {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

// IsNewer reports whether latest is a higher version than current.
// comparable is false when either side has no parsable version (a dev build).
func IsNewer(current, latest string) (newer, comparable bool) {
	c, okC := ParseVersion(current)
	l, okL := ParseVersion(latest)
	if !okC || !okL {
		return false, false
	}
	for i := 0; i < 3; i++ {
		if l[i] != c[i] {
			return l[i] > c[i], true
		}
	}
	return false, true
}

// SelectGleannAsset picks "<variant>-<tag>-<os>-<arch>.tar.gz|zip", the naming
// release.yml publishes. Exact matching keeps "gleann" from picking up the
// gleann-full or gleann-eif archives.
func SelectGleannAsset(names []string, variant, tag, goos, goarch string) (int, error) {
	pattern := releasePlatformPattern(goos, goarch)
	if pattern == "" {
		return -1, fmt.Errorf("no published binaries for %s/%s", goos, goarch)
	}
	for _, ext := range []string{".tar.gz", ".zip"} {
		want := fmt.Sprintf("%s-%s-%s%s", variant, tag, pattern, ext)
		for i, n := range names {
			if n == want {
				return i, nil
			}
		}
	}
	return -1, fmt.Errorf("release %s has no %s build for %s%s", tag, variant, pattern, lateBuildHint(goos))
}

// lateBuildHint ends the error for a release without a build for goos. The
// files built on macOS runners are added to a release after the others.
func lateBuildHint(goos string) string {
	if goos == "darwin" {
		return " (macOS builds can be added some hours after a release: try again later)"
	}
	return ""
}

// ReplaceBinary puts newPath at dest. The old file is renamed away first, so a
// running executable (Windows refuses to overwrite one) is replaced too; on
// failure the old file is restored.
func ReplaceBinary(dest, newPath string) error {
	old := dest + ".old"
	_ = os.Remove(old)
	hadOld := true
	if err := os.Rename(dest, old); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("move old binary aside: %w", err)
		}
		hadOld = false
	}
	if err := os.Rename(newPath, dest); err != nil {
		if hadOld {
			_ = os.Rename(old, dest)
		}
		return fmt.Errorf("install new binary: %w", err)
	}
	if hadOld {
		_ = os.Remove(old) // best effort; may fail on Windows while running
	}
	return nil
}

// checksumFor looks for a checksum of asset in the release (a SHA256SUMS /
// checksums.txt file or "<asset>.sha256") and returns it, or "" when the
// release names none for it.
func checksumFor(ctx context.Context, rel *Release, asset string) (string, error) {
	for _, a := range rel.Assets {
		lower := strings.ToLower(a.Name)
		single := a.Name == asset+".sha256"
		if !single && lower != "sha256sums" && lower != "sha256sums.txt" && lower != "checksums.txt" {
			continue
		}
		resp, err := httpGet(ctx, a.URL)
		if err != nil {
			return "", err
		}
		sc := bufio.NewScanner(resp.Body)
		sum := ""
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) == 0 {
				continue
			}
			if single {
				sum = f[0]
				break
			}
			if len(f) >= 2 && strings.TrimPrefix(strings.TrimPrefix(f[1], "*"), "./") == asset {
				sum = f[0]
				break
			}
		}
		resp.Body.Close()
		if sum != "" {
			return strings.ToLower(sum), nil
		}
	}
	return "", nil
}

// skipChecksumEnv, set to 1, accepts a release file without a published
// checksum. scripts/install.sh reads the same variable.
const skipChecksumEnv = "GLEANN_SKIP_CHECKSUM"

// verifyChecksum compares file, the downloaded asset of rel, with the checksum
// the release publishes for it. A release that names none is refused unless
// GLEANN_SKIP_CHECKSUM=1 is set (verified is then false); a checksum that does
// not match is always an error.
func verifyChecksum(ctx context.Context, rel *Release, asset, file string) (verified bool, err error) {
	skip := os.Getenv(skipChecksumEnv) == "1"
	want, err := checksumFor(ctx, rel, asset)
	if err != nil && !skip {
		return false, fmt.Errorf("checksum file: %w", err)
	}
	if want == "" {
		if skip {
			return false, nil
		}
		return false, fmt.Errorf("release %s publishes no SHA-256 checksum for %s, so it is not installed (set %s=1 to install it unverified)", rel.Tag, asset, skipChecksumEnv)
	}
	got, err := fileSHA256(file)
	if err != nil {
		return false, err
	}
	if got != want {
		return false, fmt.Errorf("checksum mismatch for %s: got %s, want %s", asset, got, want)
	}
	return true, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// DownloadReleaseBinary downloads the asset at index idx of rel, verifies its
// checksum (see verifyChecksum), extracts binaryName when the asset is an
// archive (.tar.gz, .tgz, .zip; anything else is the executable itself) and
// returns the path of the new executable (next to dest, so the final rename
// stays on one filesystem). verified is false only when GLEANN_SKIP_CHECKSUM=1
// let a file without a checksum through.
func DownloadReleaseBinary(ctx context.Context, rel *Release, idx int, binaryName, dest string) (path string, verified bool, err error) {
	asset := rel.Assets[idx]
	file, err := fetchToTemp(ctx, asset.URL)
	if err != nil {
		return "", false, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer os.Remove(file)

	verified, err = verifyChecksum(ctx, rel, asset.Name, file)
	if err != nil {
		return "", false, err
	}

	tmp := filepath.Join(filepath.Dir(dest), "."+filepath.Base(dest)+".new")
	if runtime.GOOS == "windows" {
		tmp += ".exe" // it is run once before it replaces the old one
	}
	_ = os.Remove(tmp)
	extract := func(r io.Reader) error { return writeFileFrom(r, tmp) }
	switch {
	case isTarGz(asset.Name):
		extract = func(r io.Reader) error { return extractBinaryFromTarGz(r, tmp, binaryName) }
	case strings.HasSuffix(asset.Name, ".zip"):
		extract = func(r io.Reader) error { return extractBinaryFromZip(r, tmp, binaryName) }
	}
	if err := extractFileWith(file, extract); err != nil {
		_ = os.Remove(tmp)
		return "", false, fmt.Errorf("extract %s: %w", asset.Name, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmp, 0o755); err != nil {
			_ = os.Remove(tmp)
			return "", false, err
		}
	}
	return tmp, verified, nil
}

func isTarGz(name string) bool {
	return strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz")
}

func writeFileFrom(r io.Reader, dest string) error {
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// RunBinaryVersion runs `<path> <versionArg>` and returns its output. The
// updaters call it on a downloaded executable before it replaces the installed
// one: a file that is no program, is built for another CPU or needs a newer
// libc fails here.
func RunBinaryVersion(ctx context.Context, path, versionArg string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, versionArg)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if line, _, _ := strings.Cut(text, "\n"); line != "" {
			return text, fmt.Errorf("%w: %s", err, line)
		}
		return text, err
	}
	return text, nil
}
