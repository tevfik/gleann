package indexing

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/store"
)

// scan is a Word file with only a picture on its page.
func scan(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, err := w.Create("word/document.xml")
	if err == nil {
		_, err = f.Write([]byte(`<w:document xmlns:w="w"><w:body><w:p><w:r><w:drawing/></w:r></w:p></w:body></w:document>`))
	}
	if err != nil || w.Close() != nil {
		t.Fatal(err)
	}
	return b.String()
}

// A build names the documents that cannot be found by their text, and a sync
// reads them once a plugin for them is installed.
func TestDocumentsWithoutText(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	env, docs := newEnv(t), t.TempDir()
	writeFile(t, filepath.Join(docs, "notes.txt"), "Plain text.")
	writeFile(t, filepath.Join(docs, "photo.png"), "\x89PNG\x00")
	writeFile(t, filepath.Join(docs, "scan.docx"), scan(t))
	writeFile(t, filepath.Join(docs, "old.doc"), "\xd0\xcf\x11\xe0\x00")
	writeFile(t, filepath.Join(docs, "sub", "list.pages"), "PK\x00\x00")
	writeFile(t, filepath.Join(docs, "empty.xls"), "")

	var out bytes.Buffer
	o := BuildOptions{Options: env.options(&out), Name: "d", DocsDir: docs}
	o.NoPlugins = false
	if _, err := Build(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if want := "3 document(s) without text in the index: old.doc, scan.docx, sub/list.pages (scans"; !strings.Contains(out.String(), want) || !strings.Contains(out.String(), "gleann plugin install gleann-plugin-docs") {
		t.Errorf("output:\n%s\nwant %q", out.String(), want)
	}

	sync := func() string {
		t.Helper()
		out.Reset()
		so := env.options(&out)
		so.NoPlugins = false
		if _, err := Sync(context.Background(), SyncOptions{Options: so, Name: "d"}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if s := sync(); strings.Contains(s, "without text") || !strings.Contains(s, "up to date") {
		t.Errorf("nothing changed:\n%s", s)
	}
	writeFile(t, filepath.Join(docs, "scan2.docx"), scan(t))
	if s := sync(); !strings.Contains(s, "1 document(s) without text in the index: scan2.docx (") {
		t.Errorf("a new scan:\n%s", s)
	}

	docsPlugin(t, func(name, _ string) any { return map[string]any{"markdown": "# " + name + "\n\nText from the scan."} }, ".docx", ".doc", ".pdf")
	if s := sync(); strings.Contains(s, "without text") {
		t.Errorf("with the plugin:\n%s", s)
	}
	for _, name := range []string{"scan.docx", "scan2.docx", "old.doc"} {
		if ps := passages(t, env, name); len(ps) != 1 || !strings.Contains(ps[0].Text, "Text from the scan.") {
			t.Errorf("%s: %+v", name, ps)
		}
	}
	if s := sync(); !strings.Contains(s, "up to date") {
		t.Errorf("afterwards:\n%s", s)
	}
}

func TestReportWithoutText(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(&out, &out)
	reportWithoutText(p, "/d", nil, false)
	if out.Len() > 0 {
		t.Errorf("nothing to report: %q", out.String())
	}
	reportWithoutText(p, "/d", []string{"/d/f", "/d/e", "/d/d", "/d/c", "/d/b", "/d/a"}, true)
	if want := "⚠️  6 document(s) without text in the index: a, b, c, d, e, ... (they hold no text, or no reader knows their type)\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

// TestScanKeepsItsName: an index of an older version did not record which scans it
// read without the plugin, and a plugin that finds no text does not take the name
// of a scan out of the index.
func TestScanKeepsItsName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	env, docs := newEnv(t), t.TempDir()
	writeFile(t, filepath.Join(docs, "notes.txt"), "Plain text.")
	writeFile(t, filepath.Join(docs, "scan.docx"), scan(t))
	writeFile(t, filepath.Join(docs, "Water bill 2024.docx"), scan(t))
	ctx := context.Background()
	var out bytes.Buffer
	o := BuildOptions{Options: env.options(&out), Name: "d", DocsDir: docs}
	o.NoPlugins = false
	if _, err := Build(ctx, o); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(env.cfg.IndexDir, "d", "d.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(st.SetMeta(ctx, "fallback_sources", ""), st.Close()); err != nil {
		t.Fatal(err)
	}

	docsPlugin(t, func(name, _ string) any {
		if name == "scan.docx" {
			return map[string]any{"markdown": "# x\n\nText from the scan."}
		}
		return map[string]any{"markdown": ""}
	}, ".docx")
	for range 2 {
		out.Reset()
		so := env.options(&out)
		so.NoPlugins = false
		if _, err := Sync(ctx, SyncOptions{Options: so, Name: "d"}); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"scan.docx": "Text from the scan.", "Water bill 2024.docx": "# Water bill 2024.docx"} {
			if ps := passages(t, env, name); len(ps) != 1 || !strings.Contains(ps[0].Text, want) {
				t.Errorf("%s: %+v\n%s", name, ps, out.String())
			}
		}
	}
	if !strings.Contains(out.String(), "up to date") {
		t.Errorf("a second sync reads them again:\n%s", out.String())
	}
}
