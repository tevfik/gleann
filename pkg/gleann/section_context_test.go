package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/store"
)

const archMarkdown = "# Platform Guide\n\nTop-level intro.\n\n## Storage Engine\n\nUses SQLite WAL mode.\n\n### Compaction\n\nRuns nightly at 02:00 UTC.\n\n## Networking\n\nHTTP/2 with TLS 1.3.\n"

func archDocNodes() []graphstore.DocNode {
	const src = "docs/arch.md"
	return []graphstore.DocNode{
		{ID: "folder:docs", Type: "folder", Name: "docs"},
		{ID: "doc:docs/arch.md", Type: "document", Parent: "folder:docs", Name: "Architecture", RPath: src, Summary: "Architecture summary"},
		{ID: "doc:docs/arch.md:s0", Type: "heading", Parent: "doc:docs/arch.md", Name: "Platform Guide", Level: 1, Summary: "Top summary", StartChar: 0, EndChar: 12},
		{ID: "doc:docs/arch.md:s0.0", Type: "heading", Parent: "doc:docs/arch.md:s0", Name: "Storage Engine", Level: 2, Summary: "Storage summary", StartChar: 12, EndChar: 36},
		{ID: "doc:docs/arch.md:s0.0.0", Type: "heading", Parent: "doc:docs/arch.md:s0.0", Name: "Compaction", Level: 3, StartChar: 36, EndChar: 60},
		{ID: "doc:docs/arch.md:s0.1", Type: "heading", Parent: "doc:docs/arch.md:s0", Name: "Networking", Level: 2, StartChar: 60, EndChar: 80},
		{ID: "doc:docs/arch.md:s0:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0", Text: "Platform Guide\nTop-level intro.", StartChar: 0, EndChar: 20},
		{ID: "doc:docs/arch.md:s0.0:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0.0", Text: "Storage Engine\nUses SQLite WAL mode.", StartChar: 20, EndChar: 50},
		{ID: "doc:docs/arch.md:s0.0.0:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0.0.0", Text: "Compaction\nRuns nightly at 02:00 UTC.", StartChar: 50, EndChar: 80},
		{ID: "doc:docs/arch.md:s0.1:chunk", Type: "chunk", Parent: "doc:docs/arch.md:s0.1", Text: "Networking\nHTTP/2 with TLS 1.3.", StartChar: 80, EndChar: 110},
	}
}

func seedDocGraph(t *testing.T, dir, name, source string, nodes []graphstore.DocNode) {
	t.Helper()
	base := filepath.Join(dir, name, name)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(base+".db", store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := graphstore.New(st).ApplyDocDelta(context.Background(), graphstore.DocDelta{RPath: source, Nodes: nodes}); err != nil {
		t.Fatalf("ApplyDocDelta: %v", err)
	}
}

func TestReadIndexedSectionParityWithDisk(t *testing.T) {
	dir := t.TempDir()
	seedDocGraph(t, dir, "idx", "docs/arch.md", archDocNodes())
	ctx := context.Background()

	for _, ref := range []string{"s0.0", "doc:docs/arch.md:s0.0", "storage engine"} {
		got, found, err := ReadIndexedSection(ctx, dir, "idx", "docs/arch.md", ref)
		if err != nil || !found {
			t.Fatalf("ReadIndexedSection(%q) = %+v, found=%v, err=%v", ref, got, found, err)
		}
		want, err := ExtractMarkdownSection(archMarkdown, ref)
		if err != nil {
			t.Fatalf("ExtractMarkdownSection(%q): %v", ref, err)
		}
		if got.ID != want.ID || got.Title != want.Title || got.Level != want.Level || got.Text != want.Text {
			t.Errorf("doc_nodes section %q = %+v, disk parse = %+v", ref, got, want)
		}
	}

	if _, found, err := ReadIndexedSection(ctx, dir, "idx", "docs/arch.md", "missing"); err != nil || found {
		t.Errorf("missing section = found %v, err %v; want found=false, nil", found, err)
	}
	// A format-2 index with no doc_nodes rows degrades to found=false.
	emptyDir := t.TempDir()
	st, err := store.Open(filepath.Join(emptyDir, "empty", "empty.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, found, err := ReadIndexedSection(ctx, emptyDir, "empty", "docs/arch.md", "s0"); err != nil || found {
		t.Errorf("no doc graph = found %v, err %v; want false, nil", found, err)
	}
}

func TestSectionExpandUsesDocNodesWithoutDisk(t *testing.T) {
	dir := t.TempDir()
	seedDocGraph(t, dir, "idx", "docs/arch.md", archDocNodes())

	in := []SearchResult{{
		Text:  "partial chunk",
		Score: 0.9,
		Metadata: map[string]any{
			"source":     "docs/arch.md",
			"section_id": "s0.0",
		},
	}}
	out := ExpandDocumentSections(context.Background(), in, SectionExpandConfig{
		IndexDir:   dir,
		IndexNames: []string{"idx"},
		LoadDocument: func(context.Context, string) (string, bool) {
			return "", false // no disk access
		},
	})
	if len(out) != 1 {
		t.Fatalf("expanded results = %d, want 1", len(out))
	}
	want, _ := ExtractMarkdownSection(archMarkdown, "s0.0")
	if out[0].Text != want.Text {
		t.Errorf("expanded text = %q, want doc_nodes section %q", out[0].Text, want.Text)
	}
	if out[0].Metadata["section_expanded"] != true || out[0].Metadata["section_title"] != "Storage Engine" {
		t.Errorf("expanded metadata = %+v", out[0].Metadata)
	}
}

func TestTreeSearchUsesDocNodesTOCAndSectionWithoutDisk(t *testing.T) {
	dir := t.TempDir()
	seedDocGraph(t, dir, "idx", "docs/arch.md", archDocNodes())
	var prompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		if len(req.Messages) > 0 {
			prompt = req.Messages[len(req.Messages)-1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{
				"role": "assistant", "content": `{"sections":[{"path":"docs/arch.md","id":"s0.0","reason":"storage"}]}`,
			}}},
		})
	}))
	defer srv.Close()

	chatCfg := DefaultChatConfig()
	chatCfg.Provider = LLMOpenAI
	chatCfg.BaseURL = srv.URL + "/v1"
	chatCfg.Model = "test"
	chat := NewChat(&staticResultSearcher{results: []SearchResult{{
		Text: "stage 1", Score: 0.9, Metadata: map[string]any{"source": "docs/arch.md"},
	}}}, chatCfg)
	results, choices, err := chat.TreeSearchSelect(context.Background(), "how does storage work?", TreeSearchConfig{
		IndexDir:   dir,
		IndexNames: []string{"idx"},
		LoadDocument: func(context.Context, string) (string, bool) {
			return "", false // no disk access
		},
	})
	if err != nil {
		t.Fatalf("TreeSearchSelect: %v", err)
	}
	if !strings.Contains(prompt, "Storage Engine") || !strings.Contains(prompt, "Compaction") {
		t.Errorf("TOC prompt did not come from doc_nodes:\n%s", prompt)
	}
	if len(choices) != 1 || choices[0].ID != "s0.0" || choices[0].Title != "Storage Engine" {
		t.Fatalf("choices = %+v", choices)
	}
	if len(results) != 1 || !strings.Contains(results[0].Text, "Uses SQLite WAL mode.") ||
		!strings.Contains(results[0].Text, "Runs nightly at 02:00 UTC.") {
		t.Fatalf("tree result = %+v", results)
	}
	if results[0].Metadata["section_id"] != "s0.0" || results[0].Metadata["retrieval_path"] != "tree" {
		t.Errorf("tree metadata = %+v", results[0].Metadata)
	}
}

// sectionEnrichMock implements the optional section/symbol-document graph
// extensions plus the core methods enrichWithGraphContext uses, counting calls
// to check per-query caching and caps.
type sectionEnrichMock struct {
	GraphDB
	docCalls     int
	symCalls     int
	sectionCalls int
	docCtx       map[string]*DocumentContextData
	symbols      map[string][]Callee
	callees      map[string][]Callee
	callers      map[string][]Callee
	sections     map[string]*SectionContext
	related      map[string][]SymbolDocRef
}

func (m *sectionEnrichMock) DocumentContext(source string) (*DocumentContextData, error) {
	m.docCalls++
	if c := m.docCtx[source]; c != nil {
		cp := *c
		return &cp, nil
	}
	return nil, errors.New("not found")
}
func (m *sectionEnrichMock) SymbolsInFile(source string) ([]Callee, error) {
	m.symCalls++
	return m.symbols[source], nil
}
func (m *sectionEnrichMock) Callees(fqn string) ([]Callee, error) { return m.callees[fqn], nil }
func (m *sectionEnrichMock) Callers(fqn string) ([]Callee, error) { return m.callers[fqn], nil }
func (m *sectionEnrichMock) SectionContextForPassage(source, sectionID, sectionNodeID string) (*SectionContext, error) {
	m.sectionCalls++
	key := source + "\x00" + sectionID
	if c := m.sections[key]; c != nil {
		cp := *c
		return &cp, nil
	}
	return nil, graphstore.ErrSectionNotFound
}
func (m *sectionEnrichMock) SymbolDocuments(fqn string) ([]SymbolDocRef, error) {
	return m.related[fqn], nil
}

func TestEnrichWithGraphContextSectionContextBoundedAndCached(t *testing.T) {
	syms := make([]Callee, 8)
	many := make([]Callee, 8)
	for i := range syms {
		syms[i] = Callee{FQN: "pkg.Sym" + string(rune('A'+i)), Kind: "function"}
		many[i] = Callee{FQN: "pkg.Other" + string(rune('A'+i))}
	}
	m := &sectionEnrichMock{
		docCtx: map[string]*DocumentContextData{
			"docs/arch.md":  {Name: "Architecture", FolderName: "docs", RPath: "docs/arch.md", Breadcrumb: "flat > old"},
			"docs/other.md": {Name: "Other", FolderName: "docs", RPath: "docs/other.md"},
		},
		symbols: map[string][]Callee{"docs/arch.md": syms},
		callees: map[string][]Callee{},
		callers: map[string][]Callee{},
		sections: map[string]*SectionContext{
			"docs/arch.md\x00s0.0": {
				Source: "docs/arch.md", SectionID: "s0.0", NodeID: "doc:docs/arch.md:s0.0",
				Title: "Storage Engine", Summary: "Storage summary",
				SectionPath: "Platform Guide > Storage Engine",
				Breadcrumb:  "docs > Architecture > Platform Guide > Storage Engine",
				Level:       2, StartChar: 12, EndChar: 36,
			},
		},
		related: map[string][]SymbolDocRef{
			"pkg.SymA": {
				{RPath: "docs/design.md", Title: "Design", ChunkID: "c1", Snippet: "explains A"},
				{RPath: "docs/design.md", Title: "Design", ChunkID: "c2", Snippet: "explains A again"},
				{RPath: "docs/design.md", Title: "Design", ChunkID: "c3", Snippet: "third"},
			},
		},
	}
	for _, sym := range syms {
		m.callees[sym.FQN] = many
		m.callers[sym.FQN] = many
	}
	s := &LeannSearcher{graphDB: m}
	results := []SearchResult{
		{Text: "r0", Metadata: map[string]any{"source": "docs/arch.md", "section_id": "s0.0", "chunk_index": 0}},
		{Text: "r1", Metadata: map[string]any{"source": "docs/arch.md", "section_id": "s0.0", "chunk_index": 1}},
		{Text: "r2", Metadata: map[string]any{"source": "docs/arch.md", "section_id": "s0.0", "chunk_index": 2}},
		{Text: "r3", Metadata: map[string]any{
			"source": "docs/other.md", "section_id": "s9", "section_path": "Annual > Totals",
			"section_title": "Totals", "heading_level": 2, "chunk_index": 4,
		}},
	}
	results[0].pid = "pid-0"
	results[1].pid = "pid-1"

	s.enrichWithGraphContext(results)

	// Per-query caches: one section/document/symbol query per distinct key.
	if m.sectionCalls != 2 {
		t.Errorf("section calls = %d, want 2 (arch cached + other)", m.sectionCalls)
	}
	if m.docCalls != 2 {
		t.Errorf("document context calls = %d, want 2", m.docCalls)
	}
	if m.symCalls != 2 {
		t.Errorf("symbols calls = %d, want 2 (one per distinct source, cached across the 3 arch results)", m.symCalls)
	}

	for i := 0; i < 3; i++ {
		gc := results[i].GraphContext
		if gc == nil || gc.SectionContext == nil || gc.DocumentContext == nil {
			t.Fatalf("result %d graph context = %+v", i, gc)
		}
		sc := gc.SectionContext
		if sc.SectionID != "s0.0" || sc.NodeID != "doc:docs/arch.md:s0.0" ||
			sc.SectionPath != "Platform Guide > Storage Engine" ||
			sc.Breadcrumb != "docs > Architecture > Platform Guide > Storage Engine" ||
			sc.Summary != "Storage summary" {
			t.Errorf("result %d section context = %+v", i, sc)
		}
		if sc.ChunkNo != i {
			t.Errorf("result %d chunk_no = %d, want %d", i, sc.ChunkNo, i)
		}
		if gc.DocumentContext.Breadcrumb != sc.Breadcrumb {
			t.Errorf("result %d document breadcrumb = %q, want %q", i, gc.DocumentContext.Breadcrumb, sc.Breadcrumb)
		}
		if i < 2 && sc.PassagePID != results[i].pid {
			t.Errorf("result %d passage pid = %q, want %q", i, sc.PassagePID, results[i].pid)
		}
		if len(gc.Symbols) > 5 {
			t.Errorf("result %d symbols = %d, want <= 5", i, len(gc.Symbols))
		}
		for _, sn := range gc.Symbols {
			if len(sn.Callers) > 5 || len(sn.Callees) > 5 {
				t.Errorf("result %d unbounded neighbours: %+v", i, sn)
			}
		}
		if len(gc.RelatedSections) != 2 {
			t.Errorf("result %d related sections = %d, want 2 (capped and deduplicated)", i, len(gc.RelatedSections))
		}
	}
	// The cached document context was not mutated by the per-result breadcrumb.
	if m.docCtx["docs/arch.md"].Breadcrumb != "flat > old" {
		t.Errorf("cached document context mutated: %+v", m.docCtx["docs/arch.md"])
	}

	// Result without a doc_nodes heading falls back to meta.section_path +
	// document name.
	other := results[3].GraphContext
	if other == nil || other.SectionContext == nil {
		t.Fatalf("fallback graph context = %+v", other)
	}
	sc := other.SectionContext
	if sc.SectionID != "s9" || sc.SectionPath != "Annual > Totals" || sc.Title != "Totals" ||
		sc.Level != 2 || sc.ChunkNo != 4 {
		t.Errorf("fallback section context = %+v", sc)
	}
	if sc.Breadcrumb != "docs > Other > Annual > Totals" {
		t.Errorf("fallback breadcrumb = %q", sc.Breadcrumb)
	}

	formatted := formatResult(results[0], 1)
	for _, want := range []string{
		"Location: docs > Architecture > Platform Guide > Storage Engine",
		"Section Summary: Storage summary",
		"Related Sections:",
		"docs/design.md (Design) [c1] (~",
	} {
		if !strings.Contains(formatted, want) {
			t.Errorf("formatted context lacks %q:\n%s", want, formatted)
		}
	}
}

func TestSectionContextForPassageFallbackMetaOnly(t *testing.T) {
	base := filepath.Join(t.TempDir(), "idx", "idx")
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(base+".db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	_, err = st.ApplySource(context.Background(), store.SourceDelta{
		Source: "report.pdf",
		File:   store.FileRow{Hash: "h"},
		Passages: []store.NewPassage{{
			Text: "Revenue grew.",
			Meta: `{"section_id":"s1","section_path":"Annual > Totals","section_title":"Totals","heading_level":2}`,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sp := &storePassages{st: st}
	s := &LeannSearcher{passages: sp}
	got, err := s.SectionContextForPassage("report.pdf", "s1", "")
	if err != nil {
		t.Fatalf("SectionContextForPassage: %v", err)
	}
	if got == nil {
		t.Fatal("nil fallback section context")
	}
	if got.Source != "report.pdf" || got.SectionID != "s1" || got.NodeID != "doc:report.pdf:s1" ||
		got.SectionPath != "Annual > Totals" || got.Title != "Totals" || got.Level != 2 {
		t.Errorf("fallback context = %+v", got)
	}
	if got.Breadcrumb != "report.pdf > Annual > Totals" {
		t.Errorf("fallback breadcrumb = %q", got.Breadcrumb)
	}
	if got.ChunkNo != 0 || got.PassagePID == "" {
		t.Errorf("locator = chunk %d pid %q", got.ChunkNo, got.PassagePID)
	}
}
