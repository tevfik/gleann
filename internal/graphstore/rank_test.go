package graphstore

import (
	"fmt"
	"slices"
	"testing"
)

// More names than the limit contain the one looked for and come first in the
// alphabet: the symbols that have the name are found all the same.
func TestSymbolsBestMatchesFirst(t *testing.T) {
	g, _ := openTestGraph(t)
	var syms []Symbol
	add := func(pkg, name string) {
		s := mkSym(pkg+"."+name, "a.go", int64(len(syms)*10+1))
		s.Name = name
		syms = append(syms, s)
	}
	for i := range 2 * symbolSearchLimit {
		add("a/a", fmt.Sprintf("LoadConfig%03dx", i))
		add("a/a", fmt.Sprintf("myio%03d", i))
	}
	add("z/z", "Config")
	add("z/z", "Server.Config")
	add("z/z", "Runner::Config")
	add("z/z", "Runner.config")
	add("z/z", "config")
	add("z/z", "io")
	mustApply(t, g, FileDelta{File: "a.go", Symbols: syms})

	for _, c := range []struct {
		q    string
		want []string
	}{
		{"Config", []string{"Config", "Runner::Config", "Server.Config", "Runner.config", "config", "LoadConfig000x"}},
		{"config", []string{"config", "Runner.config", "Config", "Runner::Config", "Server.Config", "LoadConfig000x"}},
		{"Server.Config", []string{"Server.Config"}},
		{"io", []string{"io", "myio000"}}, // too short for the trigram index
	} {
		got, err := g.Symbols(c.q)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range got[:min(len(got), len(c.want))] {
			names = append(names, s.Name)
		}
		if !slices.Equal(names, c.want) || len(got) > symbolSearchLimit {
			t.Errorf("Symbols(%q) = %v..., want %v", c.q, names, c.want)
		}
	}
}
