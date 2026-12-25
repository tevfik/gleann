package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

// seedDocIndex writes an index record store (as a build would) with converted
// documents, without running any converter.
func (e *cliEnv) seedDocIndex(name string, docs map[string][]store.NewPassage) {
	e.t.Helper()
	dir := filepath.Join(e.IndexDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	meta, _ := json.Marshal(gleann.IndexMeta{Name: name, SourceDir: e.Docs})
	if err := os.WriteFile(filepath.Join(dir, name+".meta.json"), meta, 0o644); err != nil {
		e.t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, name+".db"), store.Options{})
	if err != nil {
		e.t.Fatal(err)
	}
	defer st.Close()
	for src, ps := range docs {
		var size int64
		if fi, err := os.Stat(filepath.Join(e.Docs, filepath.FromSlash(src))); err == nil {
			size = fi.Size()
		}
		if _, err := st.ApplySource(context.Background(), store.SourceDelta{
			Source: src, File: store.FileRow{Path: src, Size: size, IndexedAt: time.Now().UnixNano()}, Passages: ps,
		}); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *cliEnv) writeBin(rel, head string) {
	e.t.Helper()
	p := filepath.Join(e.Docs, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, append([]byte(head), 0, 1, 2, 0xff), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func TestCLIDoc(t *testing.T) {
	e := newCLIEnv(t)

	// Usage, unknown subcommand and flags.
	r := e.run("doc")
	wantExit(t, r, 0)
	mustContain(t, "usage", r.Out, "Usage: gleann doc", "extracted text")
	r = e.run("doc", "bogus")
	wantExit(t, r, 2)
	r = e.run("doc", "list", "--nope")
	wantExit(t, r, 2)
	r = e.run("doc", "list")
	wantExit(t, r, 1)
	mustContain(t, "no index", r.Err, "no index found")

	e.writeBin("reports/scan_1.pdf", "%PDF-1.4 RAWBYTES")
	e.writeBin("talks/call.flac", "fLaC")
	e.writeBin("unindexed.pdf", "%PDF-1.4 RAWBYTES")
	e.write("notes.md", "# Notes\n\nplain markdown from disk\n")
	e.seedDocIndex("demo", map[string][]store.NewPassage{
		"reports/scan_1.pdf": {
			{Text: "# Annual > ## Totals\n\nRevenue grew by eleven percent over the quarter.", Meta: `{"extractor":"plugin","plugin":"docs","plugin_version":"0.3.1","page_count":3,"doc_format":"pdf","section_id":"s1","section_path":"Annual > Totals","chunk_index":0}`},
		},
		"talks/call.flac": {
			{Text: "first line\nthe budget is approved\nlast line", Meta: `{"extractor":"multimodal","media_type":"audio"}`},
		},
		"notes.md": {{Text: "# Notes\n\nINDEXCOPY", Meta: `{}`}},
	})

	// list
	r = e.run("doc", "list")
	wantExit(t, r, 0)
	mustContain(t, "list", r.Out, `"demo"`, "2 total", "reports/scan_1.pdf", "talks/call.flac", "speech-to-text", "3 pages")
	if strings.Contains(r.Out, "notes.md") {
		t.Errorf("a plain file is not a converted document:\n%s", r.Out)
	}
	if named := e.run("doc", "list", "demo"); named.Out != r.Out {
		t.Errorf("the index as an argument: %s%s", named.Out, named.Err)
	}
	wantExit(t, e.run("doc", "list", "other"), 1)
	wantExit(t, e.run("doc", "list", "other", "--index", "demo"), 1)
	r = e.run("doc", "list", "--type", "audio", "--json")
	wantExit(t, r, 0)
	var listed struct {
		Total     int
		Documents []struct{ Source string }
	}
	if err := json.Unmarshal([]byte(r.Out), &listed); err != nil || listed.Total != 1 || listed.Documents[0].Source != "talks/call.flac" {
		t.Errorf("json list: %v %s", err, r.Out)
	}
	r = e.run("doc", "list", "--limit", "1", "--prefix", "reports/")
	mustContain(t, "page", r.Out, "1 total", "scan_1.pdf")
	r = e.run("doc", "list", "--limit", "1")
	mustContain(t, "more", r.Out, "More: --offset 1")
	r = e.run("doc", "list", "--limit", "x")
	wantExit(t, r, 2)

	// info
	r = e.run("doc", "info", "reports/scan_1.pdf")
	wantExit(t, r, 0)
	mustContain(t, "info", r.Out, "type: pdf (pdf)", "plugin: docs 0.3.1", "pages: 3", "status: up to date", "document plugin conversion")
	r = e.run("doc", "info", filepath.Join(e.Docs, "talks", "call.flac"), "--json")
	wantExit(t, r, 0)
	mustContain(t, "json info", r.Out, `"indexed": true`, `"source": "talks/call.flac"`)
	r = e.run("doc", "info", "unindexed.pdf")
	wantExit(t, r, 1)
	mustContain(t, "not indexed", r.Out, "indexed: no", "gleann index sync demo --files")
	e.writeBin("reports/scan_1.pdf", "%PDF-1.4 changed and longer now")
	r = e.run("doc", "info", "reports/scan_1.pdf")
	mustContain(t, "stale", r.Out, "status: stale")
	r = e.run("doc", "info", filepath.Join(t.TempDir(), "x.pdf"))
	wantExit(t, r, 1)
	mustContain(t, "outside", r.Err, "not inside the source directory")
	r = e.run("doc", "info")
	wantExit(t, r, 1)

	// read: extracted text, never bytes
	r = e.run("doc", "read", "reports/scan_1.pdf")
	wantExit(t, r, 0)
	mustContain(t, "read", r.Out, "## Totals", "Revenue grew by eleven percent")
	if strings.Contains(r.Out, "RAWBYTES") || strings.Contains(r.Out, "%PDF") {
		t.Errorf("raw bytes printed:\n%s", r.Out)
	}
	r = e.run("doc", "read", "reports/scan_1.pdf", "--mode", "map")
	mustContain(t, "map", r.Out, "1: ## Totals")
	r = e.run("doc", "read", "talks/call.flac", "--mode", "lines", "--lines", "2:2")
	mustContain(t, "lines", r.Out, "the budget is approved")
	if strings.Contains(r.Out, "first line") {
		t.Errorf("lines mode printed other lines:\n%s", r.Out)
	}
	r = e.run("doc", "read", "talks/call.flac", "--mode", "task", "--query", "budget")
	mustContain(t, "task", r.Out, "budget")
	r = e.run("doc", "read", "talks/call.flac", "--mode", "diff")
	wantExit(t, r, 1)
	// A binary file with no stored text is an error with the way out.
	r = e.run("doc", "read", "unindexed.pdf")
	wantExit(t, r, 1)
	mustContain(t, "no text", r.Err, "no extracted text", "gleann index sync demo --files")
	if strings.Contains(r.Out+r.Err, "RAWBYTES") {
		t.Errorf("raw bytes printed:\n%s%s", r.Out, r.Err)
	}
	// A text file in the index is read from disk, not from the index copy.
	r = e.run("doc", "read", "notes.md")
	wantExit(t, r, 0)
	mustContain(t, "markdown", r.Out, "plain markdown from disk")
	mustNotContain(t, "markdown", r.Out, "INDEXCOPY")
	// --max-tokens cuts with a hint on stderr.
	long := make([]store.NewPassage, 300)
	for i := range long {
		long[i] = store.NewPassage{Text: fmt.Sprintf("long document line %d with filler words for tokens", i), Meta: `{}`}
	}
	e.writeBin("long.pdf", "%PDF")
	e.seedDocIndex("demo2", map[string][]store.NewPassage{"long.pdf": long})
	r = e.run("doc", "read", "long.pdf", "--index", "demo2", "--max-tokens", "200")
	wantExit(t, r, 0)
	mustContain(t, "cut", r.Err, "[truncated: showing lines 1-")
	// Several indexes: list needs --index.
	r = e.run("doc", "list")
	wantExit(t, r, 1)
	mustContain(t, "several", r.Err, "pass --index")
}

// A plain text file is read from disk with the same modes as gleann_read.
func TestCLIDocReadTextUsesReadModes(t *testing.T) {
	e := newCLIEnv(t)
	e.write("src.go", "package demo\n\nfunc Alpha() {}\n\nfunc Beta() {}\n")
	e.seedDocIndex("demo", map[string][]store.NewPassage{"src.go": {{Text: "STOREDCOPY", Meta: `{}`}}})
	r := e.run("doc", "read", "src.go", "--mode", "signatures")
	wantExit(t, r, 0)
	mustContain(t, "signatures", r.Out, "Alpha", "Beta")
	if strings.Contains(r.Out, "STOREDCOPY") {
		t.Errorf("a text file must come from disk:\n%s", r.Out)
	}
	r = e.run("doc", "read", "src.go", "--mode", "lines", "--lines", "3:3")
	mustContain(t, "lines", r.Out, "Alpha")
	if strings.Contains(r.Out, "Beta") {
		t.Errorf("lines range ignored:\n%s", r.Out)
	}
}

// A relative path is looked up from the working directory first.
func TestCLIDocReadRelativeFromCwd(t *testing.T) {
	e := newCLIEnv(t)
	e.write("x.go", "package root\n")
	e.write("sub/x.go", "package sub\n")
	e.seedDocIndex("demo", map[string][]store.NewPassage{
		"x.go":     {{Text: "root", Meta: `{}`}},
		"sub/x.go": {{Text: "sub", Meta: `{}`}},
	})
	old, _ := os.Getwd()
	if err := os.Chdir(filepath.Join(e.Docs, "sub")); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	r := e.run("doc", "info", "x.go", "--json")
	mustContain(t, "info", r.Out, `"source": "sub/x.go"`)
}
