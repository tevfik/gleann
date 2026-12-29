//go:build treesitter

package indexer

import (
	"slices"
	"sort"
	"strings"
	"testing"

	gtypes "github.com/tevfik/gleann/internal/graph/types"
)

// tsExtract extracts one file as ExtractFile does for a root-level source of
// module "mod" and returns the CALLS edges as "caller -> callee" with the
// "mod." prefix dropped, sorted. It also checks the invariants every format-2
// graph relies on (AGENTS.md section 2): each edge's caller is a declaration
// with a concrete anchor, no declaration is a phantom, no FQN repeats.
func tsExtract(t *testing.T, file, src string) (FileGraph, []string) {
	t.Helper()
	fg := ExtractFile("mod", "/r", "/r/"+file, src)
	decl := map[string]gtypes.SymbolNode{}
	for _, s := range fg.Symbols {
		if s.File == "" {
			continue
		}
		if _, dup := decl[s.FQN]; dup {
			t.Errorf("%s: declaration %s emitted twice", file, s.FQN)
		}
		decl[s.FQN] = s
		if s.Line < 1 || s.EndLine < s.Line {
			t.Errorf("%s: declaration %s has no line anchor (%d-%d)", file, s.FQN, s.Line, s.EndLine)
		}
	}
	var edges []string
	for _, e := range fg.Calls {
		if _, ok := decl[e.CallerFQN]; !ok {
			t.Errorf("%s: edge %s -> %s has an undeclared caller", file, e.CallerFQN, e.CalleeFQN)
		}
		edges = append(edges, strings.ReplaceAll(e.CallerFQN, "mod.", "")+" -> "+strings.ReplaceAll(e.CalleeFQN, "mod.", ""))
	}
	sort.Strings(edges)
	return fg, edges
}

func TestExtractFileTreeSitterCalls(t *testing.T) {
	cases := []struct {
		file, src string
		want      []string
	}{
		{"a.py", "class A:\n    def m(self):\n        helper()\n        self.n()\n    def n(self):\n        pass\n\ndef helper():\n    pass\n\nhelper()\n",
			[]string{"<script:a_py> -> helper", "A::m -> helper", "A::m -> n"}},
		{"a.js", "class A {\n  m() { helper(); this.n(); }\n  n() {}\n}\nfunction helper() {}\nhelper();\n",
			[]string{"<script:a_js> -> helper", "A::m -> helper", "A::m -> n"}},
		{"a.ts", "class A {\n  m(): void { helper(); this.n(); }\n  n(): void {}\n}\nfunction helper() {}\nhelper();\n",
			[]string{"<script:a_ts> -> helper", "A::m -> helper", "A::m -> n"}},
		{"a.rs", "struct A;\nimpl A {\n    fn m(&self) { helper(); self.n(); }\n    fn n(&self) {}\n}\nfn helper() {}\nfn main() { helper(); }\n",
			[]string{"A::m -> helper", "A::m -> n", "main -> helper"}},
		{"a.c", "void helper(void) {}\nvoid m(void) { helper(); }\n",
			[]string{"m -> helper"}},
		// One-line class: the call goes to the method, which wins the tie.
		{"a.cpp", "void helper() {}\nclass A { public: void m() { helper(); n(); } void n() {} };\n",
			[]string{"A::n -> helper", "A::n -> n"}},
		{"A.java", "class A {\n  void m() { helper(); n(); }\n  void n() {}\n  static void helper() {}\n}\n",
			[]string{"A::m -> helper", "A::m -> n"}},
		{"a.cs", "class A {\n  void M() { Helper(); N(); }\n  void N() {}\n  static void Helper() {}\n}\n",
			[]string{"A::M -> Helper", "A::M -> N"}},
		{"a.rb", "class A\n  def m\n    helper()\n    n()\n  end\n  def n\n  end\nend\ndef helper\nend\n",
			[]string{"A::m -> helper", "A::m -> n"}},
		{"a.php", "<?php\nclass A {\n  function m() { helper(); $this->n(); }\n  function n() {}\n}\nfunction helper() {}\nhelper();\n",
			[]string{"<script:a_php> -> helper", "A::m -> helper", "A::m -> n"}},
		{"a.swift", "class A {\n  func m() { helper(); n() }\n  func n() {}\n}\nfunc helper() {}\n",
			[]string{"A::m -> helper", "A::m -> n"}},
		// Kotlin declarations are real now, so calls are charged to the
		// enclosing method instead of the file's script symbol.
		{"a.kt", "class A {\n  fun m() { helper(); n() }\n  fun n() {}\n}\nfun helper() {}\n",
			[]string{"A::m -> helper", "A::m -> n"}},
		{"a.lua", "local function helper() return 1 end\nfunction m() helper() end\nhelper()\n",
			[]string{"<script:a_lua> -> helper", "m -> helper"}},
		{"a.scala", "object M {\n  def greet() = { helper(); obj.run(1) }\n  def helper() = 1\n}\n",
			[]string{"M::greet -> helper", "M::greet -> run"}},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			_, got := tsExtract(t, c.file, c.src)
			want := append([]string{}, c.want...)
			sort.Strings(want)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("calls =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
			}
		})
	}
}

// The Lua grammar declares functions as function_statement nodes and calls as
// function_call nodes; both are extracted, so a callee really is charged to the
// function that contains it.
func TestExtractFileLuaDeclarationsAndCalls(t *testing.T) {
	fg, got := tsExtract(t, "a.lua", "local function helper() end\nfunction m() helper() end\nhelper()\n")
	want := []string{"<script:a_lua> -> helper", "m -> helper"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	names := map[string]bool{}
	for _, s := range fg.Symbols {
		if s.File != "" {
			names[s.Name] = true
		}
	}
	for _, want := range []string{"helper", "m"} {
		if !names[want] {
			t.Errorf("declaration %q missing (have %v)", want, names)
		}
	}
}

func TestExtractFileShellDeclarationsAndCalls(t *testing.T) {
	src := "#!/bin/bash\nlog() { echo \"$(stamp) $1\"; }\nfunction stamp {\n  date\n}\nmain() {\n  if ! check; then log a | tee x; fi\n  \"$RUNNER\" log\n}\nmain \"$@\"\n"
	fg, got := tsExtract(t, "a.sh", src)
	want := []string{"<script:a_sh> -> main", "log -> echo", "log -> stamp", "main -> check", "main -> log", "main -> tee", "stamp -> date"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	lines := map[string]int64{}
	for _, s := range fg.Symbols {
		if s.File != "" {
			lines[s.Name] = s.Line
		}
	}
	if lines["log"] != 2 || lines["stamp"] != 3 || lines["main"] != 6 {
		t.Errorf("declarations at %v", lines)
	}
}

// JSX needs the TSX grammar: with that of plain TypeScript the declarations
// after the first element were lost. A component used as an element is called.
func TestExtractFileReactComponents(t *testing.T) {
	src := `type Props = { items: string[] };
function fmt(s: string) { return s.trim(); }
export function List({ items }: Props) {
  return (
    <div className="a">
      <Row label={fmt("x")} />
      <Box>{items.map((i) => <span>{i}</span>)}</Box>
    </div>
  );
}
const Row: React.FC<{ label: string }> = ({ label }) => <b>{fmt(label)}</b>;
export const After = () => { return fmt("y"); };
`
	want := []string{"After -> fmt", "List -> Box", "List -> Row", "List -> fmt", "List -> map", "Row -> fmt", "fmt -> trim"}
	fg, got := tsExtract(t, "a.tsx", src)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	names := map[string]bool{}
	for _, s := range fg.Symbols {
		if s.File != "" {
			names[s.Name] = true
		}
	}
	for _, n := range []string{"Props", "fmt", "List", "Row", "After"} {
		if !names[n] {
			t.Errorf("declaration %q missing (have %v)", n, names)
		}
	}
	// A type assertion is no element in a file that is not .tsx.
	if _, got = tsExtract(t, "b.mts", "export function f(x: any) { return <Foo>g(x); }\nfunction g(x: any) { return x; }\n"); strings.Join(got, " ") != "f -> g" {
		t.Errorf("b.mts calls = %v", got)
	}
	if _, got = tsExtract(t, "c.jsx", "function A() { return <B/>; }\nfunction B() { return <i/>; }\n"); strings.Join(got, " ") != "A -> B" {
		t.Errorf("c.jsx calls = %v", got)
	}
}

func TestExtractFileAssignedFunctions(t *testing.T) {
	src := `const { outside, more } = require("./b");
exports.make = function (x) { return helper(x); };
exports.arrow = (x) => helper(x);
module.exports.late = exports.later = async function () { return helper(1); };
module.exports = {
  short() { return helper(2); },
  key: () => helper(6),
  size: 3,
};
const api = {
  load: async () => helper(7),
  save: function () { return helper(8); },
  deep: { inner: () => helper(9) },
};
use({ handler: () => helper(10), visitor: {
  Program() { return helper(11); },
} });
Foo.prototype.proto = function () { return helper(3); };
(function () {
  exports.wrapped = function () { return helper(4); };
  xhr.onload = function () { return helper(5); };
})();
exports.limit = 5;
function helper(x) { return x; }
`
	fg, got := tsExtract(t, "a.js", src)
	calls := strings.Join(got, "\n")
	for _, want := range []string{"make -> helper", "arrow -> helper", "late -> helper", "short -> helper", "Foo::proto -> helper", "wrapped -> helper", "key -> helper", "api::load -> helper", "api::save -> helper", "Program -> helper"} {
		if !strings.Contains(calls, want) {
			t.Errorf("call %q missing in\n%s", want, calls)
		}
	}
	for _, s := range fg.Symbols {
		if s.File != "" && (strings.ContainsAny(s.Name, "{ ") || s.Name == "limit" || s.Name == "size" || s.Name == "deep" || s.Name == "handler" || s.Name == "onload" || s.Name == "exports") {
			t.Errorf("%q (%s) is no declaration", s.Name, s.Kind)
		}
	}
}

// Elixir's def/defp/defmodule are macros, i.e. `call` nodes: they declare
// symbols and must not surface as CALLS edges themselves, while the calls in a
// definition body are charged to it.
func TestExtractFileElixirCalls(t *testing.T) {
	fg, got := tsExtract(t, "a.ex", "defmodule A do\n  def m do\n    helper()\n  end\n  def helper do\n  end\nend\n")
	want := []string{"A::m -> helper"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if len(fg.Calls) == 0 {
		t.Fatal("no calls extracted")
	}
	for _, s := range fg.Symbols {
		if s.File == "" && slices.Contains([]string{"def", "defp", "defmodule", "import", "use"}, s.Name) {
			t.Errorf("definition keyword %q became a callee stub", s.Name)
		}
	}
}

func TestExtractFileScriptSymbolAnchoredAndNamedPerFile(t *testing.T) {
	src := "def helper():\n    pass\n\n\nhelper()\n"
	a := ExtractFile("mod", "/r", "/r/pkg/a.py", src)
	b := ExtractFile("mod", "/r", "/r/pkg/b.py", src)
	script := func(fg FileGraph) gtypes.SymbolNode {
		for _, s := range fg.Symbols {
			if s.Kind == "script" {
				return s
			}
		}
		t.Fatal("no script symbol")
		return gtypes.SymbolNode{}
	}
	sa, sb := script(a), script(b)
	if sa.FQN == sb.FQN {
		t.Errorf("files of one package share the script FQN %q: the later file's top-level calls would be dropped", sa.FQN)
	}
	if sa.File != "pkg/a.py" || sa.Name != "<script>" || sa.Line != 1 || sa.StartCol != 1 || sa.ByteOffset != 0 || sa.EndLine != 6 {
		t.Errorf("script anchor = %+v, want pkg/a.py <script> 1:1 offset 0 end line 6", sa)
	}
	declared := false
	for _, d := range a.Declares {
		if d.SymbolFQN == sa.FQN && d.FilePath == "pkg/a.py" {
			declared = true
		}
	}
	if !declared {
		t.Error("script symbol has no DECLARES edge")
	}
}

// A file without module-level calls gets no script symbol (no phantom nodes).
func TestExtractFileNoScriptWithoutTopLevelCalls(t *testing.T) {
	fg := ExtractFile("mod", "/r", "/r/a.py", "def helper():\n    pass\n\n\ndef run():\n    helper()\n")
	for _, s := range fg.Symbols {
		if s.Kind == "script" {
			t.Errorf("unexpected script symbol %s", s.FQN)
		}
	}
	if len(fg.Calls) != 1 {
		t.Errorf("calls = %d, want 1", len(fg.Calls))
	}
}

// Callees are named in the caller's directory, so a call to a function of
// another file in that directory has the FQN of the declaration there, and a
// call to something declared nowhere keeps a stub FQN (stored external).
func TestExtractFileCalleeResolvesInSameDirectory(t *testing.T) {
	fg := ExtractFile("mod", "/r", "/r/pkg/a.py", "def run():\n    other()\n    print(1)\n")
	want := map[string]bool{"mod/pkg.other": true, "mod/pkg.print": true}
	for _, e := range fg.Calls {
		delete(want, e.CalleeFQN)
		if e.CallerFQN != "mod/pkg.run" {
			t.Errorf("caller = %s", e.CallerFQN)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing callees %v", want)
	}
}

// Python methods called from a module function resolve to the class, the
// innermost declaration still being the method for calls made inside it.
func TestExtractFileMethodBodyCallsAreChargedToTheMethod(t *testing.T) {
	_, got := tsExtract(t, "a.py", "class R:\n    def add(self, x):\n        clean(x)\n\n    def other(self):\n        pass\n")
	if strings.Join(got, ",") != "R::add -> clean" {
		t.Errorf("calls = %v, want [R::add -> clean]", got)
	}
}
