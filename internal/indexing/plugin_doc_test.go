package indexing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

// docsPlugin registers a document plugin for exts under a temporary HOME. It
// answers /convert with what answer makes of the file name and its content.
func docsPlugin(t *testing.T, answer func(name, content string) any, exts ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/convert" {
			return
		}
		f, h, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data, _ := io.ReadAll(f)
		_ = json.NewEncoder(w).Encode(answer(h.Filename, string(data)))
	}))
	t.Cleanup(srv.Close)
	registerDocsPlugin(t, srv.URL, exts...)
	return srv
}

func registerDocsPlugin(t *testing.T, url string, exts ...string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	reg, _ := json.Marshal(map[string]any{"plugins": []map[string]any{{
		"name": "gleann-plugin-docs", "url": url, "capabilities": []string{"document-extraction"}, "extensions": exts}}})
	writeFile(t, filepath.Join(home, ".gleann", "plugins.json"), string(reg))
}

// section is one Section node; parent "" hangs it under the document.
type section struct{ id, heading, content, parent string }

func pluginAnswer(name string, extra map[string]any, secs ...section) map[string]any {
	nodes := []any{map[string]any{"_type": "Document", "path": name, "title": name, "format": strings.TrimPrefix(path.Ext(name), ".")}}
	edges := []any{}
	for _, s := range secs {
		nodes = append(nodes, map[string]any{"_type": "Section", "id": s.id, "heading": s.heading, "level": 1, "content": s.content})
		e := map[string]any{"_type": "HAS_SECTION", "from": name, "to": s.id}
		if s.parent != "" {
			e = map[string]any{"_type": "HAS_SUBSECTION", "from": s.parent, "to": s.id}
		}
		edges = append(edges, e)
	}
	out := map[string]any{"nodes": nodes, "edges": edges}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func pluginOptions(env *testEnv) Options {
	o := env.options(nil)
	o.NoPlugins = false
	return o
}

func buildDocs(t *testing.T, env *testEnv, docs string) {
	t.Helper()
	o := BuildOptions{Options: pluginOptions(env), Name: "d", DocsDir: docs}
	o.Graph = true
	if _, err := Build(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

func passages(t *testing.T, env *testEnv, source string) []gleann.Passage {
	t.Helper()
	ps, err := gleann.OpenPassageStore(filepath.Join(env.cfg.IndexDir, "d", "d"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	if err := ps.Load(); err != nil {
		t.Fatal(err)
	}
	var out []gleann.Passage
	if err := ps.ForEachPassage(func(p gleann.Passage) error {
		if p.Metadata["source"] == source {
			out = append(out, p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Two documents of the same name in different directories are two documents.
func TestSameNamedDocumentsStayApart(t *testing.T) {
	docsPlugin(t, func(name, content string) any {
		return pluginAnswer(name, nil,
			section{"doc:" + name + ":s0", "Budget " + content, "The budget of " + content + " is fixed.", ""},
			section{"doc:" + name + ":s0.0", "Detail " + content, "More about " + content + ".", "doc:" + name + ":s0"})
	}, ".docx")
	env := newEnv(t)
	docs := t.TempDir()
	years := []string{"2023", "2024"}
	for _, y := range years {
		writeFile(t, filepath.Join(docs, y, "report.docx"), y)
	}
	check := func(what string, years ...string) {
		t.Helper()
		g := docGraph(t, env)
		for _, y := range years {
			src := y + "/report.docx"
			toc, err := g.DocumentTOC(src)
			if err != nil || toc.TotalNodes != 2 || len(toc.Headings) != 1 || !strings.HasSuffix(toc.Headings[0].Title, y) {
				t.Errorf("%s: contents of %s = %+v, %v; want its two headings", what, src, toc, err)
			}
			for _, p := range passages(t, env, src) {
				id, _ := p.Metadata["section_id"].(string)
				sec, err := g.SectionText(src, id)
				if err != nil || !strings.Contains(sec.Text, y) {
					t.Errorf("%s: section %q of %s = %+v, %v", what, id, src, sec, err)
				}
			}
		}
	}
	buildDocs(t, env, docs)
	check("build", years...)

	writeFile(t, filepath.Join(docs, "2023", "report.docx"), "2023 again 2023")
	o := SyncOptions{Options: pluginOptions(env), Name: "d"}
	o.Graph = true
	if _, err := Sync(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	check("sync", years...)
	if err := os.Remove(filepath.Join(docs, "2023", "report.docx")); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	check("deleting the other one", "2024")
}

// Sections that share an ID keep their own headings, and circles and endless
// chains of parents end.
func TestPreparePluginResultSections(t *testing.T) {
	answer := func(secs ...section) *gleann.PluginResult {
		raw, _ := json.Marshal(pluginAnswer("r.docx", nil, secs...))
		var m struct {
			Nodes []map[string]any
			Edges []gleann.PluginEdge
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		res := &gleann.PluginResult{Edges: m.Edges}
		for _, n := range m.Nodes {
			res.Nodes = append(res.Nodes, gleann.PluginNode{Type: n["_type"].(string), Data: n})
		}
		preparePluginResult(res, "a/r.docx")
		return res
	}
	t.Run("same ID twice", func(t *testing.T) {
		doc := PluginResultToDoc(answer(section{"x", "One", "1", ""}, section{"k", "Child one", "c", "x"},
			section{"x", "Two", "2", ""}, section{"k", "Child two", "c", "x"}))
		var got []string
		heading := map[string]string{}
		for _, s := range doc.Sections {
			heading[s.ID] = s.Heading
			got = append(got, heading[s.ParentID]+"/"+s.Heading)
		}
		if want := []string{"/One", "One/Child one", "/Two", "Two/Child two"}; !slices.Equal(got, want) {
			t.Errorf("sections %v, want %v", got, want)
		}
	})
	t.Run("circle", func(t *testing.T) {
		res := answer(section{"a", "A", "text a", "c"}, section{"b", "B", "text b", "a"}, section{"c", "C", "text c", "b"}, section{"d", "D", "text d", "d"})
		parents := map[string]string{}
		for _, s := range PluginResultToDoc(res).Sections {
			parents[s.ID] = s.ParentID
		}
		for id := range parents {
			steps := 0
			for at := id; at != ""; at = parents[at] {
				if steps++; steps > 4 {
					t.Fatalf("%s has no top: %v", id, parents)
				}
			}
		}
	})
	t.Run("long chain", func(t *testing.T) {
		secs := make([]section, 4000)
		for i := range secs {
			secs[i] = section{id: fmt.Sprint("n", i), heading: fmt.Sprint("Heading ", i), content: "text"}
			if i > 0 {
				secs[i].parent = secs[i-1].id
			}
		}
		start := time.Now()
		res := answer(secs...)
		d := pluginDocToDelta(&PluginDoc{Result: res, SourcePath: "a/r.docx"})
		parents := map[string]string{}
		for _, n := range d.Nodes {
			parents[n.ID] = n.Parent
		}
		deepest := 0
		for _, n := range d.Nodes {
			depth := 0
			for at := n.ID; at != ""; at = parents[at] {
				depth++
			}
			deepest = max(deepest, depth)
		}
		if deepest > maxDocDepth+3 {
			t.Errorf("sections nest %d deep", deepest)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("took %s", took)
		}
	})
}

// "--- Page N ---" gives page numbers where a reader wrote it, and is text of
// the document elsewhere.
func TestPageMarksOnlyFromTheReader(t *testing.T) {
	const body = "First words.\n\n--- Page 7 ---\n\nLast words."
	for _, tc := range []struct {
		name, file string
		extra      map[string]any
		marks      bool
	}{
		{"older plugin, pdf", "a.pdf", nil, true},
		{"older plugin, docx", "a.docx", nil, false},
		{"plugin says yes", "a.docx", map[string]any{"page_marks": true}, true},
		{"plugin says no", "a.pdf", map[string]any{"page_marks": false}, false},
		{"markdown on disk", "a.md", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docsPlugin(t, func(name, _ string) any {
				return pluginAnswer(name, tc.extra, section{"doc:" + name + ":s0", "Title", body, ""})
			}, ".pdf", ".docx")
			env := newEnv(t)
			docs := t.TempDir()
			writeFile(t, filepath.Join(docs, tc.file), "# Title\n\n"+body+"\n")
			buildDocs(t, env, docs)
			var text string
			paged := false
			for _, p := range passages(t, env, tc.file) {
				text += p.Text
				_, page := p.Metadata["page"]
				_, end := p.Metadata["end_page"]
				paged = paged || page || end
			}
			if paged != tc.marks || strings.Contains(text, "--- Page 7 ---") == tc.marks {
				t.Errorf("page metadata %v, text %q; want marks %v", paged, text, tc.marks)
			}
			g := docGraph(t, env)
			full, err := g.FullDocument(tc.file)
			if err != nil || !strings.Contains(full, "Last words.") || strings.Contains(full, "--- Page 7 ---") == tc.marks {
				t.Errorf("document graph text %q, %v; want marks removed: %v", full, err, tc.marks)
			}
		})
	}
}

func TestPageMarksDoNotShiftOffsets(t *testing.T) {
	const a, b = "--- Page 1 ---\n\nAlpha.", "--- Page 2 ---\n\nBeta."
	res := &gleann.PluginResult{PageMarks: true, Nodes: []gleann.PluginNode{
		{Type: "Document", Data: map[string]any{}},
		{Type: "Section", Data: map[string]any{"id": "a", "content": a, "start_char": 0, "end_char": len(a)}},
		{Type: "Section", Data: map[string]any{"id": "b", "content": b, "start_char": len(a), "end_char": len(a) + len(b)}},
	}}
	var got [][2]int64
	for _, n := range pluginDocToDelta(&PluginDoc{Result: res, SourcePath: "x.pdf"}).Nodes {
		if n.Type == "heading" {
			got = append(got, [2]int64{n.StartChar, n.EndChar})
		}
	}
	if want := [][2]int64{{0, 6}, {6, 11}}; !slices.Equal(got, want) {
		t.Errorf("offsets %v, want %v", got, want)
	}
}

// A file read without its plugin is read again once the plugin answers.
func TestSyncRereadsFallbacksWhenThePluginIsBack(t *testing.T) {
	fail := false
	srv := docsPlugin(t, func(name, _ string) any {
		if fail {
			return map[string]any{"error": "no reader"}
		}
		return map[string]any{"markdown": "# Converted\n\nRead by the plugin."}
	}, ".html", ".doc")
	good := srv.URL
	registerDocsPlugin(t, "http://127.0.0.1:1", ".html", ".doc")
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.html"), "<h1>Page</h1><p>Read natively.</p>")
	writeFile(t, filepath.Join(docs, "b.doc"), `{\rtf1 raw markup}`)
	writeFile(t, filepath.Join(docs, "c.txt"), "Plain text.")
	buildDocs(t, env, docs)
	if s := passageText(t, env, "d"); !strings.Contains(s, "Read natively.") || strings.Contains(s, "rtf1") {
		t.Fatalf("after the build: %q; want the native text and no raw RTF", s)
	}
	if err := os.Remove(filepath.Join(docs, "b.doc")); err != nil {
		t.Fatal(err)
	}
	syncNow := func() *SyncResult {
		t.Helper()
		res, err := Sync(context.Background(), SyncOptions{Options: pluginOptions(env), Name: "d"})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := syncNow(); !res.UpToDate {
		t.Errorf("plugin still away: %+v, want up to date", res)
	}

	// Back, but it cannot read this file: the native text stays, no error.
	registerDocsPlugin(t, good, ".html", ".doc")
	fail = true
	_ = syncNow()
	if s := passageText(t, env, "d"); !strings.Contains(s, "Read natively.") {
		t.Errorf("a failing plugin took the native text: %q", s)
	}
	if res := syncNow(); !res.UpToDate {
		t.Errorf("an answered failure is tried again: %+v", res)
	}

	if err := gleann.SaveFallbackSources(context.Background(), env.cfg.IndexDir, "d", map[string]gleann.SkippedSource{"a.html": {At: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	fail = false
	_ = syncNow()
	if s := passageText(t, env, "d"); !strings.Contains(s, "Read by the plugin.") || strings.Contains(s, "Read natively.") {
		t.Errorf("plugin is back: %q", s)
	}
	if res := syncNow(); !res.UpToDate {
		t.Errorf("afterwards: %+v, want up to date", res)
	}
}

func docGraph(t *testing.T, env *testEnv) *graphstore.SQLite {
	t.Helper()
	st, err := store.OpenReadOnly(filepath.Join(env.cfg.IndexDir, "d", "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return graphstore.New(st)
}

// Plugins written after the old documentation put the heading into "title".
func TestPreparePluginResultTitle(t *testing.T) {
	res := &gleann.PluginResult{Nodes: []gleann.PluginNode{
		{Type: "Section", Data: map[string]any{"id": "a", "title": "Old field", "content": "x"}},
		{Type: "Section", Data: map[string]any{"id": "b", "title": "No", "heading": "New field", "content": "y"}},
	}}
	preparePluginResult(res, "f.xyz")
	doc := PluginResultToDoc(res)
	if doc.Sections[0].Heading != "Old field" || doc.Sections[1].Heading != "New field" {
		t.Errorf("headings = %+v", doc.Sections)
	}
}

// Without its plugin a file is still read when it is text or a built-in reader
// knows its type.
func TestReadableWithoutPlugin(t *testing.T) {
	dir := t.TempDir()
	for name, want := range map[string]bool{"a.rst": true, "a.json": true, "a.docx": true, "a.rtf": true, "a.unknown": false, "a.bin": false} {
		path := filepath.Join(dir, name)
		content := "Some text."
		switch filepath.Ext(name) {
		case ".rtf", ".unknown":
			content = `{\rtf1 markup}`
		case ".bin":
			content = "a\x00b"
		}
		writeFile(t, path, content)
		if got := readableWithoutPlugin(&gleann.NativeExtractor{}, path); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
