package gleann

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/modules/chunking"
)

// seedDocIndex builds a format-2 index "idx" holding a scanned PDF (plugin
// metadata), an old-style office file without extractor metadata, a recording,
// a plain markdown file and a PDF whose conversion produced no text.
func seedDocIndex(t *testing.T) string {
	t.Helper()
	base := filepath.Join(t.TempDir(), "idx", "idx")
	sp := testPassageStore(base)
	t.Cleanup(func() { sp.Close() })
	ctx := context.Background()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixNano()
	apply := func(src string, size int64, ps ...store.NewPassage) {
		t.Helper()
		if _, err := sp.st.ApplySource(ctx, store.SourceDelta{
			Source:   src,
			File:     store.FileRow{Path: src, Size: size, IndexedAt: at},
			Passages: ps,
		}); err != nil {
			t.Fatal(err)
		}
	}
	apply("reports/scan_1.pdf", 4096,
		store.NewPassage{Text: "# Annual > ## Totals\n\nRevenue was 10 million units in the whole year.", Meta: `{"extractor":"plugin","plugin":"docs","plugin_version":"0.3.1","page_count":3,"doc_title":"Annual","doc_format":"pdf","section_id":"s1","section_path":"Annual > Totals","chunk_index":0}`},
		store.NewPassage{Text: "# Annual > ## Totals\n\nunits in the whole year. Costs fell by two percent overall.", Meta: `{"extractor":"plugin","doc_format":"pdf","section_id":"s1","section_path":"Annual > Totals","chunk_index":1}`},
	)
	apply("reports/old.docx", 100, store.NewPassage{Text: "legacy body", Meta: `{"doc_format":"docx","doc_title":"Legacy"}`})
	apply("talks/meeting.flac", 9000, store.NewPassage{Text: "hello this is the transcript", Meta: `{"extractor":"multimodal","media_type":"audio"}`})
	apply("notes/50%_done.md", 10, store.NewPassage{Text: "plain", Meta: `{}`})
	apply("blank.pdf", 7)
	return filepath.Dir(filepath.Dir(base))
}

func TestAssembleDocumentText(t *testing.T) {
	ps := []store.Passage{
		{ChunkNo: 0, Text: "# A > ## B\n\nThe first chunk ends with a long overlapping sentence here.", Meta: `{"section_id":"s1","section_path":"A > B","section_title":"B","heading_level":2}`},
		{ChunkNo: 1, Text: "# A > ## B\n\nlong overlapping sentence here. Then more text follows.", Meta: `{"section_id":"s1","section_path":"A > B","section_title":"B","heading_level":2}`},
		{ChunkNo: 2, Text: "# A > ## C\n\nOther section.", Meta: `{"section_id":"s2","section_path":"A > C","section_title":"C","heading_level":2}`},
		{ChunkNo: 3, Text: "page two text", Meta: `{"page":2}`},
	}
	got := AssembleDocumentText(ps)
	want := "## B\n\nThe first chunk ends with a long overlapping sentence here.\nThen more text follows.\n\n## C\n\nOther section.\n\n--- Page 2 ---\n\npage two text"
	if got != want {
		t.Fatalf("assembled text mismatch\n got: %q\nwant: %q", got, want)
	}
	if strings.Count(got, "overlapping") != 1 {
		t.Errorf("overlap not trimmed: %q", got)
	}
	// A single passage (a transcript) comes back whole.
	if got := AssembleDocumentText([]store.Passage{{Text: "just words", Meta: `{}`}}); got != "just words" {
		t.Errorf("single passage = %q", got)
	}
	if got := AssembleDocumentText(nil); got != "" {
		t.Errorf("no passages = %q", got)
	}
}

func TestDocumentOutline(t *testing.T) {
	out := DocumentOutline("## B\n\ntext\n--- Page 2 ---\nx")
	if !strings.Contains(out, "1: ## B") || !strings.Contains(out, "4: --- Page 2 ---") {
		t.Errorf("outline = %q", out)
	}
	if !strings.Contains(DocumentOutline("flat text"), "no headings") {
		t.Error("flat text outline")
	}
}

func TestIsBinaryFilePDFMagicHeader(t *testing.T) {
	f := filepath.Join(t.TempDir(), "extensionless_pdf")
	if err := os.WriteFile(f, []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin, err := IsBinaryFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if !bin {
		t.Fatal("expected extensionless %PDF- file without NUL bytes to be detected as binary")
	}
}

func TestBuildPassagesPersistsSourceDir(t *testing.T) {
	cfg := DefaultConfig()
	cfg.IndexDir = t.TempDir()
	srcDir := t.TempDir()
	b, err := NewBuilder(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.SetSourceDir(srcDir)
	items := []Item{{Text: "hello world", Metadata: map[string]any{"source": "a.txt"}}}
	if _, err := b.BuildPassages("partial", items); err != nil {
		t.Fatal(err)
	}
	meta, err := GetIndexMeta(cfg.IndexDir, "partial")
	if err != nil {
		t.Fatal(err)
	}
	if meta.SourceDir != srcDir {
		t.Fatalf("meta.SourceDir = %q, want %q", meta.SourceDir, srcDir)
	}
}

func TestStoredDocumentInfo(t *testing.T) {
	dir := seedDocIndex(t)
	ctx := context.Background()

	info, ok, err := StoredDocumentInfo(ctx, dir, "idx", "reports/scan_1.pdf")
	if err != nil || !ok {
		t.Fatalf("info: ok=%v err=%v", ok, err)
	}
	if info.Type != "pdf" || info.Category != "pdf" || info.Passages != 2 || info.Pages != 3 ||
		info.Plugin != "docs" || info.PluginVersion != "0.3.1" || info.Title != "Annual" ||
		info.SizeBytes != 4096 || info.IndexedAt != "2026-01-02T03:04:05Z" || !info.HasText {
		t.Errorf("converted pdf info = %+v", info)
	}
	if !strings.Contains(info.Method, "plugin") {
		t.Errorf("method = %q", info.Method)
	}

	// An index written before the extractor keys existed: no claim beyond the type.
	old, _, _ := StoredDocumentInfo(ctx, dir, "idx", "reports/old.docx")
	if old.Extractor != "" || old.Method != "document conversion (extractor not recorded)" || old.Pages != 0 {
		t.Errorf("old-meta info = %+v", old)
	}
	audio, _, _ := StoredDocumentInfo(ctx, dir, "idx", "talks/meeting.flac")
	if audio.Method != "speech-to-text" || audio.MediaType != "audio" {
		t.Errorf("audio info = %+v", audio)
	}
	plain, _, _ := StoredDocumentInfo(ctx, dir, "idx", "notes/50%_done.md")
	if plain.Method != "plain text" || plain.Category != "" {
		t.Errorf("plain info = %+v", plain)
	}
	blank, ok, _ := StoredDocumentInfo(ctx, dir, "idx", "blank.pdf")
	if !ok || !blank.Indexed || blank.HasText || !strings.HasPrefix(blank.Method, "none") {
		t.Errorf("no-text info = %+v ok=%v", blank, ok)
	}
	if _, ok, _ := StoredDocumentInfo(ctx, dir, "idx", "nope.pdf"); ok {
		t.Error("unknown source reported as found")
	}
}

func TestStoredDocumentText(t *testing.T) {
	dir := seedDocIndex(t)
	text, info, found, err := StoredDocumentText(context.Background(), dir, "idx", "reports/scan_1.pdf")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if strings.Count(text, "whole year.") != 1 || !strings.Contains(text, "Costs fell") || !strings.HasPrefix(text, "## Totals") {
		t.Errorf("text = %q", text)
	}
	if info.Passages != 2 {
		t.Errorf("info = %+v", info)
	}
	if _, _, found, _ := StoredDocumentText(context.Background(), dir, "idx", "blank.pdf"); found {
		t.Error("a file without passages has no text")
	}
}

func TestListStoredDocuments(t *testing.T) {
	dir := seedDocIndex(t)
	ctx := context.Background()

	docs, total, err := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 || len(docs) != 4 { // md file is not a converted type
		t.Fatalf("default listing: total=%d docs=%d", total, len(docs))
	}
	var names []string
	for _, d := range docs {
		names = append(names, d.Source)
	}
	if got := strings.Join(names, ","); got != "blank.pdf,reports/old.docx,reports/scan_1.pdf,talks/meeting.flac" {
		t.Errorf("order = %s", got)
	}

	// Pagination.
	p1, total, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{}, 2, 0)
	p2, _, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{}, 2, 2)
	if total != 4 || len(p1) != 2 || len(p2) != 2 || p1[1].Source == p2[0].Source {
		t.Errorf("pages: %d %d total %d", len(p1), len(p2), total)
	}
	// Filters.
	if d, n, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{Type: "audio"}, 0, 0); n != 1 || d[0].Source != "talks/meeting.flac" {
		t.Errorf("audio filter: %d %+v", n, d)
	}
	if _, n, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{Type: ".pdf"}, 0, 0); n != 2 {
		t.Errorf("pdf filter total = %d", n)
	}
	if _, n, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{Type: "all"}, 0, 0); n != 5 {
		t.Errorf("all total = %d", n)
	}
	if _, n, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{Prefix: "reports/"}, 0, 0); n != 2 {
		t.Errorf("prefix total = %d", n)
	}
	// LIKE wildcards in a prefix are literal.
	if _, n, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{Prefix: "notes/50%_", Type: "all"}, 0, 0); n != 1 {
		t.Errorf("escaped prefix total = %d", n)
	}
	if _, n, _ := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{Prefix: "%", Type: "all"}, 0, 0); n != 0 {
		t.Errorf("percent prefix matched %d files", n)
	}
	if _, _, err := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{}, 1000, 0); err == nil {
		t.Error("oversize limit accepted")
	}
	if _, _, err := ListStoredDocuments(ctx, dir, "idx", DocumentFilter{Type: "a/b"}, 0, 0); err == nil {
		t.Error("bad type accepted")
	}
}

func TestStoredDocumentCounts(t *testing.T) {
	dir := seedDocIndex(t)
	counts, err := StoredDocumentCounts(context.Background(), dir, "idx")
	if err != nil {
		t.Fatal(err)
	}
	// blank.pdf has no passages and is not counted.
	if got := FormatDocumentCounts(counts); got != "1 pdf, 1 office, 1 audio" {
		t.Errorf("counts = %q", got)
	}
}

func TestStoredDocumentsMissingIndex(t *testing.T) {
	if _, _, err := ListStoredDocuments(context.Background(), t.TempDir(), "nope", DocumentFilter{}, 0, 0); err == nil {
		t.Fatal("missing index must be an error")
	}
}

func TestIsBinaryFile(t *testing.T) {
	d := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(d, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, tc := range map[string]struct {
		data []byte
		want bool
	}{
		"a.txt": {[]byte("hello"), false}, "b.bin": {[]byte("ab\x00cd"), true},
		"c.pdf": {[]byte("%PDF text only"), true}, "d.flac": {[]byte("fLaC"), true},
		"e.md": {[]byte("# t\n"), false},
		// UTF-16 with a BOM is text; an .rtf is converted.
		"f.txt": {[]byte{0xff, 0xfe, 'h', 0, 'i', 0}, false},
		"g.txt": {[]byte{0xfe, 0xff, 0, 'h', 0, 'i'}, false},
		"h.rtf": {[]byte(`{\rtf1 hello}`), true},
	} {
		got, err := IsBinaryFile(write(name, tc.data))
		if err != nil || got != tc.want {
			t.Errorf("%s: binary=%v err=%v, want %v", name, got, err, tc.want)
		}
	}
	if _, err := IsBinaryFile(filepath.Join(d, "missing.txt")); err == nil {
		t.Error("missing file must error")
	}
}

func TestLocateDocument(t *testing.T) {
	root := t.TempDir()
	srcDir := filepath.Join(root, "docs")
	idxDir := filepath.Join(root, "idx")
	if err := os.MkdirAll(filepath.Join(srcDir, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(idxDir, "one"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(idxDir, "one", "one.meta.json"), []byte(fmt.Sprintf(`{"name":"one","source_dir":%q}`, srcDir)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "reports", "a.pdf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"reports/a.pdf", filepath.Join(srcDir, "reports", "a.pdf")} {
		idx, src, err := LocateDocument(idxDir, "", p)
		if err != nil || idx != "one" || src != "reports/a.pdf" {
			t.Errorf("%s -> %q %q %v", p, idx, src, err)
		}
	}
	for _, p := range []string{"../x.pdf", filepath.Join(root, "other.pdf"), ""} {
		if _, _, err := LocateDocument(idxDir, "", p); err == nil {
			t.Errorf("%q located", p)
		}
	}
	if _, _, err := LocateDocument(idxDir, "missing", "reports/a.pdf"); err == nil {
		t.Error("unknown index accepted")
	}
}

// passagesFromChunker turns real chunker output into passages the way the
// builder stores them: the source and chunk_index leave the metadata
// (splitItemMeta) and the position becomes chunk_no.
func passagesFromChunker(t *testing.T, chunks []chunking.MarkdownChunk) []store.Passage {
	t.Helper()
	var ps []store.Passage
	for i, ch := range chunks {
		md := map[string]any{"source": "doc.md"}
		for k, v := range ch.Metadata {
			md[k] = v
		}
		_, meta := splitItemMeta(md)
		if strings.Contains(meta, "chunk_index") {
			t.Fatalf("stored metadata still has chunk_index: %s", meta)
		}
		ps = append(ps, store.Passage{ChunkNo: i, Text: ch.Text, Meta: meta})
	}
	return ps
}

// Reassembly against the real chunkers: no sentence may come back twice, and
// every heading once, for text with headings and for text without.
func TestAssembleDocumentText_RealChunkers(t *testing.T) {
	var flat strings.Builder
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&flat, "Sentence number %d says something unique about topic %d. ", i, i*7)
		if i%6 == 5 {
			flat.WriteString("\n\n")
		}
	}
	var headed strings.Builder
	for sec := 0; sec < 3; sec++ {
		fmt.Fprintf(&headed, "# Chapter %d\n\n", sec)
		for i := 0; i < 60; i++ {
			fmt.Fprintf(&headed, "Chapter %d sentence %d describes a distinct fact number %d. ", sec, i, i*13+sec)
			if i%5 == 4 {
				headed.WriteString("\n\n")
			}
		}
		headed.WriteString("\n\n")
	}
	for name, tc := range map[string]struct {
		text    string
		marker  string
		n       int
		headers []string
	}{
		"flat":   {flat.String(), "Sentence number %d says", 120, nil},
		"headed": {headed.String(), "sentence %d describes", 60, []string{"Chapter 0", "Chapter 1", "Chapter 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			mc := chunking.NewMarkdownChunker(60, 12)
			chunks := mc.ChunkMarkdown(tc.text, "doc.md")
			if len(chunks) < 4 {
				t.Fatalf("only %d chunks: the test text must span several chunks", len(chunks))
			}
			got := AssembleDocumentText(passagesFromChunker(t, chunks))
			if name == "flat" {
				for i := 0; i < tc.n; i++ {
					if c := strings.Count(got, fmt.Sprintf(tc.marker, i)); c != 1 {
						t.Fatalf("sentence %d appears %d times", i, c)
					}
				}
			} else {
				for sec := 0; sec < 3; sec++ {
					for i := 0; i < tc.n; i++ {
						if c := strings.Count(got, fmt.Sprintf("Chapter %d "+tc.marker, sec, i)); c != 1 {
							t.Fatalf("chapter %d sentence %d appears %d times", sec, i, c)
						}
					}
				}
			}
			for _, h := range tc.headers {
				if c := strings.Count(got, "# "+h+"\n"); c != 1 {
					t.Errorf("heading %q appears %d times", h, c)
				}
			}
		})
	}
}

// A heading that itself contains " > " is still recognised and replaced.
func TestAssembleDocumentText_HeadingWithSeparator(t *testing.T) {
	ps := []store.Passage{
		{ChunkNo: 0, Text: "# Docs > ## a > b\n\nbody text of the section", Meta: `{"section_id":"s1","section_path":"Docs > a > b","section_title":"a > b","heading_level":2}`},
	}
	got := AssembleDocumentText(ps)
	if got != "## a > b\n\nbody text of the section" {
		t.Errorf("got %q", got)
	}
}

// A transcript is one run of heading-less chunks: it reads back once.
func TestAssembleDocumentText_TranscriptRun(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 90; i++ {
		fmt.Fprintf(&sb, "Speaker said line %d about a unique matter %d. ", i, i*11)
	}
	chunks := chunking.NewMarkdownChunker(50, 10).ChunkMarkdown(sb.String(), "talk.flac")
	if len(chunks) < 3 {
		t.Fatalf("only %d chunks", len(chunks))
	}
	got := AssembleDocumentText(passagesFromChunker(t, chunks))
	for i := 0; i < 90; i++ {
		if c := strings.Count(got, fmt.Sprintf("Speaker said line %d about", i)); c != 1 {
			t.Fatalf("line %d appears %d times", i, c)
		}
	}
}

func TestIsConvertibleDocument_RTF(t *testing.T) {
	if !IsConvertibleDocument("memo.rtf") || DocumentCategory("memo.rtf") != DocCategoryOffice {
		t.Error(".rtf is converted by the document converter and counts as office")
	}
	if !IsConvertibleDocument("a.pdf") || !IsConvertibleDocument("a.docx") {
		t.Error("pdf and docx are converted documents")
	}
}

// A continuation that overlap trimming leaves mid-sentence is joined without
// a paragraph break.
func TestAssembleDocumentText_ContinuationJoin(t *testing.T) {
	ps := []store.Passage{
		{ChunkNo: 0, Text: "the quick brown fox jumps over the lazy sleeping", Meta: `{"section_id":"s1"}`},
		{ChunkNo: 1, Text: "jumps over the lazy sleeping dog and runs away", Meta: `{"section_id":"s1"}`},
	}
	got := AssembleDocumentText(ps)
	if strings.Contains(got, "\n\n") || strings.Count(got, "lazy") != 1 || !strings.HasSuffix(got, "sleeping dog and runs away") {
		t.Errorf("got %q", got)
	}
}

func TestLimitTokens(t *testing.T) {
	s := strings.Repeat("word word word word\n", 5000)
	out, note := LimitTokens(s, 100)
	if len(out) >= len(s) || out == "" || note == "" {
		t.Errorf("not limited: %d -> %d", len(s), len(out))
	}
	if got, note := LimitTokens("tiny", 100); got != "tiny" || note != "" {
		t.Error("short text must pass unchanged")
	}
}

// Large overlaps whose whitespace differs between chunks still read once.
func TestAssembleDocumentText_HighOverlap(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&sb, "Satz %d erklaert eine eigene Sache %d.  ", i, i*7)
		if i%6 == 5 {
			sb.WriteString("\n\n")
		}
	}
	for _, c := range [][2]int{{100, 60}, {256, 128}, {60, 40}} {
		chunks := chunking.NewMarkdownChunker(c[0], c[1]).ChunkMarkdown(sb.String(), "d.pdf")
		got := AssembleDocumentText(passagesFromChunker(t, chunks))
		for i := 0; i < 120; i++ {
			if n := strings.Count(got, fmt.Sprintf("Satz %d erklaert", i)); n != 1 {
				t.Fatalf("size %d overlap %d: sentence %d appears %d times", c[0], c[1], i, n)
			}
		}
	}
}

func TestTrimOverlap_Whitespace(t *testing.T) {
	rest, ok := trimOverlap("alpha beta gamma delta epsilon.  zeta eta theta", "epsilon. zeta   eta theta iota kappa")
	if !ok || rest != "iota kappa" {
		t.Errorf("rest=%q ok=%v", rest, ok)
	}
}

func TestAssembleDocumentText_PageMarkerNoTrailingSpace(t *testing.T) {
	ps := []store.Passage{
		{ChunkNo: 0, Text: "the quick brown fox jumps over the lazy sleeping", Meta: `{"section_id":"s","page":1}`},
		{ChunkNo: 1, Text: "jumps over the lazy sleeping dog and runs away", Meta: `{"section_id":"s","page":2}`},
	}
	got := AssembleDocumentText(ps)
	if strings.Contains(got, " \n") || !strings.Contains(got, "sleeping\n\n--- Page 2 ---\n\ndog and runs away") {
		t.Errorf("got %q", got)
	}
}

func TestIsStoreBusy(t *testing.T) {
	if !IsStoreBusy(fmt.Errorf("x: %w", fmt.Errorf("database is locked (5) (SQLITE_BUSY)"))) || IsStoreBusy(fmt.Errorf("no such table")) || IsStoreBusy(nil) {
		t.Error("busy detection wrong")
	}
}
