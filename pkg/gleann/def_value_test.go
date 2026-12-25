package gleann

import "testing"

func TestValueSignature(t *testing.T) {
	for _, tc := range [][3]string{
		{"const", "MAX = 5\n\nclass Store:", "MAX = 5"},
		{"const", "MAX = 5", "MAX = 5"},
		{"var", "NAMES = [\n  1,", "NAMES = [\n  1,"},
		{"macro", "#define A(x) \\\n  (x)", "#define A(x) \\\n  (x)"},
		{"var", "\nx", ""},
		{"type", "type Level int\n\nconst (", "type Level int"},
		{"type", "type F func(\n  a int)", "type F func(\n  a int)"},
		{"function", "def f(a,\n  b):", "def f(a,\n  b):"},
	} {
		if got := valueSignature(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%s %q: %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}
