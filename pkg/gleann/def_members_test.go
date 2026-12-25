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
		for _, m := range typeMembers(text, ext, part) {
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
