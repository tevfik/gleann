package indexing

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// hookEnv is newEnv with hook called before every embedding request; a false
// answer fails the request.
func hookEnv(t *testing.T, hook func() bool) *testEnv {
	t.Helper()
	env := newEnv(t)
	u, err := url.Parse(env.cfg.OllamaHost)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/embed") && !hook() {
			http.Error(w, "embedder down", http.StatusBadRequest)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	env.cfg.OllamaHost = srv.URL
	return env
}

func mustMeta(t *testing.T, env *testEnv, name string) *gleann.IndexMeta {
	t.Helper()
	m, err := gleann.GetIndexMeta(env.cfg.IndexDir, name)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func passageText(t *testing.T, env *testEnv, name string) string {
	t.Helper()
	ps, err := gleann.OpenPassageStore(filepath.Join(env.cfg.IndexDir, name, name), true)
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	if err := ps.Load(); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	if err := ps.ForEachPassage(func(p gleann.Passage) error {
		sb.WriteString(p.Text + "\n")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return sb.String()
}

// `index rebuild` deletes the old index only when the new one is there. Files
// that gleann did not write stay in the directory either way.
func TestReplacingBuildKeepsTheOldIndexOnFailure(t *testing.T) {
	up := true
	env := hookEnv(t, func() bool { return up })
	docs := fixture(t)
	opts := BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs}
	if _, err := Build(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(env.cfg.IndexDir, "p", "my-notes.txt")
	writeFile(t, note, "mine")
	before := mustMeta(t, env, "p")

	replace := opts
	replace.ReplacesIndex = true
	check := func(what string) {
		t.Helper()
		m := mustMeta(t, env, "p")
		if m.NumPassages != before.NumPassages || !m.VectorReady {
			t.Errorf("%s: index is now %d passages, vectors %v; want %d with vectors", what, m.NumPassages, m.VectorReady, before.NumPassages)
		}
		if !strings.Contains(passageText(t, env, "p"), "system architecture") {
			t.Errorf("%s: the passages are gone", what)
		}
		if data, err := os.ReadFile(note); err != nil || string(data) != "mine" {
			t.Errorf("%s: the foreign file is gone: %v", what, err)
		}
		if HasSyncBackup(env.cfg.IndexDir, "p") {
			t.Errorf("%s: a rollback copy is left", what)
		}
	}

	empty := replace
	empty.DocsDir = t.TempDir()
	if _, err := Build(context.Background(), empty); !errors.Is(err, ErrNoDocuments) {
		t.Errorf("rebuild from an empty directory: %v, want ErrNoDocuments", err)
	}
	check("empty source directory")

	writeFile(t, filepath.Join(docs, "new.txt"), "A text whose embedding is not cached yet.\n")
	up = false
	if _, err := Build(context.Background(), replace); err == nil {
		t.Error("rebuild with a dead embedder succeeded")
	}
	check("dead embedder")

	up = true
	if _, err := Build(context.Background(), replace); err != nil {
		t.Fatal(err)
	}
	if m := mustMeta(t, env, "p"); m.NumPassages != before.NumPassages+1 || !m.VectorReady {
		t.Errorf("after a good rebuild: %d passages, vectors %v", m.NumPassages, m.VectorReady)
	}
	before.NumPassages++
	check("good rebuild")
}

// A plain build over an index with vectors must not leave it without them.
func TestBuildWithDeadEmbedderKeepsVectors(t *testing.T) {
	for _, batched := range []bool{false, true} {
		up := true
		env := hookEnv(t, func() bool { return up })
		if batched {
			t.Setenv("GLEANN_BUILD_BATCH_FILES", "2")
		}
		docs := fixture(t)
		opts := BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs}
		if _, err := Build(context.Background(), opts); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(docs, "README.md"), "# Changed\n\nNot cached.\n")
		up = false
		if _, err := Build(context.Background(), opts); err == nil {
			t.Fatal("build with a dead embedder succeeded")
		}
		if m := mustMeta(t, env, "p"); !m.VectorReady {
			t.Errorf("batched %v: the failed build dropped the vectors", batched)
		}
		if s := passageText(t, env, "p"); !strings.Contains(s, "Intro text") {
			t.Errorf("batched %v: the failed build replaced the passages", batched)
		}
	}
}

// A file saved while its old text is being embedded is out of date in the index,
// and the next sync must see that.
func TestSyncSeesAnEditMadeDuringTheBuild(t *testing.T) {
	edit := func() {}
	env := hookEnv(t, func() bool { edit(); return true })
	docs := fixture(t)
	notes := filepath.Join(docs, "notes.txt")
	next := ""
	edit = func() {
		if next != "" {
			writeFile(t, notes, next)
			next = ""
		}
	}
	syncNow := func() *SyncResult {
		t.Helper()
		res, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, step := range []struct {
		what, text string
		run        func()
	}{
		{"build", "Edited during the build.\n", func() {
			if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
		}},
		{"sync", "Edited during the sync, a second time.\n", func() {
			writeFile(t, filepath.Join(docs, "README.md"), "# Other\n\nMakes the sync embed something.\n")
			writeFile(t, notes, "A version that is replaced at once.\n")
			syncNow()
		}},
	} {
		next = step.text
		step.run()
		if next != "" {
			t.Fatalf("%s: nothing was embedded", step.what)
		}
		if strings.Contains(passageText(t, env, "p"), step.text) {
			t.Fatalf("%s: the edit came before the read, the test proves nothing", step.what)
		}
		syncNow()
		if !strings.Contains(passageText(t, env, "p"), strings.TrimSpace(step.text)) {
			t.Errorf("%s: the next sync did not index the edit", step.what)
		}
		if !syncNow().UpToDate {
			t.Errorf("%s: a sync without changes is not up to date", step.what)
		}
	}
}

// Text written into an empty file during a sync must not be hidden by the row
// that records the file as empty.
func TestSyncSeesAnEmptyFileFilledDuringTheSync(t *testing.T) {
	edit := func() {}
	env := hookEnv(t, func() bool { edit(); return true })
	docs := fixture(t)
	empty := filepath.Join(docs, "empty.txt")
	writeFile(t, empty, "")
	edit = func() { writeFile(t, empty, "No longer empty.\n") }
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	edit = func() {}
	if _, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(passageText(t, env, "p"), "No longer empty") {
		t.Error("the text is not in the index")
	}
}

// A directory replaced by a file takes the files below it along.
func TestSyncDirectoryBecameFile(t *testing.T) {
	env := newEnv(t)
	docs := fixture(t)
	writeFile(t, filepath.Join(docs, "sub", "deep.txt"), "Deep text to be removed.\n")
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(docs, "sub")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(docs, "sub"), "Now a plain file.\n")
	if _, err := SyncChanged(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"}, []string{filepath.Join(docs, "sub")}); err != nil {
		t.Fatalf("watched change: %v", err)
	}
	if _, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if strings.Contains(passageText(t, env, "p"), "Deep text") {
		t.Error("the passages of the vanished file stayed")
	}
}

// The deletion of an empty file is done once, not reported at every sync.
func TestSyncDeletedEmptyFileOnce(t *testing.T) {
	for _, lexical := range []bool{false, true} {
		env := newEnv(t)
		docs := fixture(t)
		empty := filepath.Join(docs, "empty.txt")
		writeFile(t, empty, "")
		if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs, InstantOnly: lexical}); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(empty); err != nil {
			t.Fatal(err)
		}
		for i, want := range []bool{false, true} {
			res, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"})
			if err != nil {
				t.Fatal(err)
			}
			if res.UpToDate != want {
				t.Errorf("lexical %v, sync %d: up to date %v, want %v (deleted %v)", lexical, i+1, res.UpToDate, want, res.Deleted)
			}
		}
	}
}

// An index whose database is empty or damaged is rebuilt with its graph, not
// called up to date.
func TestSyncRepairsABrokenDatabase(t *testing.T) {
	for _, tc := range []struct {
		what string
		harm func(t *testing.T, db string)
	}{
		{"empty file", func(t *testing.T, db string) {
			if err := os.WriteFile(db, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"garbage", func(t *testing.T, db string) {
			if err := os.WriteFile(db, bytes.Repeat([]byte("garbage "), 4096), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		env := newEnv(t)
		docs := fixture(t)
		if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs, Graph: true}); err != nil {
			t.Fatal(err)
		}
		db := filepath.Join(env.cfg.IndexDir, "p", "p.db")
		for _, s := range []string{"-wal", "-shm"} {
			_ = os.Remove(db + s)
		}
		tc.harm(t, db)
		res, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"})
		if err != nil {
			t.Fatalf("%s: %v", tc.what, err)
		}
		if res.UpToDate || !strings.Contains(passageText(t, env, "p"), "system architecture") {
			t.Errorf("%s: not repaired (up to date %v)", tc.what, res.UpToDate)
		}
		if !gleann.HasCodeGraph(env.cfg.IndexDir, "p") {
			t.Errorf("%s: the graph was not rebuilt", tc.what)
		}
	}
}

// An index that was empty for a while gets its graph back with its files.
func TestSyncRebuildsTheGraphOfARefilledIndex(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	src := filepath.Join(docs, "main.go")
	code := "package main\n\nfunc Add(a, b int) int { return a + b }\n\nfunc main() { println(Add(1, 2)) }\n"
	writeFile(t, src, code)
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs, Graph: true}); err != nil {
		t.Fatal(err)
	}
	syncNow := func() {
		t.Helper()
		if _, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	syncNow()
	if gleann.HasCodeGraph(env.cfg.IndexDir, "p") {
		t.Fatal("the emptied index still has a graph")
	}
	writeFile(t, src, code)
	syncNow()
	if !gleann.HasCodeGraph(env.cfg.IndexDir, "p") {
		t.Error("the graph did not come back with the files")
	}
}

// The lock file is named after the index: a name with a path in it must not put
// one outside the index directory.
func TestBuildRefusesAPathAsName(t *testing.T) {
	env := newEnv(t)
	docs := fixture(t)
	root := t.TempDir()
	env.cfg.IndexDir = filepath.Join(root, "indexes")
	for _, replaces := range []bool{false, true} {
		_, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "../evil", DocsDir: docs, InstantOnly: true, ReplacesIndex: replaces})
		if !errors.Is(err, gleann.ErrInvalidName) {
			t.Errorf("replaces %v: %v, want ErrInvalidName", replaces, err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("left behind: %s", e.Name())
	}
}

// What was found in a file does not hold for the version saved after the read.
func TestSkipMemoryForgetsAFileChangedSinceTheRead(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "scan.pdf")
	writeFile(t, f, "damaged")
	fi, err := os.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]gleann.SourceState{"scan.pdf": gleann.SourceStateOf(fi)}
	env := newEnv(t)
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: fixture(t)}); err != nil {
		t.Fatal(err)
	}
	opts := env.options(nil)
	for _, changed := range []bool{false, true} {
		if changed {
			writeFile(t, f, "repaired meanwhile")
		}
		m := &skipMemory{dir: dir, readers: "x", now: time.Now(), known: map[string]gleann.SkippedSource{}}
		if err := m.update(context.Background(), opts.Config.IndexDir, "p", nil, []SkippedFile{{Path: f, Err: errNoText}}, read); err != nil {
			t.Fatal(err)
		}
		got := gleann.LoadSkippedSources(context.Background(), opts.Config.IndexDir, "p")
		if _, known := got["scan.pdf"]; known == changed && !changed {
			t.Error("an unchanged file was not remembered")
		} else if known && changed && got["scan.pdf"].Size != read["scan.pdf"].Size {
			t.Error("the new version was remembered as read")
		}
	}
}

// A source directory that became a file is not the deletion of every file in it.
func TestSyncSourceDirectoryBecameFile(t *testing.T) {
	env := newEnv(t)
	docs := filepath.Join(t.TempDir(), "docs")
	writeFile(t, filepath.Join(docs, "a.txt"), "First text about otters.\n")
	writeFile(t, filepath.Join(docs, "b.txt"), "Second text about badgers.\n")
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(docs); err != nil {
		t.Fatal(err)
	}
	writeFile(t, docs, "A file.\n")
	_, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"})
	mustContain(t, err, "nothing was changed")
	if !strings.Contains(passageText(t, env, "p"), "otters") {
		t.Error("the index was emptied")
	}

	// An index built from one file goes on working.
	one := filepath.Join(t.TempDir(), "one.txt")
	writeFile(t, one, "Text one.\n")
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "one", DocsDir: one}); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "one"}); err != nil {
		t.Errorf("sync of a one-file index: %v", err)
	}
}

// A watcher reports every file of a directory; those the full walk leaves out
// stay out of the index.
func TestSyncChangedLeavesOutIgnoredFiles(t *testing.T) {
	env := newEnv(t)
	docs := fixture(t)
	if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: "p", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(docs, ".gitignore"), "gen/\nsecret.txt\n")
	files := []string{
		filepath.Join(docs, "gen", "deep", "out.txt"),
		filepath.Join(docs, "node_modules", "pkg", "readme.txt"),
		filepath.Join(docs, "secret.txt"),
		filepath.Join(docs, "wanted.txt"),
	}
	for _, f := range files {
		writeFile(t, f, "Text of "+filepath.Base(f)+" to be found.\n")
	}
	if _, err := SyncChanged(context.Background(), SyncOptions{Options: env.options(nil), Name: "p"}, files); err != nil {
		t.Fatal(err)
	}
	text := passageText(t, env, "p")
	for _, f := range []string{"out.txt", "readme.txt", "secret.txt"} {
		if strings.Contains(text, "Text of "+f) {
			t.Errorf("ignored file %s is in the index", f)
		}
	}
	if !strings.Contains(text, "Text of wanted.txt") {
		t.Error("wanted.txt is not in the index")
	}
}
