//go:build treesitter

package chunking

import (
	"slices"
	"testing"
)

// TestValueDeclarations: constants, module variables, fields and macros are
// declarations; local variables, tuples and attributes are not.
func TestValueDeclarations(t *testing.T) {
	for lang, tc := range map[Language]struct {
		source string
		want   []string
	}{
		LangPython: {`LIMIT = 42
cfg: dict = {}
handler = lambda e: e
a, b = 1, 2
LIMIT = 43
if True:
    fallback = 1
class A:
    FIELD = 1
    def f(self):
        self.x = 1
        local = 2
def g():
    inner = 3
`, []string{"const LIMIT", "var cfg", "var handler", "var fallback", "const A::FIELD"}},
		LangJava: {`class J { static final int MAX = 5, MIN = 1; private String name; void f() { int local = 1; } enum K { ONE, TWO } }
interface I { int DEFAULT = 3; }`, []string{"const J::MAX", "const J::MIN", "var J::name", "const J::K::ONE", "const J::K::TWO", "const I::DEFAULT"}},
		LangCSharp: {`class K { public const int Max = 5; int a, b; void F() { int local = 1; } } enum E { X, Y }`, []string{"var K::Max", "var K::a", "var K::b", "const E::X", "const E::Y"}},
		LangRust: {`pub const LIMIT: u32 = 5;
static NAME: &str = "x";
macro_rules! mymac { () => {} }
enum E { X(i32), Y }
struct S;
impl S { const C: u32 = 1; fn f() { const LOCAL: u32 = 2; } }`, []string{"const LIMIT", "const NAME", "macro mymac", "const E::X", "const E::Y", "const S::C"}},
		LangC: {`int counter = 3;
static const char *names[] = {"a"};
enum color { RED, GREEN };
int f(void) { int local = 1; return local; }`, []string{"var counter", "var names", "const color::RED", "const color::GREEN"}},
		LangCPP:   {"#define MAXN 10\n#define SQR(x) ((x)*(x))\nenum class C { One };\n", []string{"macro MAXN", "macro SQR", "const C::One"}},
		LangRuby:  {"LIMIT = 5\nlocal = 1\nmodule M\n  class R\n    MAX = 5\n    def f; X = 1; end\n  end\nend\n", []string{"const LIMIT", "const M::R::MAX"}},
		LangPHP:   {"<?php\nconst LIMIT = 5, OTHER = 6;\nclass Q { const MAX = 1; public int $size = 1; function f() { $local = 1; } }\n", []string{"const LIMIT", "const OTHER", "const Q::MAX", "var Q::size"}},
		LangSwift: {"let limit = 5\nstruct P { var size: Int = 1\n func f() { let local = 1 } }\n", []string{"var limit", "var P::size"}},
	} {
		parser, tree, src, ok := ParseTree(lang, tc.source)
		if !ok {
			t.Fatalf("%s: no parse", lang)
		}
		var got []string
		for _, ch := range ValueDeclarations(lang, "f", tree, src) {
			got = append(got, ch.NodeType+" "+ch.Name)
		}
		tree.Close()
		ReturnParser(lang, parser)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", lang, got, tc.want)
		}
	}
}
