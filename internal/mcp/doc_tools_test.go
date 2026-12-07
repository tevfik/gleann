package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/store"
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
