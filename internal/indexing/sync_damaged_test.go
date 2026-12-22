package indexing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// registerXLSPlugin registers a plugin for .xls (which the native reader
// cannot handle) that answers *status for a file containing "DAMAGED" and
// otherwise returns the file's text.
func registerXLSPlugin(t *testing.T, status *atomic.Int32) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		data, _ := io.ReadAll(f)
		if bytes.Contains(data, []byte("DAMAGED")) {
			w.WriteHeader(int(status.Load()))
			_, _ = w.Write([]byte(`{"error":"not a workbook"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"markdown": "# Sheet\n\n" + string(data)})
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	reg, _ := json.Marshal(map[string]any{"plugins": []map[string]any{{
		"name": "gleann-plugin-docs", "url": srv.URL, "priority": 10,
		"capabilities": []string{"document-extraction"}, "extensions": []string{".xls"},
	}}})
	writeFile(t, filepath.Join(home, ".gleann", "plugins.json"), string(reg))
}

func indexedText(t *testing.T, env *testEnv, name string) string {
	t.Helper()
	ps, err := gleann.OpenPassageStore(filepath.Join(env.cfg.IndexDir, name, name), true)
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	if err := ps.Load(); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := ps.ForEachPassage(func(p gleann.Passage) error {
		b.WriteString(p.Text + "\n")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestSyncSkipsDamagedFiles(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusUnprocessableEntity)
	registerXLSPlugin(t, &status)
	env := newEnv(t)
	docs := t.TempDir()
	book, gone := filepath.Join(docs, "book.xls"), filepath.Join(docs, "gone.md")
	writeFile(t, book, "first edition")
	writeFile(t, gone, "# Gone\n\nremoved text\n")

	var out bytes.Buffer
	opts := env.options(&out)
	opts.NoPlugins = false
	if _, err := Build(context.Background(), BuildOptions{Options: opts, Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}

	// One indexed file becomes damaged, a damaged docx and a damaged workbook
	// arrive, and there are good changes next to them.
	writeFile(t, book, "DAMAGED")
	writeFile(t, filepath.Join(docs, "new.xls"), "DAMAGED too")
	writeFile(t, filepath.Join(docs, "new.docx"), "not a zip archive")
	writeFile(t, filepath.Join(docs, "good.md"), "# Good\n\nfresh text\n")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	res, err := Sync(context.Background(), SyncOptions{Options: opts, Name: "d"})
	if err != nil {
		t.Fatalf("a damaged file failed the sync: %v", err)
	}
	if len(res.Skipped) != 3 {
		t.Errorf("Skipped = %v, want 3 files", res.Skipped)
	}
	if !strings.Contains(out.String(), "3 file(s) skipped") || !strings.Contains(out.String(), "not a workbook") {
		t.Errorf("the output does not report the skipped files:\n%s", out.String())
	}
	text := indexedText(t, env, "d")
	if !strings.Contains(text, "fresh text") || strings.Contains(text, "removed text") {
		t.Errorf("the other changes were not applied:\n%s", text)
	}
	if !strings.Contains(text, "first edition") {
		t.Errorf("the earlier content of the damaged file was dropped:\n%s", text)
	}

	// Not remembered as done: the repaired file is picked up.
	writeFile(t, book, "second edition")
	if _, err := Sync(context.Background(), SyncOptions{Options: opts, Name: "d"}); err != nil {
		t.Fatal(err)
	}
	if text := indexedText(t, env, "d"); !strings.Contains(text, "second edition") || strings.Contains(text, "first edition") {
		t.Errorf("the repaired file was not re-indexed:\n%s", text)
	}
}

// A caller that named the file gets the reason, and a plugin that fails for
// another cause than the file still stops the sync.
func TestSyncDamagedFileStillFails(t *testing.T) {
	var status atomic.Int32
	registerXLSPlugin(t, &status)
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\ntext\n")
	opts := env.options(nil)
	opts.NoPlugins = false
	if _, err := Build(context.Background(), BuildOptions{Options: opts, Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(docs, "bad.xls")
	writeFile(t, bad, "DAMAGED")

	for _, tc := range []struct {
		status int
		opts   SyncOptions
	}{
		{http.StatusUnprocessableEntity, SyncOptions{Files: []string{bad}, DamagedFatal: true}},
		{http.StatusInternalServerError, SyncOptions{}},
		{http.StatusUnauthorized, SyncOptions{}},
	} {
		status.Store(int32(tc.status))
		tc.opts.Options, tc.opts.Name = opts, "d"
		_, err := Sync(context.Background(), tc.opts)
		var se *gleann.PluginStatusError
		if !errors.As(err, &se) || se.StatusCode != tc.status {
			t.Errorf("status %d: err = %v, want the plugin's error", tc.status, err)
		}
	}
}

// A file that cannot be converted is not converted again by every sync, until
// something changes that could make a difference.
func TestSyncRemembersDamagedFiles(t *testing.T) {
	ctx := context.Background()
	var status atomic.Int32
	status.Store(http.StatusUnprocessableEntity)
	registerXLSPlugin(t, &status)
	env := newEnv(t)
	docs := t.TempDir()
	bad := filepath.Join(docs, "bad.xls")
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\ntext\n")
	writeFile(t, bad, "DAMAGED\x00")
	writeFile(t, filepath.Join(docs, "bad.docx"), "not a zip archive")
	var out bytes.Buffer
	opts := env.options(&out)
	opts.NoPlugins = false
	if _, err := Build(ctx, BuildOptions{Options: opts, Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	sync := func(files ...string) *SyncResult {
		t.Helper()
		out.Reset()
		res, err := Sync(ctx, SyncOptions{Options: opts, Name: "d", Files: files})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := sync(); len(res.Skipped) != 2 {
		t.Fatalf("first sync skipped %v; changed %v\n%s", res.Skipped, res.Changed, out.String())
	}
	settled := func(when string) {
		t.Helper()
		if res := sync(); !res.UpToDate || len(res.Skipped) != 0 || !strings.Contains(out.String(), "2 file(s) still not indexed") {
			t.Errorf("%s: the damaged files were read again (%v):\n%s", when, res.Changed, out.String())
		}
	}
	settled("second sync")

	// Another change does not bring them back.
	writeFile(t, filepath.Join(docs, "b.md"), "# B\n\nmore\n")
	if res := sync(); len(res.Changed) != 1 || len(res.Skipped) != 0 {
		t.Errorf("changed = %v, skipped = %v", res.Changed, res.Skipped)
	}
	settled("after another change")

	// Naming the file, a plugin update and time each give it another try.
	if res := sync(bad); len(res.Skipped) != 1 {
		t.Errorf("a named file was not tried: %v", res.Skipped)
	}
	settled("after naming one")
	reg := filepath.Join(os.Getenv("HOME"), ".gleann", "plugins.json")
	data, err := os.ReadFile(reg)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, reg, strings.Replace(string(data), `"priority"`, `"version":"2.0.0","priority"`, 1))
	if res := sync(); len(res.Skipped) != 2 {
		t.Errorf("not tried after a plugin update: %v", res.Skipped)
	}
	settled("after the plugin update")
	known := gleann.LoadSkippedSources(ctx, env.cfg.IndexDir, "d")
	if known["bad.xls"].Reason != "not a workbook" {
		t.Errorf("records = %v", known)
	}
	for k, v := range known {
		v.At = v.At.Add(-25 * time.Hour)
		known[k] = v
	}
	if err := gleann.SaveSkippedSources(ctx, env.cfg.IndexDir, "d", known); err != nil {
		t.Fatal(err)
	}
	if res := sync(); len(res.Skipped) != 2 {
		t.Errorf("not tried after a day: %v", res.Skipped)
	}

	// A repaired file is indexed and a removed one forgotten.
	writeFile(t, bad, "good again")
	if err := os.Remove(filepath.Join(docs, "bad.docx")); err != nil {
		t.Fatal(err)
	}
	sync()
	if !strings.Contains(indexedText(t, env, "d"), "good again") {
		t.Error("the repaired file was not indexed")
	}
	if known := gleann.LoadSkippedSources(ctx, env.cfg.IndexDir, "d"); len(known) != 0 {
		t.Errorf("records left: %v", known)
	}
}

// Nor is a file that was read and holds nothing to index.
func TestSyncRemembersFilesWithoutText(t *testing.T) {
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			reads.Add(1)
			_, _ = w.Write([]byte(`{"markdown":""}`))
		}
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeFile(t, filepath.Join(home, ".gleann", "plugins.json"), `{"plugins":[{"name":"gleann-plugin-docs","url":"`+srv.URL+`","capabilities":["document-extraction"],"extensions":[".png"]}]}`)
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\ntext\n")
	writeFile(t, filepath.Join(docs, "photo.png"), "\x89PNG\x00\x00")
	opts := env.options(nil)
	opts.NoPlugins = false
	if _, err := Build(context.Background(), BuildOptions{Options: opts, Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	after := reads.Load()
	for i := range 3 {
		res, err := Sync(context.Background(), SyncOptions{Options: opts, Name: "d"})
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 && !res.UpToDate {
			t.Errorf("sync %d still sees changes: %v", i, res.Changed)
		}
	}
	if n := reads.Load() - after; n != 1 {
		t.Errorf("the photo was read %d times by three syncs", n)
	}
}

// Files that hold no text are not reported as changed by every sync.
func TestSyncSettlesOnFilesWithoutText(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\ntext\n")
	writeFile(t, filepath.Join(docs, "empty.md"), "")
	opts := env.options(nil)
	if _, err := Build(context.Background(), BuildOptions{Options: opts, Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(docs, "empty2.md"), "\n")
	for i := range 3 {
		res, err := Sync(context.Background(), SyncOptions{Options: opts, Name: "d"})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("sync %d: up to date=%v changed=%v", i, res.UpToDate, res.Changed)
		if i > 0 && !res.UpToDate {
			t.Errorf("sync %d still sees changes: %v", i, res.Changed)
		}
	}
}

// The rebuild after a lost store leaves a damaged file out as well (it would
// fail every repair); a read of a file that was asked for reports it.
func TestStrictReadOfDamagedFile(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusUnprocessableEntity)
	registerXLSPlugin(t, &status)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\ngood text\n")
	writeFile(t, filepath.Join(docs, "bad.xls"), "DAMAGED\x00")
	writeFile(t, filepath.Join(docs, "bad.docx"), "not a zip archive")
	items, _, err := readDocumentsStrict(context.Background(), docs, ReadOptions{Mode: ModeAll}, newPrinter(nil, nil))
	if err != nil || len(items) != 1 {
		t.Fatalf("repair read: %d items, err = %v", len(items), err)
	}
	if _, _, err := readDocumentsStrict(context.Background(), docs, ReadOptions{Mode: ModeAll, PluginErrorsFatal: true}, newPrinter(nil, nil)); err == nil {
		t.Fatal("a damaged file that was asked for was dropped silently")
	}
}
