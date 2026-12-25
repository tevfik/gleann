package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/modules/chunking"
	"github.com/tevfik/gleann/pkg/gleann"
)

// docSeed is one source of a seeded index: the manifest row and its passages.
type docSeed struct {
	source   string
	size     int64
	passages []store.NewPassage // none: a files row with no text
}

// seedDocStore writes a format-2 record store for the index into srv's index
// dir, as a build would, without running any converter.
func seedDocStore(t *testing.T, srv *Server, index string, docs ...docSeed) {
	t.Helper()
	idxDir := filepath.Join(srv.config.IndexDir, index)
	if err := os.MkdirAll(idxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(idxDir, index+".db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, d := range docs {
		if _, err := st.ApplySource(context.Background(), store.SourceDelta{
			Source:   d.source,
			File:     store.FileRow{Path: d.source, Size: d.size, IndexedAt: time.Now().UnixNano()},
			Passages: d.passages,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func writeBinary(t *testing.T, path string, head string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data := append([]byte(head), 0, 1, 2, 0xff, 0xfe, 0)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func callRead(t *testing.T, srv *Server, args map[string]any) (string, bool) {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	res, err := srv.handleRead(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(mcp.TextContent).Text, res.IsError
}

func pdfPassages() []store.NewPassage {
	return []store.NewPassage{
		{Text: "# Quarterly > ## Totals\n\nRevenue grew by eleven percent over the whole quarter.", Meta: `{"extractor":"plugin","plugin":"docs","doc_format":"pdf","section_id":"s1","section_path":"Quarterly > Totals","chunk_index":0}`},
		{Text: "# Quarterly > ## Outlook\n\nExpect steady growth next quarter, with quetta caveats.", Meta: `{"extractor":"plugin","doc_format":"pdf","section_id":"s2","section_path":"Quarterly > Outlook","chunk_index":0}`},
	}
}

func TestReadTool_BinaryServesExtractedText(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "reports", "q3.pdf"), "%PDF-1.4 SECRETBYTES")
	writeBinary(t, filepath.Join(src, "talks", "meeting.flac"), "fLaC")
	seedDocStore(t, srv, "src",
		docSeed{source: "reports/q3.pdf", size: 20, passages: pdfPassages()},
		docSeed{source: "talks/meeting.flac", size: 10, passages: []store.NewPassage{
			{Text: "first line of the call\nsecond line mentions the budget\nthird line closes it", Meta: `{"extractor":"multimodal","media_type":"audio"}`},
		}},
	)

	// Relative and absolute paths both reach the extracted text.
	for _, p := range []string{"reports/q3.pdf", filepath.Join(src, "reports", "q3.pdf")} {
		text, isErr := callRead(t, srv, map[string]any{"path": p})
		if isErr {
			t.Fatalf("read %q failed: %s", p, text)
		}
		if strings.Contains(text, "%PDF") || strings.Contains(text, "SECRETBYTES") || strings.ContainsRune(text, 0) {
			t.Fatalf("raw bytes returned for %q: %q", p, text)
		}
		for _, want := range []string{"Revenue grew by eleven percent", "## Outlook", "quetta caveats", "extracted text", "document plugin"} {
			if !strings.Contains(text, want) {
				t.Errorf("read %q lacks %q:\n%s", p, want, text)
			}
		}
	}

	// map = headings with line numbers.
	text, isErr := callRead(t, srv, map[string]any{"path": "reports/q3.pdf", "mode": "map"})
	if isErr || !strings.Contains(text, "## Totals") || strings.Contains(text, "Revenue grew") {
		t.Errorf("map mode = %q", text)
	}
	// Source-only modes show the outline too.
	if text, isErr := callRead(t, srv, map[string]any{"path": "reports/q3.pdf", "mode": "signatures"}); isErr || !strings.Contains(text, "## Outlook") {
		t.Errorf("signatures mode = %q", text)
	}

	// lines and task work on the extracted text of a recording.
	text, isErr = callRead(t, srv, map[string]any{"path": "talks/meeting.flac", "mode": "lines", "lines": "2:2"})
	if isErr || !strings.Contains(text, "second line mentions the budget") || strings.Contains(text, "first line of the call") {
		t.Errorf("lines mode = %q", text)
	}
	text, isErr = callRead(t, srv, map[string]any{"path": "talks/meeting.flac", "mode": "task", "query": "budget"})
	if isErr || !strings.Contains(text, "budget") || !strings.Contains(text, "speech-to-text") {
		t.Errorf("task mode = %q", text)
	}
	if text, isErr := callRead(t, srv, map[string]any{"path": "talks/meeting.flac", "mode": "diff"}); !isErr {
		t.Errorf("diff mode on a document must fail, got %q", text)
	}
}

func TestReadTool_BinaryWithoutTextIsAnError(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "unindexed.pdf"), "%PDF-1.4 SECRETBYTES")
	writeBinary(t, filepath.Join(src, "blank.pdf"), "%PDF-1.4 SECRETBYTES")
	writeBinary(t, filepath.Join(src, "tool.bin"), "ELF")
	seedDocStore(t, srv, "src", docSeed{source: "blank.pdf", size: 5}) // a files row, no passages

	text, isErr := callRead(t, srv, map[string]any{"path": "unindexed.pdf"})
	if !isErr || strings.Contains(text, "SECRETBYTES") {
		t.Fatalf("unindexed pdf: err=%v %q", isErr, text)
	}
	for _, want := range []string{"no extracted text", "not indexed yet", `gleann_sync`, `files=["unindexed.pdf"]`, "gleann_search"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q: %s", want, text)
		}
	}
	text, isErr = callRead(t, srv, map[string]any{"path": "blank.pdf"})
	if !isErr || !strings.Contains(text, "produced no text") || strings.Contains(text, "SECRETBYTES") {
		t.Errorf("blank pdf: err=%v %q", isErr, text)
	}
	// A binary that is not a convertible type is refused without a sync hint.
	text, isErr = callRead(t, srv, map[string]any{"path": "tool.bin"})
	if !isErr || strings.Contains(text, "ELF") || strings.Contains(text, "call gleann_sync") {
		t.Errorf("plain binary: err=%v %q", isErr, text)
	}
}

func TestReadTool_BinaryInIndexWithoutStoreIsNotRaw(t *testing.T) {
	// serverWithSource has meta only: no record store at all (an index of an
	// older format behaves the same). The file must still not be read raw.
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF-1.4 SECRETBYTES")
	text, isErr := callRead(t, srv, map[string]any{"path": "a.pdf"})
	if !isErr || strings.Contains(text, "SECRETBYTES") {
		t.Fatalf("err=%v %q", isErr, text)
	}
}

func TestReadTool_TextFilesStayOnDisk(t *testing.T) {
	srv, src := serverWithSource(t)
	md := "# Title\n\nbody paragraph straight from disk\n"
	txt := "plain text, not converted\n"
	for name, body := range map[string]string{"guide.md": md, "notes.txt": txt} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Both are indexed with the extractor keys a native read stamps on them;
	// the index text must not replace the file.
	seedDocStore(t, srv, "src",
		docSeed{source: "guide.md", passages: []store.NewPassage{{Text: "# Title\n\nINDEX COPY", Meta: `{"extractor":"native","doc_format":"md"}`}}},
		docSeed{source: "notes.txt", passages: []store.NewPassage{{Text: "INDEX COPY", Meta: `{"extractor":"native"}`}}},
	)
	for name, body := range map[string]string{"guide.md": md, "notes.txt": txt} {
		text, isErr := callRead(t, srv, map[string]any{"path": name, "mode": "full"})
		if isErr || strings.Contains(text, "INDEX COPY") || !strings.HasSuffix(text, body) {
			t.Errorf("%s: err=%v %q", name, isErr, text)
		}
	}
}

func TestReadTool_LongDocumentIsCappedWithContinueHint(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "big.pdf"), "%PDF")
	var ps []store.NewPassage
	for i := 0; i < 400; i++ {
		ps = append(ps, store.NewPassage{Text: fmt.Sprintf("line number %d of a long scanned document with filler words to take up tokens", i), Meta: `{"extractor":"plugin"}`})
	}
	seedDocStore(t, srv, "src", docSeed{source: "big.pdf", passages: ps})

	text, isErr := callRead(t, srv, map[string]any{"path": "big.pdf", "mode": "full"})
	if isErr || !strings.Contains(text, "[truncated: showing lines 1-") || !strings.Contains(text, "mode=lines lines='") {
		t.Fatalf("no continue hint: err=%v tail=%q", isErr, text[max(0, len(text)-300):])
	}
	if gleann.EstimateTokens(text) > docReadBudgetTokens+400 {
		t.Errorf("reply is %d tokens, over the budget", gleann.EstimateTokens(text))
	}
	// auto behaves like full for a document; the hinted range can be read.
	if text, _ := callRead(t, srv, map[string]any{"path": "big.pdf"}); !strings.Contains(text, "[truncated") {
		t.Error("auto mode did not cap")
	}
	text, isErr = callRead(t, srv, map[string]any{"path": "big.pdf", "mode": "lines", "lines": "300:302"})
	if isErr || !strings.Contains(text, "line number 150 of") || strings.Contains(text, "truncated") {
		t.Errorf("continuation = %q", text)
	}
}

func TestReadTool_DocumentPathContainment(t *testing.T) {
	srv, src := serverWithSource(t)
	outside := t.TempDir()
	writeBinary(t, filepath.Join(outside, "secret.pdf"), "%PDF OUTSIDE")
	writeBinary(t, filepath.Join(src, "ok.pdf"), "%PDF")
	// The index (wrongly) names a source that resolves outside through "..":
	// a path that leaves the source dir must be refused whatever the index holds.
	seedDocStore(t, srv, "src",
		docSeed{source: "ok.pdf", passages: []store.NewPassage{{Text: "inside text", Meta: `{"extractor":"plugin"}`}}},
		docSeed{source: "../secret.pdf", passages: []store.NewPassage{{Text: "OUTSIDE TEXT", Meta: `{"extractor":"plugin"}`}}},
	)
	paths := []string{
		filepath.Join(outside, "secret.pdf"),
		"../secret.pdf",
		filepath.Join(src, "..", filepath.Base(outside), "secret.pdf"),
	}
	if err := os.Symlink(filepath.Join(outside, "secret.pdf"), filepath.Join(src, "link.pdf")); err == nil {
		paths = append(paths, "link.pdf")
	}
	for _, p := range paths {
		text, isErr := callRead(t, srv, map[string]any{"path": p})
		if !isErr || strings.Contains(text, "OUTSIDE") {
			t.Errorf("path %q was served: err=%v %q", p, isErr, text)
		}
	}
	if text, isErr := callRead(t, srv, map[string]any{"path": "ok.pdf"}); isErr || !strings.Contains(text, "inside text") {
		t.Errorf("inside read: %v %q", isErr, text)
	}
}

func TestReadTool_HiddenIndexDocumentsAreNotServed(t *testing.T) {
	srv, src := serverWithSource(t)
	hidden := false
	meta, _ := json.Marshal(gleann.IndexMeta{Name: "src", SourceDir: src, MCPExposed: &hidden})
	if err := os.WriteFile(filepath.Join(srv.config.IndexDir, "src", "src.meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	writeBinary(t, filepath.Join(src, "p.pdf"), "%PDF")
	seedDocStore(t, srv, "src", docSeed{source: "p.pdf", passages: []store.NewPassage{{Text: "HIDDEN TEXT", Meta: `{"extractor":"plugin"}`}}})
	text, isErr := callRead(t, srv, map[string]any{"path": filepath.Join(src, "p.pdf")})
	if !isErr || strings.Contains(text, "HIDDEN TEXT") {
		t.Errorf("private index served: err=%v %q", isErr, text)
	}
}

func TestReadFullDocument_BinaryServesTextNeverBytes(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF SECRETBYTES")
	writeBinary(t, filepath.Join(src, "b.pdf"), "%PDF SECRETBYTES")
	seedDocStore(t, srv, "src", docSeed{source: "a.pdf", passages: pdfPassages()})

	call := func(vpath string) (string, bool) {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"index": "src", "vpath": vpath}
		res, err := srv.handleReadFullDocument(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(mcp.TextContent).Text, res.IsError
	}
	text, isErr := call("a.pdf")
	if isErr || !strings.Contains(text, "Revenue grew") || strings.Contains(text, "SECRETBYTES") {
		t.Errorf("a.pdf: err=%v %q", isErr, text)
	}
	text, isErr = call("b.pdf")
	if !isErr || strings.Contains(text, "SECRETBYTES") || !strings.Contains(text, "no extracted text") {
		t.Errorf("b.pdf: err=%v %q", isErr, text)
	}
}

func callDocInfo(t *testing.T, srv *Server, args map[string]any) (string, bool) {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	res, err := srv.handleDocInfo(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(mcp.TextContent).Text, res.IsError
}

func TestDocInfo_OneDocument(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "reports", "q3.pdf"), "%PDF")
	writeBinary(t, filepath.Join(src, "talks", "old.flac"), "fLaC")
	if err := os.WriteFile(filepath.Join(src, "notes.md"), []byte("# n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(src, "reports", "q3.pdf"))
	seedDocStore(t, srv, "src",
		docSeed{source: "reports/q3.pdf", size: st.Size(), passages: []store.NewPassage{
			{Text: "# T\n\nbody of the report with enough words", Meta: `{"extractor":"plugin","plugin":"docs","plugin_version":"0.3.1","page_count":7,"doc_title":"Q3 report","doc_format":"pdf"}`}}},
		// Indexed by an older gleann: no extractor key.
		docSeed{source: "talks/old.flac", size: 4, passages: []store.NewPassage{{Text: "words", Meta: `{}`}}},
	)

	text, isErr := callDocInfo(t, srv, map[string]any{"path": "reports/q3.pdf"})
	if isErr {
		t.Fatal(text)
	}
	for _, want := range []string{"source: reports/q3.pdf", "type: pdf (pdf)", "1 passages", "document plugin conversion", "plugin: docs 0.3.1", "pages: 7", "title: Q3 report"} {
		if !strings.Contains(text, want) {
			t.Errorf("info lacks %q:\n%s", want, text)
		}
	}
	// The manifest size was seeded to match, mtime is unknown: up to date or stale
	// is decided by the size, so change the file and ask again.
	writeBinary(t, filepath.Join(src, "reports", "q3.pdf"), "%PDF with more bytes now")
	text, _ = callDocInfo(t, srv, map[string]any{"path": "reports/q3.pdf"})
	if !strings.Contains(text, "status: stale") || !strings.Contains(text, `gleann_sync with index="src" and files=["reports/q3.pdf"]`) {
		t.Errorf("stale file not reported:\n%s", text)
	}

	// An index without the new keys reports unknown, not a guess.
	text, _ = callDocInfo(t, srv, map[string]any{"path": "talks/old.flac"})
	if !strings.Contains(text, "speech-to-text (inferred from the file type)") || !strings.Contains(text, "extractor: unknown") || !strings.Contains(text, "not recorded") {
		t.Errorf("old-index info:\n%s", text)
	}

	// A plain file that is not indexed.
	text, _ = callDocInfo(t, srv, map[string]any{"path": "notes.md"})
	if !strings.Contains(text, "indexed: no") || !strings.Contains(text, "gleann_read") {
		t.Errorf("plain file info:\n%s", text)
	}
	// A convertible file that is not indexed gets the trigger hint.
	writeBinary(t, filepath.Join(src, "new.docx"), "PK")
	text, _ = callDocInfo(t, srv, map[string]any{"path": "new.docx"})
	if !strings.Contains(text, "indexed: no") || !strings.Contains(text, `files=["new.docx"]`) {
		t.Errorf("unindexed docx info:\n%s", text)
	}
	// JSON form.
	text, _ = callDocInfo(t, srv, map[string]any{"path": "talks/old.flac", "format": "json"})
	var got struct {
		Index    string
		Indexed  bool
		Document struct{ Source, Method string }
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || !got.Indexed || got.Document.Source != "talks/old.flac" {
		t.Errorf("json info: %v %s", err, text)
	}
	// Outside every index: refused in plain words.
	other := filepath.Join(t.TempDir(), "x.pdf")
	writeBinary(t, other, "%PDF")
	text, isErr = callDocInfo(t, srv, map[string]any{"path": other})
	if !isErr || !strings.Contains(text, "not inside the source directory") {
		t.Errorf("outside path: err=%v %s", isErr, text)
	}
}

func TestDocInfo_Listing(t *testing.T) {
	srv, src := serverWithSource(t)
	var docs []docSeed
	for i := 0; i < 5; i++ {
		name := fmt.Sprintf("scans/s%d.pdf", i)
		writeBinary(t, filepath.Join(src, name), "%PDF")
		docs = append(docs, docSeed{source: name, size: 5, passages: []store.NewPassage{{Text: "t", Meta: `{"extractor":"plugin"}`}}})
	}
	docs = append(docs,
		docSeed{source: "talks/a.flac", size: 5, passages: []store.NewPassage{{Text: "t", Meta: `{"extractor":"multimodal","media_type":"audio"}`}}},
		docSeed{source: "notes.md", passages: []store.NewPassage{{Text: "t", Meta: `{}`}}},
	)
	seedDocStore(t, srv, "src", docs...)

	// Without index and from an unrelated workspace, doc_info must not leak src.
	if _, isErr := callDocInfo(t, srv, map[string]any{}); !isErr {
		t.Errorf("expected error when index is omitted from an unrelated workspace")
	}
	text, isErr := callDocInfo(t, srv, map[string]any{"index": "src"})
	if isErr || !strings.Contains(text, "6 total") || strings.Contains(text, "notes.md") {
		t.Errorf("default listing:\n%s", text)
	}
	text, _ = callDocInfo(t, srv, map[string]any{"index": "src", "type": "audio"})
	if !strings.Contains(text, "1 total") || !strings.Contains(text, "talks/a.flac") || !strings.Contains(text, "speech-to-text") {
		t.Errorf("audio listing:\n%s", text)
	}
	text, _ = callDocInfo(t, srv, map[string]any{"index": "src", "prefix": "scans/", "limit": float64(2)})
	if !strings.Contains(text, "5 total, showing 1-2") || !strings.Contains(text, "offset=2") || strings.Contains(text, "s2.pdf") {
		t.Errorf("page 1:\n%s", text)
	}
	text, _ = callDocInfo(t, srv, map[string]any{"index": "src", "prefix": "scans/", "limit": float64(2), "offset": float64(4)})
	if !strings.Contains(text, "showing 5-5") || strings.Contains(text, "More:") || !strings.Contains(text, "s4.pdf") {
		t.Errorf("last page:\n%s", text)
	}
	text, _ = callDocInfo(t, srv, map[string]any{"index": "src", "type": "all", "format": "json"})
	var got struct {
		Total     int
		Documents []struct{ Source string }
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || got.Total != 7 || len(got.Documents) != 7 {
		t.Errorf("json listing: %v %s", err, text)
	}
	if text, isErr := callDocInfo(t, srv, map[string]any{"limit": float64(5000)}); !isErr {
		t.Errorf("oversize limit accepted: %s", text)
	}
	// An index name that does not exist, and one that is private.
	if _, isErr := callDocInfo(t, srv, map[string]any{"index": "nope"}); !isErr {
		t.Error("unknown index accepted")
	}
}

func TestDocInfo_PrivateIndexRefused(t *testing.T) {
	srv, src := serverWithSource(t)
	hidden := false
	meta, _ := json.Marshal(gleann.IndexMeta{Name: "src", SourceDir: src, MCPExposed: &hidden})
	if err := os.WriteFile(filepath.Join(srv.config.IndexDir, "src", "src.meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	seedDocStore(t, srv, "src", docSeed{source: "a.pdf", passages: []store.NewPassage{{Text: "SECRET", Meta: `{}`}}})
	for _, args := range []map[string]any{{"index": "src"}, {"index": "src", "path": "a.pdf"}} {
		text, isErr := callDocInfo(t, srv, args)
		if !isErr || !strings.Contains(text, "access denied") {
			t.Errorf("args %v: err=%v %q", args, isErr, text)
		}
	}
}

func TestInstructionsMentionDocuments(t *testing.T) {
	core := serverInstructionsWithDocs("core", "docs: 92 pdf, 14 audio")
	for _, want := range []string{"PDFs, scanned pages", "recordings", "gleann_doc_info", "gleann_read (never the raw file)", "gleann_sync with files=[path]", "Converted documents in the configured indexes: docs: 92 pdf, 14 audio."} {
		if !strings.Contains(core, want) {
			t.Errorf("core instructions lack %q:\n%s", want, core)
		}
	}
	// Without documents in any index the generic sentence stays, the count line goes.
	if bare := serverInstructionsFor("core"); !strings.Contains(bare, "PDFs, scanned pages") || strings.Contains(bare, "Converted documents in") {
		t.Errorf("bare instructions:\n%s", bare)
	}
	// A profile without gleann_doc_info must not name it.
	if custom := serverInstructionsFor("search,read"); strings.Contains(custom, "gleann_doc_info") {
		t.Errorf("custom profile names an unregistered tool:\n%s", custom)
	}
}

func TestDocumentSummary(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF")
	seedDocStore(t, srv, "src",
		docSeed{source: "a.pdf", passages: []store.NewPassage{{Text: "t", Meta: `{}`}}},
		docSeed{source: "b.flac", passages: []store.NewPassage{{Text: "t", Meta: `{}`}}},
		docSeed{source: "c.flac"}, // no text: not counted
	)
	// The instructions of a client pinned to one index leave the counts out.
	docSrv := NewServer(Config{IndexDir: srv.config.IndexDir, EmbeddingProvider: "mock"})
	defer docSrv.Close()
	ts := httptest.NewServer(docSrv.HTTPHandler())
	defer ts.Close()
	for _, h := range []map[string]string{nil, {"X-Gleann-Target": "other"}} {
		_, body := mustPostMCP(t, ts.URL+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, h)
		if strings.Contains(body, "src: 1 pdf") != (h == nil) || !strings.Contains(body, "gleann_search") {
			t.Errorf("instructions with %v: %s", h, body)
		}
	}
	if got := documentSummary(srv.config.IndexDir); got != "src: 1 pdf, 1 audio" {
		t.Errorf("summary = %q", got)
	}
	if got := documentSummary(t.TempDir()); got != "" {
		t.Errorf("empty dir summary = %q", got)
	}
}

func TestReadResource_DocumentServesExtractedText(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF SECRETBYTES")
	seedDocStore(t, srv, "src", docSeed{source: "a.pdf", passages: pdfPassages()})
	req := mcp.ReadResourceRequest{}
	req.Params.URI = "gleann://src/a.pdf"
	res, err := srv.handleReadResource(context.Background(), req)
	if err != nil || len(res) != 1 {
		t.Fatalf("resource: %v %v", err, res)
	}
	text := res[0].(mcp.TextResourceContents).Text
	if !strings.Contains(text, "Revenue grew") || strings.Contains(text, "SECRETBYTES") {
		t.Errorf("resource text = %q", text)
	}
}

// A document read as the builder stores it: real chunker output, with the
// source and chunk_index out of the metadata. Every heading and sentence once.
func TestReadTool_MultiChunkDocumentReadsOnce(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "book.pdf"), "%PDF")
	var md strings.Builder
	for sec := 0; sec < 3; sec++ {
		fmt.Fprintf(&md, "# Part %d\n\n", sec)
		for i := 0; i < 50; i++ {
			fmt.Fprintf(&md, "Part %d sentence %d states fact %d. ", sec, i, i*17+sec)
			if i%5 == 4 {
				md.WriteString("\n\n")
			}
		}
		md.WriteString("\n\n")
	}
	var ps []store.NewPassage
	for _, ch := range chunking.NewMarkdownChunker(60, 12).ChunkMarkdown(md.String(), "book.pdf") {
		m := map[string]any{}
		for k, v := range ch.Metadata {
			if k != "source" && k != "chunk_index" {
				m[k] = v
			}
		}
		meta, _ := json.Marshal(m)
		ps = append(ps, store.NewPassage{Text: ch.Text, Meta: string(meta)})
	}
	if len(ps) < 6 {
		t.Fatalf("only %d chunks", len(ps))
	}
	seedDocStore(t, srv, "src", docSeed{source: "book.pdf", passages: ps})
	text, isErr := callRead(t, srv, map[string]any{"path": "book.pdf", "max_lines": float64(100000)})
	if isErr {
		t.Fatal(text)
	}
	for sec := 0; sec < 3; sec++ {
		if c := strings.Count(text, fmt.Sprintf("# Part %d\n", sec)); c != 1 {
			t.Errorf("heading Part %d appears %d times", sec, c)
		}
		for i := 0; i < 50; i++ {
			if c := strings.Count(text, fmt.Sprintf("Part %d sentence %d states", sec, i)); c != 1 {
				t.Fatalf("sentence %d of part %d appears %d times", i, sec, c)
			}
		}
	}
}

func TestReadTool_TextAndUTF16StayReadable(t *testing.T) {
	srv, src := serverWithSource(t)
	u16 := []byte{0xff, 0xfe, 'h', 0, 'i', 0, ' ', 0, 'u', 0, '1', 0, '6', 0}
	if err := os.WriteFile(filepath.Join(src, "reg.txt"), u16, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reg.txt"} {
		text, isErr := callRead(t, srv, map[string]any{"path": name, "mode": "full"})
		if isErr || strings.Contains(text, "no extracted text") {
			t.Errorf("%s: err=%v %q", name, isErr, text)
		}
	}
}

func TestReadTool_SymlinkNameInsideSourceDir(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "real.pdf"), "%PDF")
	if err := os.Symlink(filepath.Join(src, "real.pdf"), filepath.Join(src, "alias.pdf")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// Indexed under the link's own name, as a walk records it.
	seedDocStore(t, srv, "src", docSeed{source: "alias.pdf", passages: []store.NewPassage{{Text: "text under the alias name", Meta: `{"extractor":"plugin"}`}}})
	text, isErr := callRead(t, srv, map[string]any{"path": "alias.pdf"})
	if isErr || !strings.Contains(text, "text under the alias name") {
		t.Errorf("alias read: err=%v %q", isErr, text)
	}
	if info, isErr := callDocInfo(t, srv, map[string]any{"path": "alias.pdf"}); isErr || !strings.Contains(info, "source: alias.pdf") {
		t.Errorf("alias info: err=%v %q", isErr, info)
	}
}

func TestReadTool_MapHonoursMaxLines(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "m.pdf"), "%PDF")
	var ps []store.NewPassage
	for i := 0; i < 20; i++ {
		ps = append(ps, store.NewPassage{
			Text: fmt.Sprintf("# Doc > ## Sec%d\n\nbody %d of the section with some words", i, i),
			Meta: fmt.Sprintf(`{"extractor":"plugin","section_id":"s%d","section_path":"Doc > Sec%d","section_title":"Sec%d","heading_level":2}`, i, i, i)})
	}
	seedDocStore(t, srv, "src", docSeed{source: "m.pdf", passages: ps})
	text, isErr := callRead(t, srv, map[string]any{"path": "m.pdf", "mode": "map", "max_lines": float64(3)})
	if isErr || strings.Count(text, "## Sec") != 3 || !strings.Contains(text, "omitted") {
		t.Errorf("map with max_lines: err=%v %q", isErr, text)
	}
}

func TestReadResource_TextSourceKeepsPassageJoin(t *testing.T) {
	srv, src := serverWithSource(t)
	if err := os.WriteFile(filepath.Join(src, "g.md"), []byte("# G\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedDocStore(t, srv, "src", docSeed{source: "g.md", passages: []store.NewPassage{{Text: "# G\n\nbody", Meta: `{"section_id":"s0","section_path":"G","section_title":"G"}`}}})
	// A text file is not served as assembled document text (the stored
	// breadcrumb stays): the resource falls through to the old passage join,
	// which needs a loadable index, so here it errors rather than reassembles.
	req := mcp.ReadResourceRequest{}
	req.Params.URI = "gleann://src/g.md"
	res, err := srv.handleReadResource(context.Background(), req)
	if err == nil && len(res) == 1 {
		if txt := res[0].(mcp.TextResourceContents).Text; !strings.Contains(txt, "# G\n\nbody") {
			t.Errorf("text source reassembled: %q", txt)
		}
	}
}

func TestInstructions_CountDoesNotDelayStartup(t *testing.T) {
	srv, _ := serverWithSource(t)
	seedDocStore(t, srv, "src", docSeed{source: "a.pdf", passages: []store.NewPassage{{Text: "t", Meta: `{}`}}})
	st, err := store.Open(filepath.Join(srv.config.IndexDir, "src", "src.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriterDB().Exec(`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < 20000)
INSERT INTO files (path, size, mtime_ns, hash, graph_hash, graph_dirty, indexed_at)
SELECT 'src/f' || x || '.go', 1, 1, '', NULL, 0, 1 FROM c`); err != nil {
		st.Close()
		t.Fatal(err)
	}
	st.Close()

	start := time.Now()
	// Either the count made it inside the budget or it is left out; a slow
	// (race-instrumented) machine may legitimately do the latter.
	got := documentSummary(srv.config.IndexDir)
	if got != "src: 1 pdf" && got != "" {
		t.Errorf("summary = %q", got)
	}
	if d := time.Since(start); d > documentSummaryBudget+time.Second {
		t.Errorf("summary took %v", d)
	}
	// A context that is already over cancels the scan before it returns.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gleann.StoredDocumentCounts(ctx, srv.config.IndexDir, "src"); err == nil {
		t.Error("an expired context must end the count with an error")
	}
	// A budget that is already over leaves the count out and returns at once.
	start = time.Now()
	if got := documentSummaryWithin(srv.config.IndexDir, time.Nanosecond); got != "" {
		t.Errorf("late summary = %q, want none", got)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("late summary took %v", d)
	}
}

// The same relative path can exist in the working directory and in the source
// directory of an index: naming the index has to decide which one is read.
func TestReadTool_IndexChoosesTheFile(t *testing.T) {
	srv, src := serverWithSource(t)
	cwd := t.TempDir()
	t.Chdir(cwd)
	for dir, body := range map[string]string{cwd: "from the working directory\n", src: "from the index\n"} {
		if err := os.WriteFile(filepath.Join(dir, "same.txt"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, isErr := callRead(t, srv, map[string]any{"path": "same.txt", "mode": "full", "index": "src"})
	if isErr || !strings.Contains(text, "from the index") {
		t.Errorf("index src: err=%v %q", isErr, text)
	}
	if text, isErr = callRead(t, srv, map[string]any{"path": "same.txt", "mode": "full", "index": "nosuch"}); !isErr {
		t.Errorf("unknown index was ignored: %q", text)
	}
	if text, isErr = callRead(t, srv, map[string]any{"path": "missing.txt", "index": "src"}); !isErr || !strings.Contains(text, `"src"`) {
		t.Errorf("missing file: err=%v %q", isErr, text)
	}
}

// A PDF of the current project whose text is not in the index is said to have
// none; the text of a PDF of the same path in another index is not its text.
func TestReadTool_NoTextFromAnotherProject(t *testing.T) {
	srv, src := serverWithSource(t)
	other := t.TempDir()
	for _, dir := range []string{src, other} {
		writeBinary(t, filepath.Join(dir, "report.pdf"), "%PDF-1.4")
	}
	seedDocStore(t, srv, "src")
	seedDocStore(t, srv, "zother", docSeed{source: "report.pdf", size: 14, passages: pdfPassages()})
	meta := fmt.Sprintf(`{"name":"zother","source_dir":%q}`, other)
	if err := os.WriteFile(filepath.Join(srv.config.IndexDir, "zother", "zother.meta.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GLEANN_INDEX", "src")
	if text, isErr := callRead(t, srv, map[string]any{"path": "report.pdf"}); !isErr || strings.Contains(text, "Revenue") {
		t.Errorf("err=%v %q", isErr, text)
	}
	if text, isErr := callRead(t, srv, map[string]any{"path": "report.pdf", "index": "zother"}); isErr || !strings.Contains(text, "Revenue") {
		t.Errorf("named index: err=%v %q", isErr, text)
	}
}
