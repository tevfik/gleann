package gleann

import "testing"

func TestDefinitionsInCodePassages(t *testing.T) {
	const goPassage = "// file: a.go — a.go:Load_part1\n 9|// Load reads it.\n10|func Load(path string) error {\n11|\treturn nil"
	text, first := unnumberPassage(goPassage)
	if first != 9 || text != "// Load reads it.\nfunc Load(path string) error {\n\treturn nil" {
		t.Fatalf("unnumberPassage = %q, %d", text, first)
	}
	if def := scanPassageForSymbol(text, "Load", "a.go"); def == nil || def.Line != 2 || def.Doc != "Load reads it." {
		t.Errorf("Load: %+v", def)
	}
	for _, plain := range []string{"func Load() {}", "a|b\n1|2", "", "1|x\ny"} {
		if text, first := unnumberPassage(plain); text != plain || first != 0 {
			t.Errorf("unnumberPassage(%q) = %q, %d", plain, text, first)
		}
	}

	rust, _ := unnumberPassage("// file: b.rs — b.rs:sum\n2|/// sum adds\n3|pub fn sum(a: i32) -> i32 {\n4|    a\n5|}")
	md := func(name string) map[string]any {
		return map[string]any{"name": name, "node_type": "function", "fqn": "b.rs:" + name}
	}
	def := definitionFromMetadata(md("sum_part1"), rust, "sum", "b.rs")
	if def == nil || def.Line != 2 || def.Name != "sum" || def.FQN != "b.rs:sum" || def.Signature != "pub fn sum(a: i32) -> i32 {" {
		t.Errorf("sum: %+v", def)
	}
	for _, name := range []string{"sum_part2", "summary", ""} {
		if def := definitionFromMetadata(md(name), rust, "sum", "b.rs"); def != nil {
			t.Errorf("%q is taken for the definition of sum: %+v", name, def)
		}
	}
}
