package indexing

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A build and a lexical-only sync remember the files that gave them nothing,
// so the next sync finds no change.
func TestSyncAfterBuildSettlesOnFilesWithoutText(t *testing.T) {
	for _, instant := range []bool{false, true} {
		t.Run(map[bool]string{false: "vectors", true: "instant"}[instant], func(t *testing.T) {
			var status atomic.Int32
			status.Store(http.StatusUnprocessableEntity)
			registerXLSPlugin(t, &status)
			env := newEnv(t)
			docs := t.TempDir()
			for name, text := range map[string]string{
				"a.md": "# A\n\nsome text\n", "empty.py": "", "blank.txt": " \n", "blank.go": "\n\n",
				"empty.docx": "", "bad.docx": "not a zip archive", "bad.xls": "DAMAGED\x00",
			} {
				writeFile(t, filepath.Join(docs, name), text)
			}
			var out bytes.Buffer
			opts := env.options(&out)
			opts.NoPlugins = false
			ctx := context.Background()
			if _, err := Build(ctx, BuildOptions{Options: opts, Name: "d", DocsDir: docs, InstantOnly: instant}); err != nil {
				t.Fatal(err)
			}
			sync := func(want int) {
				t.Helper()
				out.Reset()
				res, err := Sync(ctx, SyncOptions{Options: opts, Name: "d"})
				if err != nil {
					t.Fatal(err)
				}
				if len(res.Changed) != want || res.UpToDate != (want == 0) {
					t.Fatalf("Changed = %v, UpToDate = %v, want %d changed files\n%s", res.Changed, res.UpToDate, want, out.String())
				}
			}
			sync(0)
			writeFile(t, filepath.Join(docs, "b.md"), "# B\n\nmore text\n")
			sync(1)
			sync(0)
			writeFile(t, filepath.Join(docs, "empty.py"), "def filled():\n    return 1\n")
			sync(1)
			if text := indexedText(t, env, "d"); !strings.Contains(text, "filled") {
				t.Errorf("the filled file is not in the index:\n%s", text)
			}
		})
	}
}

// Removing the last file and bringing it back must not turn an index with
// vectors into a lexical-only one.
func TestSyncEmptiedIndexGetsItsVectorsBack(t *testing.T) {
	for _, instant := range []bool{false, true} {
		t.Run(map[bool]string{false: "vectors", true: "instant"}[instant], func(t *testing.T) {
			env := newEnv(t)
			docs := t.TempDir()
			file := filepath.Join(docs, "a.md")
			writeFile(t, file, "# A\n\nsome text\n")
			var out bytes.Buffer
			opts := env.options(&out)
			ctx := context.Background()
			if _, err := Build(ctx, BuildOptions{Options: opts, Name: "d", DocsDir: docs, InstantOnly: instant}); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "d"}); err != nil {
				t.Fatalf("sync after the last file was removed: %v", err)
			}
			if text := indexedText(t, env, "d"); text != "" {
				t.Errorf("the removed text is still in the index: %q", text)
			}
			if res, err := Sync(ctx, SyncOptions{Options: opts, Name: "d"}); err != nil || !res.UpToDate {
				t.Errorf("sync of the empty index: %+v, %v", res, err)
			}
			writeFile(t, file, "# A\n\nsome text\n")
			if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "d"}); err != nil {
				t.Fatal(err)
			}
			meta, err := gleann.GetIndexMeta(env.cfg.IndexDir, "d")
			if err != nil {
				t.Fatal(err)
			}
			if meta.VectorReady == instant || meta.LexicalOnly != instant || meta.NumPassages != 1 {
				t.Errorf("VectorReady = %v, LexicalOnly = %v, NumPassages = %d", meta.VectorReady, meta.LexicalOnly, meta.NumPassages)
			}
		})
	}
}

// An index whose build stopped before the vectors says so at every sync, and
// a repair computes them.
func TestUnfinishedVectorsAreReportedAndRepaired(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\nsome text\n")
	var out bytes.Buffer
	opts := env.options(&out)
	ctx := context.Background()
	if _, err := Build(ctx, BuildOptions{Options: opts, Name: "d", DocsDir: docs, InstantOnly: true}); err != nil {
		t.Fatal(err)
	}
	const hint = "gleann index repair d"
	if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "d"}); err != nil || strings.Contains(out.String(), hint) {
		t.Fatalf("an index without vectors on purpose is reported (%v):\n%s", err, out.String())
	}
	// What a build that stops after its passages leaves behind.
	if err := gleann.UpdateIndexMeta(env.cfg.IndexDir, "d", func(m *gleann.IndexMeta) { m.EmbeddingModel = opts.Config.EmbeddingModel }); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"", "# B\n\nmore text\n"} {
		if text != "" {
			writeFile(t, filepath.Join(docs, "b.md"), text)
		}
		out.Reset()
		if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "d"}); err != nil || !strings.Contains(out.String(), hint) {
			t.Fatalf("sync %d does not report the missing vectors (%v):\n%s", i, err, out.String())
		}
	}
	res, err := Repair(ctx, RepairOptions{Options: opts, Name: "d"})
	if err != nil || !res.Repaired || res.Stats.Passages != 2 {
		t.Fatalf("Repair = %+v, %v", res, err)
	}
	out.Reset()
	if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "d"}); err != nil || strings.Contains(out.String(), hint) {
		t.Errorf("still reported after the repair (%v):\n%s", err, out.String())
	}
	if meta, _ := gleann.GetIndexMeta(env.cfg.IndexDir, "d"); !meta.VectorReady {
		t.Error("the repaired index has no vectors")
	}
}

// `index sync --graph` on an index without a graph builds one, whether or not
// a file changed, and it holds the documents that did not change too.
func TestSyncAddsAMissingGraph(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(map[bool]string{false: "up to date", true: "one changed file"}[change], func(t *testing.T) {
			env := newEnv(t)
			docs := t.TempDir()
			writeFile(t, filepath.Join(docs, "go.mod"), "module example.com/m\n\ngo 1.24\n")
			writeFile(t, filepath.Join(docs, "a.go"), "package m\n\nfunc Hello() {}\n")
			writeFile(t, filepath.Join(docs, "guide.md"), "# Guide\n\nsome text\n")
			var out bytes.Buffer
			opts := env.options(&out)
			ctx := context.Background()
			if _, err := Build(ctx, BuildOptions{Options: opts, Name: "d", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			if change {
				writeFile(t, filepath.Join(docs, "b.go"), "package m\n\nfunc World() {}\n")
			}
			if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "d", Graph: true}); err != nil {
				t.Fatal(err)
			}
			g, err := gleann.OpenGraphStore(env.cfg.IndexDir, "d")
			if err != nil {
				t.Fatalf("no graph after sync --graph: %v\n%s", err, out.String())
			}
			defer g.Close()
			if syms, err := g.GraphDB().SymbolSearch("Hello"); err != nil || len(syms) == 0 {
				t.Errorf("Hello is not in the graph: %v, %v", syms, err)
			}
			if docs, err := g.ListDocuments(); err != nil || len(docs) != 1 {
				t.Errorf("documents in the graph: %v, %v; want guide.md", docs, err)
			}
		})
	}
}

// A batch of changes from a watcher does not empty the index when the whole
// source directory is gone, and naming the directory syncs everything in it.
func TestSyncChangedAndTheSourceDirectory(t *testing.T) {
	env := newEnv(t)
	docs := filepath.Join(t.TempDir(), "docs")
	a, b := filepath.Join(docs, "a.md"), filepath.Join(docs, "b.md")
	writeFile(t, a, "# A\n\nsome text\n")
	writeFile(t, b, "# B\n\nmore text\n")
	opts := SyncOptions{Options: env.options(nil), Name: "d"}
	ctx := context.Background()
	if _, err := Build(ctx, BuildOptions{Options: opts.Options, Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(docs, docs+"-away"); err != nil {
		t.Fatal(err)
	}
	for _, files := range [][]string{{a, b}, {docs}} {
		if _, err := SyncChanged(ctx, opts, files); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("SyncChanged(%v) without the directory: %v", files, err)
		}
	}
	if text := indexedText(t, env, "d"); !strings.Contains(text, "some text") || !strings.Contains(text, "more text") {
		t.Errorf("the index lost its passages: %q", text)
	}
	if err := os.Rename(docs+"-away", docs); err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, "# A\n\nother text\n")
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	res, err := SyncChanged(ctx, opts, []string{docs})
	if err != nil || len(res.Changed) != 1 || len(res.Deleted) != 1 {
		t.Errorf("SyncChanged of the directory: %+v, %v", res, err)
	}
}
