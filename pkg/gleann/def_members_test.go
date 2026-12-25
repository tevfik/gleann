package gleann

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestTypeMembers(t *testing.T) {
	list := func(text, ext, part string) string {
		var out []string
		for _, m := range typeMembers(text, ext, part, "struct") {
			out = append(out, fmt.Sprintf("%s.%s:%s:%d", m.owner, m.name, m.kind, m.line))
		}
		return strings.Join(out, " ")
	}
	goSrc := "// Config is it.\ntype Config struct {\n\t// Max is a word here.\n\tMax int `json:\"max\"`\n\tA, B string\n\tHandler\n\tfn func(x int) error\n\tInner struct {\n\t\tDeep bool\n\t}\n\t/* Off int\n\tMore int */\n\tLast *T\n}\n\nfunc F() {\n\tx := 1\n}\n"
	if got, want := list(goSrc, ".go", ""), "Config.Max:field:4 Config.A:field:5 Config.B:field:5 Config.fn:field:7 Config.Inner:field:8 Config.Last:field:13"; got != want {
		t.Errorf("Go struct:\n got %s\nwant %s", got, want)
	}
	if got, want := list("type (\n\tS[T any] interface {\n\t\tio.Reader\n\t\tFetch(n int) error\n\t\t~int | ~string\n\t}\n)", ".go", ""), "S.Fetch:method:4"; got != want {
		t.Errorf("Go interface: got %s, want %s", got, want)
	}
	if got, want := list("\tMore int\n\tRest []T\n}\nvar x int", ".go", "Big"), "Big.More:field:1 Big.Rest:field:2"; got != want {
		t.Errorf("second part of a struct: got %s, want %s", got, want)
	}
	if got, want := list("type span struct{ from, to int; f func() }\ntype c interface{ Close() error }\ntype e struct{}", ".go", ""), "span.from:field:1 span.to:field:1 span.f:field:1 c.Close:method:2"; got != want {
		t.Errorf("types on one line: got %s, want %s", got, want)
	}
	ts := "export interface Shape extends Base {\n  readonly side: number;\n  name?: string;\n  areaOf(x: number): number;\n  nested: {\n    deep: number;\n  };\n}\nexport enum Color {\n  Red,\n  Green = 'g',\n  Blue\n}\nexport type P = {\n  left: string;\n};\nfunction f() {\n  g(1);\n}"
	if got, want := list(ts, ".ts", ""), "Shape.side:field:2 Shape.name:field:3 Shape.areaOf:method:4 Shape.nested:field:5 Color.Red:const:10 Color.Green:const:11 Color.Blue:const:12 P.left:field:15"; got != want {
		t.Errorf("TypeScript:\n got %s\nwant %s", got, want)
	}
}

func TestTypeMembersOfOtherLanguages(t *testing.T) {
	for _, tc := range []struct{ ext, src, want string }{
		{".js", "class A extends B {\n  limit = 3;\n  static #own;\n  run() {\n    const x = 1;\n  }\n}", "A.limit A.#own"},
		{".ts", "export abstract class S<T> implements I {\n  private readonly url: string;\n  protected n?: number;\n  constructor(private http: X) {}\n  get(): T { return 1 }\n}", "S.url S.n"},
		{".rs", "pub struct Server<T: Clone> {\n    /// the most\n    pub max_conn: usize,\n    name: String,\n}\nstruct Unit;\npub(crate) trait Handler: Send {\n    const N: u8;\n    fn handle(&self);\n    async fn later(&self) {\n        let x: u8 = 1;\n    }\n}\nfn f() {\n    a: 1\n}", "Server.max_conn Server.name Handler.handle Handler.later"},
		{".c", "struct node\n{\n\tint depth;\n\tstruct node *next, *prev;\n\tconst char *names[4];\n\tunsigned flag : 1;\n\tvoid (*done)(int);\n\tstd::map<int, int> m, *n;\n};\nstruct node *find(void)\n{\n\tint local;\n\treturn 0;\n}\nstruct node top;\nstatic int z;\ntypedef struct pair {\n\tfloat x;\n} pair;\ntypedef struct {\n\tint w;\n} size_type;\nstruct {\n\tint lost;\n};\nunion\n{\n\tint u;\n} val;", "node.depth node.next node.prev node.names node.flag node.done node.m node.n pair.x size_type.w val.u"},
		{".cpp", "class Box : public Base {\npublic:\n  Box();\n  int size() const;\nprivate:\n  std::vector<int> items_;\n  int count_ = 0;\n};", "Box.items_ Box.count_"},
		{".py", "class A:\n    x: int", ""},
	} {
		var got []string
		for _, m := range typeMembers(tc.src, tc.ext, "", "") {
			got = append(got, m.owner+"."+m.name)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: %v, want %s", tc.ext, got, tc.want)
		}
	}
}

func TestFindDefinitionsOfMembers(t *testing.T) {
	dir := t.TempDir()
	passage := func(file, name, kind, text string) Item {
		return Item{Text: "// file: " + file + " — " + file + ":" + name + "\n" + text, Metadata: map[string]any{"source": file, "name": name, "node_type": kind}}
	}
	buildFormat2Lexical(t, dir, []Item{
		passage("a.go", "Config_part1", "struct", "10|type Config struct {\n11|\tDir string"),
		passage("a.go", "Config_part2", "struct", "12|\t// Retries bounds them.\n13|\tRetries int\n14|}"),
		passage("b.go", "Options", "struct", "3|type Options struct {\n4|\tRetries int\n5|}"),
		passage("b.go", "run_part2", "function", "20|\tRetries int\n21|}"),
		{Text: "Retries int is a setting", Metadata: map[string]any{"source": "x.md"}},
	})
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, nil)
	if err := s.Load(context.Background(), "idx"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for query, want := range map[string]string{
		"Retries":            "a.go:13 b.go:4",
		"Config.Retries":     "a.go:13",
		"pkg/x.Opts.Retries": "",
		"x.Options.Retries":  "b.go:4",
	} {
		defs, err := FindDefinitions(context.Background(), s, query, DefinitionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range defs {
			got = append(got, fmt.Sprintf("%s:%d", d.File, d.Line))
			if d.File == "a.go" && (d.Doc != "Retries bounds them." || d.Signature != "Retries int" || d.Kind != "field") {
				t.Errorf("%s: %+v", query, d)
			}
		}
		slices.Sort(got)
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %v, want %s", query, got, want)
		}
	}
	if defs, _ := FindDefinitions(context.Background(), s, "Retries", DefinitionOptions{Kind: "function"}); len(defs) != 0 {
		t.Errorf("a field is listed as a function: %+v", defs)
	}
}

func TestAssignedMember(t *testing.T) {
	for _, tc := range []struct {
		ext, line string
		want      bool
	}{
		{".py", "self.a = 1", true},
		{".py", "self.a: int = x", true},
		{".py", "self.a: dict[str, int]", true},
		{".py", "self.b, self.a = 1, 2", true},
		{".py", "self.b = self.a = None", true},
		{".py", "self.b = self.a", false},
		{".py", "self.a += 1", false},
		{".py", "if self.a == 1:", false},
		{".py", "self.a.b = 1", false},
		{".py", "self.a[0] = 1", false},
		{".py", "self.a(b=1)", false},
		{".py", "x = f(self.a, k=2)", false},
		{".py", "self.ab = 1", false},
		{".py", "f(x, self.a, k=2)", false},
		{".js", "this.a = () => 1;", true},
		{".js", "this.a.on = 1;", false},
		{".js", "const x = this.a;", false},
		{".js", "if (this.a === 2) {", false},
		{".go", "self.a = 1", false},
	} {
		got := assignedMember("def f(self):\n    "+tc.line, tc.ext, "P::f", "a", "x", 10)
		if (len(got) == 1) != tc.want || tc.want && got[0].Line != 11 {
			t.Errorf("%s %q: %+v, want %v", tc.ext, tc.line, got, tc.want)
		}
	}
}
