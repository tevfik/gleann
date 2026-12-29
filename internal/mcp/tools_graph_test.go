package mcp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/graph/community"
	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/pkg/gleann"
)

// testGraph is an analysisGraph with canned data and injectable failures.
type testGraph struct {
	call, full                                 *community.Graph
	callErr, fullErr, commErr, countErr, inErr error
	declErr                                    error
	comm                                       *community.Result
	count                                      int
	in                                         []graphstore.InDegree
	decls                                      []graphstore.Symbol
	db                                         gleann.GraphDB
	inCalls                                    [][]string
	closed                                     bool
}

func (g *testGraph) CallGraph() (*community.Graph, error) {
	if g.call == nil && g.callErr == nil {
		return community.NewGraph(), nil
	}
	return g.call, g.callErr
}
func (g *testGraph) FullGraph() (*community.Graph, error) {
	if g.full == nil && g.fullErr == nil {
		return community.NewGraph(), nil
	}
	return g.full, g.fullErr
}
func (g *testGraph) Communities(int, int) (*community.Result, error) {
	if g.comm != nil {
		return g.comm, g.commErr
	}
	return &community.Result{}, g.commErr
}
func (g *testGraph) SymbolCount() (int, error) { return g.count, g.countErr }
func (g *testGraph) InDegreeTop(n int, excludeKinds ...string) ([]graphstore.InDegree, error) {
	g.inCalls = append(g.inCalls, excludeKinds)
	if g.inErr != nil {
		return nil, g.inErr
	}
	if n < len(g.in) {
		return g.in[:n], nil
	}
	return g.in, nil
}
func (g *testGraph) Declarations(limit int, excludeKinds ...string) ([]graphstore.Symbol, error) {
	return g.decls, g.declErr
}
func (g *testGraph) DB() gleann.GraphDB { return g.db }
func (g *testGraph) Close()             { g.closed = true }

// testGraphDB fakes the GraphDB calls navigate makes; other methods panic.
type testGraphDB struct {
	gleann.GraphDB
	search    []gleann.Callee
	searchErr error
	callers   map[string][]gleann.Callee
	callees   map[string][]gleann.Callee
}

func (d *testGraphDB) SymbolSearch(string) ([]gleann.Callee, error) { return d.search, d.searchErr }
func (d *testGraphDB) Callers(fqn string) ([]gleann.Callee, error)  { return d.callers[fqn], nil }
func (d *testGraphDB) Callees(fqn string) ([]gleann.Callee, error) {
	if c, ok := d.callees[fqn]; ok {
		return c, nil
	}
	return nil, errors.New("no such symbol")
}

func testGraphServer(t *testing.T, g analysisGraph) *Server {
	t.Helper()
	srv := NewServer(Config{IndexDir: t.TempDir(), EmbeddingProvider: "custom"})
	t.Cleanup(srv.Close)
	srv.gPool.dbs["fake"] = &graphEntry{db: g}
	return srv
}

func TestGraphTools_BackendErrorsAreToolErrors(t *testing.T) {
	boom := errors.New("disk I/O error")
	cases := []struct {
		name string
		g    *testGraph
		tool func(*Server) toolHandler
		args map[string]any
		want string
	}{
		{"communities", &testGraph{commErr: boom}, func(s *Server) toolHandler { return s.handleCommunities }, nil, "Community detection failed: disk I/O error"},
		{"risk count", &testGraph{countErr: boom}, func(s *Server) toolHandler { return s.handleRiskAnalysis }, nil, "Query error: disk I/O error"},
		{"risk large by file", &testGraph{count: riskFullLimit + 1, inErr: boom}, func(s *Server) toolHandler { return s.handleRiskAnalysis }, map[string]any{"by_file": true}, "Query error: disk I/O error"},
		{"risk large", &testGraph{count: riskFullLimit + 1, inErr: boom}, func(s *Server) toolHandler { return s.handleRiskAnalysis }, nil, "Query error: disk I/O error"},
		{"risk small", &testGraph{count: 3, callErr: boom}, func(s *Server) toolHandler { return s.handleRiskAnalysis }, nil, `Error loading graph "fake": disk I/O error`},
		{"navigate search", &testGraph{db: &testGraphDB{searchErr: boom}}, func(s *Server) toolHandler { return s.handleNavigateSymbol }, map[string]any{"symbol": "x"}, "Symbol search failed: disk I/O error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := testGraphServer(t, tc.g)
			args := map[string]any{"index": "fake"}
			for k, v := range tc.args {
				args[k] = v
			}
			res := testCall(t, tc.tool(srv), args)
			if !res.IsError || !strings.Contains(extractText(res), tc.want) {
				t.Fatalf("got error=%v %q, want %q", res.IsError, extractText(res), tc.want)
			}
		})
	}
}

func TestGraphTools_OpenErrors(t *testing.T) {
	srv := NewServer(Config{IndexDir: t.TempDir(), EmbeddingProvider: "custom"})
	defer srv.Close()
	for _, h := range []toolHandler{srv.handleCommunities, srv.handleRiskAnalysis, srv.handleRepoMap} {
		res := testCall(t, h, map[string]any{"index": "../escape"})
		if !res.IsError || !strings.Contains(extractText(res), "invalid name") {
			t.Errorf("invalid name: %q", extractText(res))
		}
	}
	res := testCall(t, srv.handleNavigateSymbol, map[string]any{"index": "missing", "symbol": "x"})
	if !res.IsError || !strings.Contains(extractText(res), `Error opening graph "missing"`) {
		t.Errorf("navigate on a missing index: %q", extractText(res))
	}
	if len(srv.gPool.dbs) != 0 {
		t.Error("a failed open was cached")
	}
}

func TestRiskAnalysis_EmptyGraphs(t *testing.T) {
	srv := testGraphServer(t, &testGraph{count: 0})
	if out := extractText(testCall(t, srv.handleRiskAnalysis, map[string]any{"index": "fake"})); !strings.Contains(out, "No nodes in graph") {
		t.Errorf("zero symbols: %q", out)
	}
	// Symbols counted but the call graph loads empty.
	srv = testGraphServer(t, &testGraph{count: 4, call: community.NewGraph()})
	if out := extractText(testCall(t, srv.handleRiskAnalysis, map[string]any{"index": "fake"})); !strings.Contains(out, "No nodes in graph") {
		t.Errorf("empty call graph: %q", out)
	}
}

func TestRiskAnalysis_LargeGraphFastPath(t *testing.T) {
	g := &testGraph{count: riskFullLimit + 1, in: []graphstore.InDegree{
		{FQN: "p.A", Name: "p.A", Kind: "function", File: "a.go", InDegree: 60},
		{FQN: "p.B", Name: "p.B", Kind: "method", File: "b.go", InDegree: 25},
		{FQN: "p.C", Name: "p.C", Kind: "function", File: "c.go", InDegree: 7},
		{FQN: "p.D", Name: "p.D", Kind: "function", File: "d.go", InDegree: 1},
	}}
	srv := testGraphServer(t, g)
	out := extractText(testCall(t, srv.handleRiskAnalysis, map[string]any{"index": "fake", "top": 4.0}))
	for _, want := range []string{"Symbol Risk Analysis — fake (top 4)", "CRITICAL", "HIGH", "MEDIUM", "LOW", "0.6000"} {
		if !strings.Contains(out, want) {
			t.Errorf("symbol view lacks %q:\n%s", want, out)
		}
	}
	if len(g.inCalls) != 1 || len(g.inCalls[0]) != 1 || g.inCalls[0][0] != "macro" {
		t.Errorf("symbol view must exclude macros: %v", g.inCalls)
	}
	out = extractText(testCall(t, srv.handleRiskAnalysis, map[string]any{"index": "fake", "top": 2.0, "by_file": true}))
	if !strings.Contains(out, "File Risk Analysis — fake (top 2)") || !strings.Contains(out, "a.go") || strings.Contains(out, "c.go") {
		t.Errorf("file view:\n%s", out)
	}
}

func TestRepoMap_Fallbacks(t *testing.T) {
	t.Run("in-degree when the full graph fails", func(t *testing.T) {
		g := &testGraph{fullErr: errors.New("x"), in: []graphstore.InDegree{
			{FQN: "p.Serve", Name: "Serve", Kind: "function", File: "srv.go", InDegree: 9},
			{FQN: "v.Lib", Name: "Lib", Kind: "function", File: "/repo/vendor/v/lib.go", InDegree: 20},
		}}
		srv := testGraphServer(t, g)
		out := extractText(testCall(t, srv.handleRepoMap, map[string]any{"index": "fake", "top_k": 5.0}))
		if !strings.Contains(out, "### srv.go") || !strings.Contains(out, "`Serve`") || !strings.Contains(out, "`Lib`") {
			t.Fatalf("repo map:\n%s", out)
		}
		// With one slot, the project's own symbol wins over the busier
		// vendored one.
		out = extractText(testCall(t, srv.handleRepoMap, map[string]any{"index": "fake", "top_k": 1.0}))
		if !strings.Contains(out, "`Serve`") || strings.Contains(out, "`Lib`") {
			t.Errorf("noise symbol took the only slot:\n%s", out)
		}
	})
	t.Run("declarations when nothing is called", func(t *testing.T) {
		var decls []graphstore.Symbol
		for i := 0; i < 4; i++ {
			decls = append(decls, graphstore.Symbol{FQN: fmt.Sprintf("p.F%d", i), Name: fmt.Sprintf("F%d", i), Kind: "function", File: "f.go"})
		}
		decls = append(decls, graphstore.Symbol{FQN: "v.G", Name: "G", Kind: "function", File: "/repo/vendor/g.go"})
		srv := testGraphServer(t, &testGraph{decls: decls})
		out := extractText(testCall(t, srv.handleRepoMap, map[string]any{"index": "fake", "top_k": 2.0}))
		if !strings.Contains(out, "`F0`") || !strings.Contains(out, "`F1`") || strings.Contains(out, "`F2`") {
			t.Errorf("top_k=2 over declarations:\n%s", out)
		}
		out = extractText(testCall(t, srv.handleRepoMap, map[string]any{"index": "fake", "top_k": 10.0}))
		if !strings.Contains(out, "`G`") {
			t.Errorf("noise declarations must fill the remaining slots:\n%s", out)
		}
	})
	t.Run("nothing at all", func(t *testing.T) {
		srv := testGraphServer(t, &testGraph{declErr: errors.New("x")})
		out := extractText(testCall(t, srv.handleRepoMap, map[string]any{"index": "fake"}))
		if !strings.Contains(out, "No nodes in graph") {
			t.Errorf("got %q", out)
		}
	})
}

func TestNavigateSymbol_CallersCalleesAndDepth(t *testing.T) {
	db := &testGraphDB{
		search: []gleann.Callee{
			{FQN: "p.Root", Kind: "function"},
			{FQN: "p.Lone", Kind: "function"},
		},
		callers: map[string][]gleann.Callee{
			"p.Root": {
				{FQN: "p.Main", Kind: "function", File: "main.go"},
				{FQN: "p.TestRoot", Kind: "function", File: "root_test.go", Line: 3, IsTest: true},
			},
		},
		callees: map[string][]gleann.Callee{
			"p.Root": {{FQN: "p.Mid", Kind: "function", File: "mid.go"}},
			"p.Mid":  {{FQN: "p.Leaf", Kind: "function", File: "leaf.go", Line: 9}},
			"p.Leaf": {{FQN: "p.Deep", Kind: "function"}},
		},
	}
	srv := testGraphServer(t, &testGraph{db: db})
	out := extractText(testCall(t, srv.handleNavigateSymbol, map[string]any{"index": "fake", "symbol": "Root", "depth": 3.0}))
	for _, want := range []string{
		"← p.Main (function) [main.go]",
		"[+ 1 test caller(s)]",
		"→ p.Mid (function) [mid.go]",
		"p.Mid → p.Leaf (function)",
		"3rd-level callees:",
		"p.Leaf → p.Deep (function)",
		"── 2. p.Lone (function)\n  Callers: none\n  Callees: none",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("navigate lacks %q:\n%s", want, out)
		}
	}

	// Only test callers: the production list is empty.
	db.callers["p.Root"] = []gleann.Callee{{FQN: "p.TestRoot", Kind: "function", IsTest: true}}
	out = extractText(testCall(t, srv.handleNavigateSymbol, map[string]any{"index": "fake", "symbol": "Root"}))
	if !strings.Contains(out, "  Callers:\n    [+ 1 test caller(s)]") {
		t.Errorf("test-only callers:\n%s", out)
	}
}

func TestGraphPool_CloseReleasesHandles(t *testing.T) {
	g := &testGraph{}
	srv := testGraphServer(t, g)
	srv.evictGraph("fake")
	if !g.closed || len(srv.gPool.dbs) != 0 {
		t.Fatalf("evictGraph: closed=%v cached=%d", g.closed, len(srv.gPool.dbs))
	}
	srv.evictGraph("fake") // already gone: no-op
	g2 := &testGraph{}
	srv.gPool.dbs["other"] = &graphEntry{db: g2}
	srv.closeGraphPool()
	if !g2.closed {
		t.Error("closeGraphPool left a handle open")
	}
}

// storeGraph.Declarations on a real SQLite code graph: ordered by FQN,
// limited, without the excluded kinds and without fileless symbols.
func TestStoreGraphDeclarations(t *testing.T) {
	srv := newGraphQueryServer(t)
	ag, err := srv.gPool.get(graphToolsIndex)
	if err != nil {
		t.Fatal(err)
	}
	all, err := ag.Declarations(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 70 {
		t.Fatalf("Declarations(0) = %d symbols, want every declared symbol", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i-1].FQN > all[i].FQN {
			t.Fatalf("not ordered by FQN: %s before %s", all[i-1].FQN, all[i].FQN)
		}
	}
	few, err := ag.Declarations(3)
	if err != nil || len(few) != 3 {
		t.Fatalf("Declarations(3) = %d, %v", len(few), err)
	}
	none, err := ag.Declarations(0, "function")
	if err != nil || len(none) != 0 {
		t.Errorf("excluding the only kind left %d symbols (err %v)", len(none), err)
	}
	n, err := ag.SymbolCount()
	if err != nil || n < len(all) {
		t.Errorf("SymbolCount = %d, %v", n, err)
	}
}

// The answer goes into an agent's context, so a large graph must not send the
// name of every symbol it holds.
func TestCommunities_LargeGraphIsBounded(t *testing.T) {
	comm := func(n int) *community.Result {
		r := &community.Result{NodeCount: n * 20}
		for i := 0; i < n; i++ {
			c := community.Community{ID: i, Label: fmt.Sprintf("pkg%d", i), NodeCount: 20}
			for k := 0; k < 20; k++ {
				c.Nodes = append(c.Nodes, fmt.Sprintf("example.com/module/pkg%d.Function%d", i, k))
			}
			r.Communities = append(r.Communities, c)
		}
		return r
	}
	call := func(n int) string {
		srv := testGraphServer(t, &testGraph{comm: comm(n)})
		return extractText(testCall(t, srv.handleCommunities, map[string]any{"index": "fake"}))
	}
	if small := call(3); !strings.Contains(small, "--- Raw JSON ---") || !strings.Contains(small, "pkg2.Function19") {
		t.Errorf("a small graph must keep its JSON: %q", small)
	}
	large := call(600)
	if len(large) > 16<<10 {
		t.Errorf("600 communities give %d bytes", len(large))
	}
	for _, want := range []string{"Communities: 600", "and 500 more communities", "gleann graph report --index fake"} {
		if !strings.Contains(large, want) {
			t.Errorf("missing %q in %q", want, large)
		}
	}
}

func TestTruncPath_Short(t *testing.T) {
	result := truncPath("src/main.go", 50)
	if result != "src/main.go" {
		t.Errorf("expected unchanged, got: %s", result)
	}
}

func TestTruncPath_Long(t *testing.T) {
	path := "/very/long/path/to/some/deeply/nested/file/in/the/project/source/code/main.go"
	result := truncPath(path, 30)
	if len(result) > 30 {
		t.Errorf("expected max 30 chars, got %d: %s", len(result), result)
	}
	if result[len(result)-3:] != "..." {
		t.Error("expected ... suffix")
	}
}

func TestTruncPath_Exact(t *testing.T) {
	result := truncPath("12345", 5)
	if result != "12345" {
		t.Errorf("expected exact match: %s", result)
	}
}
