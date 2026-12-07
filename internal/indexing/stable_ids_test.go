package indexing

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// stableIDCorpus writes many files of different sizes, so parallel workers
// finish in an order unlike the file order.
func stableIDCorpus(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < n; i++ {
		body := strings.Repeat(fmt.Sprintf("Paragraph %d of file %d about topic %d.\n\n", i, i, i%7), 1+(n-i)%40)
		writeFile(t, filepath.Join(dir, fmt.Sprintf("d%d", i%5), fmt.Sprintf("f%03d.md", i)), "# File "+fmt.Sprint(i)+"\n\n"+body)
	}
	return dir
}

// passageList builds an index of docs with the given workers and returns its
// passages as "id|pid|source|text-hash" lines in id order.
func passageList(t *testing.T, docs string, workers int, instant bool) []string {
	t.Helper()
	env := newEnv(t)
	o := env.options(nil)
	o.ReadWorkers = workers
	if _, err := Build(context.Background(), BuildOptions{Options: o, Name: "ids", DocsDir: docs, InstantOnly: instant}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	return listIndex(t, env.cfg.IndexDir, "ids")
}

func listIndex(t *testing.T, indexDir, name string) []string {
	t.Helper()
	ps, err := gleann.OpenPassageStore(filepath.Join(indexDir, name, name), true)
	if err != nil {
		t.Fatalf("OpenPassageStore: %v", err)
	}
	defer ps.Close()
	var out []string
	if err := ps.ForEachPassage(func(p gleann.Passage) error {
		src, _ := p.Metadata["source"].(string)
		out = append(out, fmt.Sprintf("%d|%s|%s|%s", p.ID, p.PID, src, p.Text))
		return nil
	}); err != nil {
		t.Fatalf("ForEachPassage: %v", err)
	}
	return out
}

func TestBuildPassageIDsAreStableAcrossBuilds(t *testing.T) {
	docs := stableIDCorpus(t, 120)
	for _, instant := range []bool{true, false} {
		want := passageList(t, docs, 1, instant)
		if len(want) < 120 {
			t.Fatalf("too few passages: %d", len(want))
		}
		for run := 0; run < 4; run++ {
			got := passageList(t, docs, 8, instant)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("instant=%v run %d: ids or order differ from the single-worker build (%d vs %d passages)", instant, run, len(got), len(want))
			}
		}
	}
}

func TestSyncKeepsUnchangedPassageIDs(t *testing.T) {
	docs := stableIDCorpus(t, 60)
	env := newEnv(t)
	o := env.options(nil)
	o.ReadWorkers = 8
	if _, err := Build(context.Background(), BuildOptions{Options: o, Name: "ids", DocsDir: docs}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	before := listIndex(t, env.cfg.IndexDir, "ids")

	writeFile(t, filepath.Join(docs, "d3", "f003.md"), "# Changed\n\nA brand new body for the changed file.\n")
	writeFile(t, filepath.Join(docs, "d0", "zz_new.md"), "# New\n\nA new file.\n")
	res, err := Sync(context.Background(), SyncOptions{Options: o, Name: "ids"})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(res.Changed) != 2 {
		t.Fatalf("changed = %v", res.Changed)
	}
	after := map[string]bool{}
	for _, l := range listIndex(t, env.cfg.IndexDir, "ids") {
		after[l] = true
	}
	kept := 0
	for _, l := range before {
		if strings.Contains(l, "|d3/f003.md|") {
			continue
		}
		if !after[l] {
			t.Fatalf("unchanged passage lost or renumbered: %.80q", l)
		}
		kept++
	}
	if kept == 0 {
		t.Fatal("no unchanged passages checked")
	}
}

// A lexical-only index is rewritten whole by a sync, so its visible IDs
// (-rowid) may shift; the stable identity, the PID, must not.
func TestLexicalSyncKeepsUnchangedPIDs(t *testing.T) {
	docs := stableIDCorpus(t, 40)
	env := newEnv(t)
	o := env.options(nil)
	o.ReadWorkers = 8
	if _, err := Build(context.Background(), BuildOptions{Options: o, Name: "ids", DocsDir: docs, InstantOnly: true}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	pids := func() map[string]string { // pid -> source
		m := map[string]string{}
		for _, l := range listIndex(t, env.cfg.IndexDir, "ids") {
			f := strings.SplitN(l, "|", 4)
			m[f[1]] = f[2]
		}
		return m
	}
	before := pids()
	writeFile(t, filepath.Join(docs, "d1", "f001.md"), "# Changed\n\nNew body.\n")
	if _, err := Sync(context.Background(), SyncOptions{Options: o, Name: "ids", InstantOnly: true}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	after := pids()
	for pid, src := range before {
		if src != "d1/f001.md" && after[pid] != src {
			t.Fatalf("pid %s of unchanged %s did not survive the sync", pid, src)
		}
	}
}

func TestSortPluginDocsByRelativePath(t *testing.T) {
	docs := []*PluginDoc{{SourcePath: "b/z.pdf"}, {SourcePath: "a/y.pdf"}, {SourcePath: "a-b/x.pdf"}, {SourcePath: "a/y.pdf", Result: &gleann.PluginResult{}}}
	sortPluginDocs(docs)
	var got []string
	for _, d := range docs {
		got = append(got, d.SourcePath)
	}
	if want := "a-b/x.pdf a/y.pdf a/y.pdf b/z.pdf"; strings.Join(got, " ") != want {
		t.Fatalf("order = %v, want %s", got, want)
	}
	if docs[1].Result != nil || docs[2].Result == nil {
		t.Fatal("equal paths must keep their original order")
	}
}

func TestCollectEligibleFilesOrderIsByRelativeSlashPath(t *testing.T) {
	dir := t.TempDir()
	// WalkDir visits "a/" before "a-b/" (and "a.md" before "a/x.md" only by
	// name); the source-path order puts "a-b/x.md" first ('-' < '/').
	for _, f := range []string{"a/x.md", "a-b/x.md", "a.md", "b.md"} {
		writeFile(t, filepath.Join(dir, f), "# "+f+"\n\ntext\n")
	}
	files, err := CollectEligibleFiles(context.Background(), dir, CollectOptions{Mode: ModeAll})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, sourceRel(dir, f.Path))
	}
	if want := "a-b/x.md a.md a/x.md b.md"; strings.Join(got, " ") != want {
		t.Fatalf("order = %v, want %s", got, want)
	}
}
