package graphstore

import "testing"

// CallerCounts answers for many references what ResolveSymbols and Callers
// answer for one.
func TestCallerCountsAgreesWithResolveSymbols(t *testing.T) {
	g, _ := openTestGraph(t)
	sym := func(fqn, name string, line int64) Symbol {
		s := mkSym(fqn, "a.py", line)
		s.Name = name
		return s
	}
	syms := []Symbol{
		sym("lib/net.Socket::close", "close", 1),
		sym("lib/net.Pipe::close", "close", 20),
		sym("lib/net.File::flush", "flush", 40),
		sym("lib/util.c.helper", "helper", 60),
		sym("lib/c.helper", "helper", 80),
		sym("other/c.helper", "helper", 100),
		sym("lib.main", "main", 120),
		sym("lib.run", "run", 140),
		sym("lib.idle", "idle", 160),
		sym("other.idle", "idle", 180),
		sym("lib.Srv.Open", "Srv.Open", 200),
	}
	calls := [][2]string{
		{"lib.main", "lib/net.Socket::close"}, {"lib.run", "lib/net.Socket::close"}, {"lib.main", "lib/net.Pipe::close"},
		{"lib.main", "lib/util.c.helper"}, {"lib.run", "lib/util.c.helper"}, {"lib.run", "lib/c.helper"},
		{"lib.run", "other.idle"}, {"lib.run", "lib.run"}, {"lib.main", "lib.Srv.Open"}, {"lib.main", "lib/net.File::flush"},
	}
	var edges []Edge
	for _, c := range calls {
		edges = append(edges, Edge{Src: c[0], Dst: c[1], Kind: "CALLS"})
	}
	mustApply(t, g, FileDelta{File: "a.py", Symbols: syms, Edges: edges})

	refs := []string{
		"", " lib.run ", "lib/net.Socket::close", "Socket::close", "net.Socket::close", "close", "x.close", "flush", "File::flush",
		"helper", "c.helper", "util.c.helper", "lib/c.helper", "idle", "lib.idle", "other.idle", "Open", "Srv.Open", "Srv.Shut",
		"main", "run", "nosuch", "Socket::close_part2", "a.py:close", "::close", "close",
	}
	got, err := g.CallerCounts(refs)
	if err != nil {
		t.Fatal(err)
	}
	some := 0
	for _, ref := range refs {
		seeds, err := g.ResolveSymbols(ref, DirectionCallers)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{}
		for _, seed := range seeds {
			hops, err := g.Callers(seed, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range hops {
				want[h.FQN] = true
			}
		}
		if got[ref] != len(want) {
			t.Errorf("%q: %d callers, want %d (%v)", ref, got[ref], len(want), seeds)
		}
		some += len(want)
	}
	if some < 10 {
		t.Fatalf("the references have only %d callers: nothing was compared", some)
	}
}
