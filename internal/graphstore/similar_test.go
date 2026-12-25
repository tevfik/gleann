package graphstore

import (
	"slices"
	"testing"
)

func TestSimilarSymbols(t *testing.T) {
	g, _ := openTestGraph(t)
	var syms []Symbol
	for i, name := range []string{"ParseConfig", "ParseConfigs", "parse_config", "Close", "Open", "Ölçüm"} {
		s := mkSym("mod/pkg."+name, "a.go", int64(i*10+1))
		s.Name = name
		syms = append(syms, s)
	}
	mustApply(t, g, FileDelta{File: "a.go", Symbols: syms})
	for _, c := range []struct {
		typed string
		want  []string
	}{
		{"ParseConfg", []string{"ParseConfig", "ParseConfigs", "parse_config"}},
		{"pkg.parseconfigs", []string{"ParseConfigs", "ParseConfig", "parse_config"}},
		{"Clsoe", nil}, // two mistakes in a short name fit too many others
		{"Clos", []string{"Close"}},
		{"ölcüm", []string{"Ölçüm"}},
		{"Op", nil}, {"", nil}, {"SomethingElse", nil},
	} {
		got, err := g.SimilarSymbols(c.typed)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range got {
			names = append(names, s.Name)
		}
		if !slices.Equal(names, c.want) {
			t.Errorf("SimilarSymbols(%q) = %v, want %v", c.typed, names, c.want)
		}
	}
}
