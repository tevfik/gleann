package main

import (
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A sync leaves an index without vectors as it is and says how it gets them; the
// command it names does that and keeps the kind of files and the graph.
func TestSyncHintsAtMissingVectors(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	meta := func(name string) *gleann.IndexMeta {
		t.Helper()
		m, err := gleann.GetIndexMeta(e.IndexDir, name)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	e.build("w", "--instant", "--mode", "code", "--graph")
	r := e.run("index", "sync", "w")
	wantExit(t, r, 0)
	mustContain(t, "sync", r.Out, "no vectors", "gleann index rebuild w --mode code")
	mustNotContain(t, "quiet sync", e.run("index", "sync", "w", "--quiet").combined(), "no vectors")
	mustNotContain(t, "sync --instant", e.run("index", "sync", "w", "--instant").Out, "no vectors")

	before := meta("w").NumPassages
	wantExit(t, e.run("index", "rebuild", "w", "--mode", "code"), 0)
	if m := meta("w"); !m.VectorReady || m.LexicalOnly || !m.HasGraph || m.NumPassages != before {
		t.Errorf("after the rebuild (%d passages before): %+v", before, m)
	}
	mustNotContain(t, "sync with vectors", e.run("index", "sync", "w").Out, "no vectors")

	e.build("all", "--lexical-only")
	r = e.run("index", "sync", "all")
	mustContain(t, "sync", r.Out, "gleann index rebuild all\n")
}
