package indexing

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// graphRows lists the declarations and edges of a graph. A symbol is written
// as "file:name": which of two declarations of a name owns the plain FQN may
// depend on the order the files arrived in, what they are and call may not.
func graphRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var out []string
	label := map[string]string{}
	rows, err := db.Query(`SELECT fqn, name, kind, file, start_line, end_line FROM symbols`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var fqn, name, kind, file string
		var from, to int
		if err := rows.Scan(&fqn, &name, &kind, &file, &from, &to); err != nil {
			t.Fatal(err)
		}
		label[fqn] = file + ":" + name
		out = append(out, fmt.Sprintf("%s:%s %s %d-%d", file, name, kind, from, to))
	}
	edges, err := db.Query(`SELECT src, dst, kind, dst_external, confidence FROM edges`)
	if err != nil {
		t.Fatal(err)
	}
	defer edges.Close()
	for edges.Next() {
		var src, dst, kind, conf string
		var ext int
		if err := edges.Scan(&src, &dst, &kind, &ext, &conf); err != nil {
			t.Fatal(err)
		}
		for _, f := range []*string{&src, &dst} {
			if l, ok := label[*f]; ok {
				*f = l
			}
		}
		out = append(out, fmt.Sprintf("%s -%s-> %s ext=%d %s", src, kind, dst, ext, conf))
	}
	sort.Strings(out)
	return out
}

func callEdges(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var out []string
	for _, r := range graphRows(t, db) {
		if strings.Contains(r, " -CALLS-> ") && strings.Contains(r, "ext=0") {
			out = append(out, strings.Fields(r)[0]+" > "+strings.Fields(r)[2])
		}
	}
	return out
}

func writeTreeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, src := range files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(rel)), src)
	}
}

func syncG(t *testing.T, env *testEnv) {
	t.Helper()
	if _, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "g"}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
}

// sameAsFreshBuild compares the synced graph with a new build of the tree.
func sameAsFreshBuild(t *testing.T, env *testEnv, docs, step string) {
	t.Helper()
	fresh := newEnv(t)
	buildFormat2(t, fresh, docs)
	db := openGraphDB(t, env)
	got, want := graphRows(t, db), graphRows(t, openGraphDB(t, fresh))
	for _, r := range want {
		if !slices.Contains(got, r) {
			t.Errorf("%s: the synced graph lacks %s", step, r)
		}
	}
	for _, r := range got {
		if !slices.Contains(want, r) {
			t.Errorf("%s: only the synced graph has %s", step, r)
		}
	}
	assertNoOrphans(t, db)
}

var goTwins = map[string]string{
	"go.mod":      "module example.com/tw\n\ngo 1.21\n",
	"a/a.go":      "package a\n\nfunc init() { fromA() }\n\nfunc fromA() {}\n\nfunc helper() {}\n\nfunc Do() { helper() }\n",
	"b/b.go":      "package b\n\nimport \"example.com/tw/a\"\n\nfunc Use() { a.Open() }\n",
	"a/b.go":      "package a\n\nfunc init() { fromB() }\n\nfunc fromB() {}\n",
	"a/os_z.go":   "//go:build !never\n\npackage a\n\nfunc Open() { built() }\n\nfunc built() {}\n",
	"a/os_a.go":   "//go:build never\n\npackage a\n\nfunc Open() { unbuilt() }\n\nfunc unbuilt() {}\n",
	"a/a_test.go": "package a_test\n\nimport \"testing\"\n\nfunc helper() { deeper() }\n\nfunc deeper() {}\n\nfunc TestX(t *testing.T) { helper() }\n",
}

// Two files of a Go package can hold an init function each, two build-tag
// variants the same function, and the external test package any name again.
// Each is a symbol with its own edges.
func TestGraphGoTwins(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeTreeFiles(t, docs, goTwins)
	buildFormat2(t, env, docs)
	db := openGraphDB(t, env)
	calls := callEdges(t, db)
	for _, want := range []string{
		"a/a.go:init > a/a.go:fromA",
		"a/b.go:init > a/b.go:fromB",
		"a/a.go:Do > a/a.go:helper",
		"a/a_test.go:helper > a/a_test.go:deeper",
		"a/a_test.go:TestX > a/a_test.go:helper",
		"a/os_z.go:Open > a/os_z.go:built",
		"a/os_a.go:Open > a/os_a.go:unbuilt",
		"b/b.go:Use > a/os_z.go:Open", // the variant that is compiled
	} {
		if !slices.Contains(calls, want) {
			t.Errorf("missing call %s", want)
		}
	}
	if len(calls) != 8 {
		t.Errorf("calls = %q, want 8", calls)
	}
	assertNoOrphans(t, db)

	// The file that owns "a.init" loses it: the other init takes the name.
	writeFile(t, filepath.Join(docs, "a", "a.go"), "package a\n\nfunc fromA() {}\n\nfunc helper() {}\n\nfunc Do() { helper() }\n")
	syncG(t, env)
	if n := countRows(t, db, `SELECT count(*) FROM symbols WHERE fqn = 'example.com/tw/a.init' AND file = 'a/b.go'`); n != 1 {
		t.Errorf("a.init was not taken over by the only init left: %q", graphRows(t, db))
	}
	sameAsFreshBuild(t, env, docs, "init removed")

	if err := os.Remove(filepath.Join(docs, "a", "os_z.go")); err != nil {
		t.Fatal(err)
	}
	syncG(t, env)
	sameAsFreshBuild(t, env, docs, "variant deleted")

	writeTreeFiles(t, docs, map[string]string{"a/a.go": goTwins["a/a.go"], "a/os_z.go": goTwins["a/os_z.go"]})
	syncG(t, env)
	sameAsFreshBuild(t, env, docs, "restored")
}

func TestTwinFQNRoundTrip(t *testing.T) {
	for _, c := range []struct{ pkg, file, plain, twin string }{
		{"m/c", "c/util.c", "m/c.helper", "m/c/util.c.helper"},
		{"m/p", "p/b.py", "m/p.Store::load", "m/p/b.py.Store::load"},
		{"", "b.py", "helper", "b.py.helper"},
		{"m", "x_test.go", "m.T.Run", "m/x_test.go.T.Run"},
	} {
		if got := twinFQN(c.pkg, c.file, c.plain); got != c.twin {
			t.Errorf("twinFQN(%q, %q, %q) = %q, want %q", c.pkg, c.file, c.plain, got, c.twin)
		}
		if plain, twin := plainFQN(c.twin, c.file); plain != c.plain || !twin {
			t.Errorf("plainFQN(%q) = %q, %v", c.twin, plain, twin)
		}
		if plain, twin := plainFQN(c.plain, c.file); plain != c.plain || twin {
			t.Errorf("plainFQN(%q) = %q, %v, want it unchanged", c.plain, plain, twin)
		}
	}
}
