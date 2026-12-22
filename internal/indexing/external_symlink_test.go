package indexing

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/walker"
)

// A link that leaves the indexed directory is skipped with a visible count by
// a full sync and by a sync of named files, and indexed after the opt-in.
func TestSyncReportsSkippedExternalSymlinks(t *testing.T) {
	t.Setenv(walker.ExternalSymlinksEnv, "")
	env := newEnv(t)
	docs := goFixture(t)
	buildFormat2(t, env, docs)

	target := filepath.Join(t.TempDir(), "shared.go")
	if err := os.WriteFile(target, []byte("package shared\n\n// Shared is linked in.\nfunc Shared() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(docs, "shared.go")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	run := func(files ...string) (string, *SyncResult) {
		t.Helper()
		var out bytes.Buffer
		o := env.options(nil)
		o.Stdout, o.Stderr = &out, &out
		res, err := Sync(context.Background(), SyncOptions{Options: o, Name: "g", Files: files})
		if err != nil {
			t.Fatalf("Sync(%v): %v\n%s", files, err, out.String())
		}
		return out.String(), res
	}

	for _, files := range [][]string{nil, {link}} {
		out, res := run(files...)
		if !res.UpToDate {
			t.Errorf("Sync(%v) indexed the external link: %+v", files, res)
		}
		if n := strings.Count(out, "Skipped 1 file that is a symbolic link"); n != 1 {
			t.Errorf("Sync(%v) printed the notice %d times, want once:\n%s", files, n, out)
		}
	}

	t.Setenv(walker.ExternalSymlinksEnv, "1")
	out, res := run()
	if res.UpToDate || strings.Contains(out, "Skipped 1 file") {
		t.Errorf("opt-in sync did not index the link: %+v\n%s", res, out)
	}
}
