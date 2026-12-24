package indexer

import (
	"path/filepath"
	"slices"
	"testing"

	gtypes "github.com/tevfik/gleann/internal/graph/types"
)

const groupsSrc = `package m

type (
	Alpha struct{}
	Beta  struct{ Alpha }
	Gamma interface{ Do() }
)

const (
	First = iota
	Second
)

var (
	ErrOne, ErrTwo = mk("1"), mk("2")
	table          = map[string]func(){"run": func() { runCmd() }}
)

var Cmd = struct{ Run func() }{Run: func() { runCmd() }}

var _ = register()

var _ Gamma = (*G)(nil)

func mk(s string) error { return nil }
func runCmd()           {}
func register() int     { return 0 }

type G struct{}

func (*G) Do() {}
`

// Every name of a grouped declaration is a symbol at its own line, and the
// initialiser of a package-level variable is a caller.
func TestGoGroupedDeclarationsAndInitialisers(t *testing.T) {
	root := localTree(t, map[string]string{"go.mod": "module ex.com/m\n\ngo 1.21\n", "a.go": groupsSrc})
	mods, err := DiscoverModules(root)
	if err != nil {
		t.Fatal(err)
	}
	extract := map[string]func() FileGraph{
		"syntactic": func() FileGraph { return ExtractFile("ex.com/m", root, filepath.Join(root, "a.go"), groupsSrc) },
		"local": func() FileGraph {
			return ExtractFileExactInModules(mods, "ex.com/m", root, filepath.Join(root, "a.go"), groupsSrc, nil, NewLocalTypes(mods, "ex.com/m", root))
		},
		"exact": func() FileGraph {
			needGo(t)
			r, err := LoadExact("ex.com/m", root)
			if err != nil || r == nil {
				t.Skipf("no exact resolution here: %v", err)
			}
			return ExtractFileExact("ex.com/m", root, filepath.Join(root, "a.go"), groupsSrc, r)
		},
	}
	for name, run := range extract {
		t.Run(name, func(t *testing.T) {
			fg := run()
			lines := map[string]int64{}
			for _, s := range fg.Symbols {
				if s.File != "" {
					lines[s.Name] = s.Line
				}
			}
			for sym, line := range map[string]int64{"Alpha": 4, "Beta": 5, "Gamma": 6, "First": 10, "Second": 11, "ErrOne": 15, "ErrTwo": 15, "table": 16, "Cmd": 19} {
				if lines[sym] != line {
					t.Errorf("%s: line %d, want %d", sym, lines[sym], line)
				}
			}
			var calls []string
			for _, e := range fg.Calls {
				calls = append(calls, e.CallerFQN+" > "+e.CalleeFQN)
			}
			for _, want := range []string{"ErrOne > ex.com/m.mk", "ErrTwo > ex.com/m.mk", "table > ex.com/m.runCmd", "Cmd > ex.com/m.runCmd", "_ > ex.com/m.register"} {
				if !slices.Contains(calls, "ex.com/m."+want) {
					t.Errorf("missing call %s in %q", want, calls)
				}
			}
			if name == "exact" && !slices.ContainsFunc(fg.Implements, func(e gtypes.EdgeImplements) bool {
				return e.ImplFQN == "ex.com/m.G" && e.IfaceFQN == "ex.com/m.Gamma"
			}) {
				t.Errorf("G does not implement Gamma: %v", fg.Implements)
			}
		})
	}
}
