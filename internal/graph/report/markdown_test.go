package report

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/graph/community"
)

func TestWriteMarkdown(t *testing.T) {
	result := &community.Result{
		Communities: []community.Community{
			{ID: 0, Label: "server", NodeCount: 10, Nodes: []string{"a", "b", "c"}, Cohesion: 0.5},
			{ID: 1, Label: "client", NodeCount: 5, Nodes: []string{"d", "e"}, Cohesion: 0.8},
		},
		GodNodes: []community.GodNode{
			{ID: "hub.Func", Name: "Func", Kind: "function", InDeg: 20, OutDeg: 5, TotalDeg: 25},
		},
		SurprisingEdges: []community.SurprisingEdge{
			{From: "a", To: "d", FromCommunity: 0, ToCommunity: 1, Weight: 1.0},
		},
		Modularity: 0.45,
		NodeCount:  15,
		EdgeCount:  20,
	}

	var buf bytes.Buffer
	err := WriteMarkdown(&buf, result, Options{IndexName: "test-idx"})
	if err != nil {
		t.Fatal(err)
	}

	md := buf.String()

	if !strings.Contains(md, "# Graph Report: test-idx") {
		t.Error("missing title")
	}
	if !strings.Contains(md, "| Nodes (all symbols + file nodes) | 15 |") {
		t.Error("missing node count")
	}
	if !strings.Contains(md, "| Edges (CALLS + IMPLEMENTS + DECLARES) | 20 |") {
		t.Error("missing edge count")
	}
	if !strings.Contains(md, "God Nodes") {
		t.Error("missing god nodes section")
	}
	if !strings.Contains(md, "`hub.Func`") {
		t.Error("missing god node name")
	}
	if !strings.Contains(md, "Community 0: server") {
		t.Error("missing community")
	}
	if !strings.Contains(md, "Cross-Community Edges") {
		t.Error("missing surprising edges section")
	}
	if !strings.Contains(md, "well-modularized") {
		t.Error("missing modularity interpretation")
	}
}

func TestSuggestQuestions(t *testing.T) {
	result := &community.Result{
		Communities: []community.Community{
			{ID: 0, Label: "server", NodeCount: 10, Nodes: []string{"a", "b"}, Cohesion: 0.5},
			{ID: 1, Label: "client", NodeCount: 5, Nodes: []string{"d", "e"}, Cohesion: 0.8},
		},
		GodNodes: []community.GodNode{
			{ID: "hub.Func", Name: "Func", Kind: "function", InDeg: 20, OutDeg: 5, TotalDeg: 25},
			{ID: "hub.Init", Name: "Init", Kind: "function", InDeg: 10, OutDeg: 3, TotalDeg: 13},
		},
		SurprisingEdges: []community.SurprisingEdge{
			{From: "a", To: "d", FromCommunity: 0, ToCommunity: 1, Weight: 1.0},
		},
		Modularity: 0.45,
		NodeCount:  15,
		EdgeCount:  20,
	}

	qs := suggestQuestions(result)

	if len(qs) < 3 {
		t.Errorf("expected ≥3 questions, got %d", len(qs))
	}

	joined := strings.Join(qs, " | ")
	// Should include question about first god node
	if !strings.Contains(joined, "Func") {
		t.Errorf("expected question mentioning 'Func' god node, got: %v", qs)
	}
	// Should include question about cross-community edges
	if !strings.Contains(joined, "server") || !strings.Contains(joined, "client") {
		t.Errorf("expected question about server/client communities, got: %v", qs)
	}
	// Should include question about surprising edge
	if !strings.Contains(joined, "surprising") && !strings.Contains(joined, "cross-community") {
		t.Errorf("expected question about surprising edge, got: %v", qs)
	}
}

func TestSurprisingScore(t *testing.T) {
	// Basic same-package, close communities
	e1 := community.SurprisingEdge{
		From: "pkg.A", To: "pkg.B", FromCommunity: 0, ToCommunity: 1, Weight: 1.0,
	}
	s1 := surprisingScore(e1)

	// Cross-package: should score higher (1.5x multiplier)
	e2 := community.SurprisingEdge{
		From: "server.Handler", To: "db.Query", FromCommunity: 0, ToCommunity: 1, Weight: 1.0,
	}
	s2 := surprisingScore(e2)

	if s2 <= s1 {
		t.Errorf("cross-package score (%.2f) should be > same-package (%.2f)", s2, s1)
	}

	// Large community distance: extra 1.2x multiplier
	e3 := community.SurprisingEdge{
		From: "server.Handler", To: "util.Log", FromCommunity: 0, ToCommunity: 5, Weight: 1.0,
	}
	s3 := surprisingScore(e3)

	if s3 <= s2 {
		t.Errorf("large-distance score (%.2f) should be > small-distance (%.2f)", s3, s2)
	}
}

func render(t *testing.T, result *community.Result, opts Options) string {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteMarkdown(&buf, result, opts); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestWriteMarkdownModularityBands(t *testing.T) {
	tests := []struct {
		q    float64
		want string
	}{
		{0.5, "Strong community structure"},
		{0.3, "Moderate community structure"},
		{0.1, "Weak community structure"},
	}
	for _, tc := range tests {
		md := render(t, &community.Result{Modularity: tc.q}, Options{IndexName: "x"})
		if !strings.Contains(md, tc.want) {
			t.Errorf("Q=%.1f: report lacks %q", tc.q, tc.want)
		}
	}
}

func TestWriteMarkdownSourceAndLimits(t *testing.T) {
	var comms []community.Community
	for i := 0; i < 17; i++ {
		comms = append(comms, community.Community{ID: i, Label: fmt.Sprintf("c%d", i)})
	}
	nodes := []string{"pkg/a.F1", "pkg/a.F2", "pkg/a.F3", "pkg/a_test.TestX", "builtin.len"}
	comms[0].Nodes = nodes
	comms[0].NodeCount = len(nodes)

	md := render(t, &community.Result{Communities: comms, NodeCount: 100, Modularity: 0.1}, Options{
		IndexName: "idx", DocsDir: "/src/proj", MaxNodes: 2,
	})
	for _, want := range []string{
		"Source: `/src/proj`",
		"- `a.F1`", "- `a.F2`",
		"- ... and 1 more", // 3 valid nodes, 2 listed; test and builtin symbols dropped
		"### Community 14: c14",
		"*(2 additional communities omitted)*",
		"modularity low", // Q < 0.3 with > 50 nodes
	} {
		if !strings.Contains(md, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	for _, unwanted := range []string{"a.F3", "TestX", "builtin.len", "### Community 15:"} {
		if strings.Contains(md, unwanted) {
			t.Errorf("report contains %q", unwanted)
		}
	}
}

func TestWriteMarkdownExcludesTestAndVendorSymbols(t *testing.T) {
	result := &community.Result{
		GodNodes: []community.GodNode{
			{ID: "vendor/x.Y", TotalDeg: 9},
			{ID: "third_party/z.W", TotalDeg: 8},
			{ID: "pkg.helper_test", TotalDeg: 7},
		},
		SurprisingEdges: []community.SurprisingEdge{
			{From: "pkg/test_util.F", To: "pkg.G", FromCommunity: 0, ToCommunity: 1},
			{From: "pkg.G", To: "pkg.H.test", FromCommunity: 1, ToCommunity: 2},
		},
	}
	md := render(t, result, Options{IndexName: "x"})
	if strings.Contains(md, "## God Nodes") {
		t.Error("only excluded god nodes: the section must be omitted")
	}
	if strings.Contains(md, "Surprising Connections") {
		t.Error("only excluded edges: the section must be omitted")
	}
	if !strings.Contains(md, "| God Nodes | 0 |") {
		t.Error("summary must count only the kept god nodes")
	}
}

func TestWriteMarkdownTruncatesAt50KB(t *testing.T) {
	var nodes []string
	for i := 0; i < 5000; i++ {
		nodes = append(nodes, fmt.Sprintf("pkg/long/path/name.Symbol%05d", i))
	}
	result := &community.Result{
		Communities: []community.Community{{ID: 0, Label: "big", NodeCount: len(nodes), Nodes: nodes}},
		GodNodes:    []community.GodNode{{ID: "a.B", Name: "B"}, {ID: "c.D", Name: "D"}},
	}
	md := render(t, result, Options{IndexName: "x", MaxNodes: len(nodes)})
	if len(md) > 50*1024 {
		t.Fatalf("report is %d bytes, over the 50 KB cap", len(md))
	}
	if !strings.HasSuffix(md, "*(Report truncated at 50 KB max size limit)*\n") {
		t.Fatalf("report does not end with the truncation note: %q", md[len(md)-80:])
	}
	if strings.Count(md, "truncated at 50 KB") != 1 {
		t.Error("the truncation note must appear once")
	}
	if strings.Contains(md, "Suggested Questions") {
		t.Error("nothing may be written after truncation")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriteMarkdownWriteError(t *testing.T) {
	if err := WriteMarkdown(failWriter{}, &community.Result{}, Options{}); err == nil {
		t.Fatal("a write error must be returned")
	}
}

func TestShortNameWithoutSlash(t *testing.T) {
	if got := shortName("main.run"); got != "main.run" {
		t.Fatalf("shortName = %q", got)
	}
	if got := shortName("a/b/c.D"); got != "c.D" {
		t.Fatalf("shortName = %q", got)
	}
}
