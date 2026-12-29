//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ripgrep before 12 refuses --no-require-git and --no-ignore-parent; the
// baseline then runs without the ones it names. rg is a script here.
func TestRipgrepRunsWithoutFlagsItDoesNotKnow(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	log := filepath.Join(bin, "calls")
	fakeRg := func(script string) {
		t.Helper()
		_ = os.Remove(log)
		if err := os.WriteFile(filepath.Join(bin, "rg"), []byte("#!/bin/sh\necho \"$*\" >> '"+log+"'\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	calls := func() []string {
		data, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("0123456789ab"), 0o644); err != nil {
		t.Fatal(err)
	}

	fakeRg(`case "$*" in
*--no-require-git*) echo "error: Found argument '--no-require-git' which wasn't expected" >&2; exit 2;;
*--no-ignore-parent*) echo "error: Found argument '--no-ignore-parent' which wasn't expected" >&2; exit 2;;
esac
echo "./b.txt:1"
echo "./a.txt:4"
`)
	files, tokens, err := runRipgrepSearch(dir, "find the needle", 1)
	if err != nil || !slices.Equal(files, []string{"a.txt"}) || tokens != 3 {
		t.Errorf("got %v, %d, %v; want a.txt and 3 tokens", files, tokens, err)
	}
	if got := calls(); len(got) != 3 || got[2] != "-F -c -i -e find -e needle ." {
		t.Errorf("calls: %q", got)
	}

	for name, tc := range map[string]struct {
		script, want string
		calls        int
	}{
		"no match":      {"exit 1", "", 1},
		"other failure": {"echo 'permission denied' >&2; exit 2", "permission denied", 1},
		"silent":        {"exit 2", "running ripgrep", 1},
		// The flag it names is not one that can be left out.
		"unknown flag": {"echo \"unexpected argument '-c', see --no-require-git\" >&2; exit 2", "unexpected argument", 2},
	} {
		fakeRg(tc.script)
		files, _, err := runRipgrepSearch(dir, "needle", 5)
		if len(files) != 0 || (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, %v", name, files, err)
		}
		if got := calls(); len(got) != tc.calls {
			t.Errorf("%s: %d calls, want %d", name, len(got), tc.calls)
		}
	}
}

func TestExtractRipgrepTerms(t *testing.T) {
	got := extractRipgrepTerms("Does the `Resolver` find a resolver (endpoint)?")
	if want := []string{"Resolver", "find", "endpoint"}; !slices.Equal(got, want) {
		t.Errorf("terms = %q, want %q", got, want)
	}
}
