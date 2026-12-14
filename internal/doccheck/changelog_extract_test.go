package doccheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractChangelogScript(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}

	root := filepath.Join("..", "..")
	script := filepath.Join(root, "scripts", "extract_changelog.py")

	sample := `# Changelog

## [Unreleased]

## [1.9.0] — 2026-12-14

### Added
- Fast zero-reembed compaction.

## [v1.8.3] — 2026-12-13

### Fixed
- Stable JSON response on empty files.

## [1.8.2] — 2026-12-10
`
	tmp := filepath.Join(t.TempDir(), "CHANGELOG.md")
	if err := os.WriteFile(tmp, []byte(sample), 0o644); err != nil {
		t.Fatal(err)
	}

	// Bracketed version without 'v' matched by tag with 'v', plus compare link.
	outFile := filepath.Join(t.TempDir(), "notes.md")
	cmd := exec.Command(python, script, tmp, "v1.9.0", "--repo", "tevfik/gleann", "--out", outFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("extract v1.9.0 failed: %v\n%s", err, out)
	}
	gotBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if !strings.Contains(got, "Fast zero-reembed compaction.") {
		t.Fatalf("missing section body: %q", got)
	}
	if !strings.Contains(got, "https://github.com/tevfik/gleann/compare/v1.8.3...v1.9.0") {
		t.Fatalf("missing compare link: %q", got)
	}

	// Bracketed version with 'v'.
	cmd = exec.Command(python, script, tmp, "v1.8.3", "--repo", "tevfik/gleann")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("extract v1.8.3 failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "compare/v1.8.2...v1.8.3") {
		t.Fatalf("unexpected v1.8.3 output: %q", string(out))
	}

	// Empty section (1.8.2) and missing version (v9.9.9) must return non-zero.
	for _, badTag := range []string{"v1.8.2", "v9.9.9"} {
		if err := exec.Command(python, script, tmp, badTag).Run(); err == nil {
			t.Fatalf("expected non-zero exit for %s", badTag)
		}
	}

	// Real repository CHANGELOG.md latest release section must extract cleanly.
	realChangelog := filepath.Join(root, "CHANGELOG.md")
	cmd = exec.Command(python, script, realChangelog, "v1.26.2", "--repo", "tevfik/gleann")
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("extract real v1.26.2 failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "422 Unprocessable Entity") || !strings.Contains(string(out), "compare/v1.26.1...v1.26.2") {
		t.Fatalf("unexpected real v1.26.2 notes: %q", string(out))
	}
}
