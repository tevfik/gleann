//go:build cgo && treesitter

package indexer

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The declarations of each language: kind, name and line, and the calls
// charged to them. The text between declarations is no symbol.
func TestTreeSitterDeclarations(t *testing.T) {
	for _, c := range []struct {
		file, src   string
		want, calls []string
	}{
		{"a.ts", `// between
export enum Color { Red }
export abstract class Shape {
  abstract area(): number;
  name() { help(); }
}
export namespace NS {
  export function inner() {
    help();
  }
}
declare module "pkg" {
  function dm(): void;
}
let between = 1;
function* gen() { help(); }
export const load = async () => {
  help();
};
const Row = memo(() => {
  help();
});
const limit = compute();
function help() {}
`, []string{"enum Color 2", "class Shape 3", "method Shape::area 4", "method Shape::name 5", "namespace NS 7", "function NS::inner 8",
			"declaration between 15", "function gen 16", "declaration load 17", "declaration Row 20", "declaration limit 23", "function help 24"},
			[]string{"NS::inner > help", "Row > help", "Shape::name > help", "gen > help", "load > help"}},
		{"b.c", `typedef struct {
  int a;
} Point;
typedef struct node { int a; } Node;
typedef int (*callback)(int);
typedef unsigned long word;
typedef int vec[4];
struct only { int z; };
struct only *head;
struct later;
union both { int a; };
struct only build(struct only *p) { return *p; }
`, []string{"type Point 1", "type Node 4", "type callback 5", "type word 6", "type vec 7", "struct only 8", "struct both 11", "function build 12"}, nil},
		{"d.py", `import x

@app.route("/")
@other
def view():
    helper()

class C:
    @property
    def p(self):
        return helper()

def helper():
    pass
`, []string{"function view 5", "class C 8", "function C::p 10", "function helper 13"}, []string{"C::p > helper", "view > helper"}},
		{"E.java", `class E {
  E() {
    start();
  }
  @Override
  public String toString() { return start(); }
  String start() { return ""; }
  enum K { X; void km() { start(); } }
  record R(int x) { void rm() { start(); } }
}
`, []string{"class E 1", "constructor E::E 2", "method E::toString 6", "method E::start 7", "enum E::K 8", "method E::K::km 8", "class E::R 9", "method E::R::rm 9", "const E::K::X 8"},
			[]string{"E::E > start", "E::K::km > start", "E::R::rm > start", "E::toString > start"}},
		{"f.rb", `class Foo
  def bar
    1
  end
end
module Mo
  def self.y
    2
  end
end
`, []string{"class Foo 1", "method Foo::bar 2", "module Mo 6", "method Mo::y 7"}, nil},
		{"i.php", `<?php
enum Suit {
  case H;
  public function label() { h(); }
}
function h() {}
`, []string{"enum Suit 2", "method Suit::label 4", "function h 6", "const Suit::H 3"}, []string{"Suit::label > h"}},
		{"c.rs", `mod outer {
    pub mod inner {
        pub fn deep() {
            local();
        }
        fn local() {}
    }
}
`, []string{"module outer 1", "module outer::inner 2", "function outer::inner::deep 3", "function outer::inner::local 6"}, []string{"outer::inner::deep > local"}},
	} {
		t.Run(c.file, func(t *testing.T) {
			fg := ExtractFile("m", "/r", "/r/"+c.file, c.src)
			var got, calls []string
			for _, s := range fg.Symbols {
				if s.File != "" && s.Kind != "script" {
					got = append(got, fmt.Sprintf("%s %s %d", s.Kind, s.Name, s.Line))
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("symbols:\n got %q\nwant %q", got, c.want)
			}
			for _, e := range fg.Calls {
				s := strings.ReplaceAll(e.CallerFQN+" > "+e.CalleeFQN, "m.", "")
				if !strings.HasPrefix(s, "<script") && strings.HasSuffix(s, "help") || strings.HasSuffix(s, "helper") || strings.HasSuffix(s, "start") || strings.HasSuffix(s, " h") || strings.HasSuffix(s, "local") {
					calls = append(calls, s)
				}
			}
			slices.Sort(calls)
			if !slices.Equal(calls, c.calls) {
				t.Errorf("calls:\n got %q\nwant %q", calls, c.calls)
			}
		})
	}
}
