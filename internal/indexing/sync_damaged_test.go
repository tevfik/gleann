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
