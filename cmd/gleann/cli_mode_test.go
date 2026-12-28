package main

import (
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// The commands that bring an index up to date keep to the kinds of files it was built from.
func TestIndexModeIsKept(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	check := func(what, mode, has, hasNot string) {
		t.Helper()
		m, err := gleann.GetIndexMeta(e.IndexDir, "w")
		if err != nil || m.Mode != mode {
			t.Fatalf("%s: %+v %v, want mode %q", what, m, err, mode)
		}
		files, err := gleann.LoadIndexManifest(e.IndexDir, "w")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := files.Entries[has]; !ok {
			t.Errorf("%s: %s is missing", what, has)
		}
		if _, ok := files.Entries[hasNot]; ok {
			t.Errorf("%s: %s was taken in", what, hasNot)
		}
	}
	e.build("w", "--lexical-only", "--mode", "docs")
	check("build", "docs", "README.md", "auth/token.go")
	e.write("docs/new.md", "# New\n\nA new document.\n")
	wantExit(t, e.run("index", "sync", "w"), 0)
	check("sync", "docs", "docs/new.md", "auth/token.go")
	wantExit(t, e.run("index", "rebuild", "w", "--lexical-only"), 0)
	check("rebuild", "docs", "docs/new.md", "auth/token.go")

	r, ok := e.watchUntil(t, func() {
		e.write("auth/token.go", "package auth\n\n// Changed is new.\nfunc Changed() {}\n")
		e.write("docs/last.md", "# Last\n\nThe last document.\n")
	}, func() bool { return e.indexed("docs/last.md") })
	wantExit(t, r, 0)
	if !ok {
		t.Errorf("the watcher missed a document:\n%s\n%s", r.Out, r.Err)
	}
	check("watch", "docs", "docs/last.md", "auth/token.go")

	// A flag wins, also its short form.
	wantExit(t, e.run("index", "sync", "w", "--mode", "all"), 0)
	check("sync --mode all", "docs", "auth/token.go", "none")
	wantExit(t, e.run("index", "rebuild", "w", "--lexical-only", "--code-only"), 0)
	check("rebuild --code-only", "code", "auth/token.go", "none")
}
