package indexer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func localTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, src := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// callsOf returns the CALLS edges of rel as "caller > callee", without prefix.
func localCalls(t *testing.T, root, module, rel string) []string {
	t.Helper()
	mods, err := DiscoverModules(root)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	fg := ExtractFileExactInModules(mods, module, root, filepath.Join(root, filepath.FromSlash(rel)), string(src), nil, NewLocalTypes(mods, module, root))
	var out []string
	for _, e := range fg.Calls {
		if e.Confidence != "extracted" {
			t.Errorf("edge %s > %s is labelled %q", e.CallerFQN, e.CalleeFQN, e.Confidence)
		}
		out = append(out, strings.TrimPrefix(e.CallerFQN, "ex.com/m")+" > "+strings.TrimPrefix(e.CalleeFQN, "ex.com/m"))
	}
	slices.Sort(out)
	return out
}

// Without its dependencies a package does not compile, but the calls through
// its own types and those of its module are found.
func TestLocalTypesResolvesCallsWithoutDependencies(t *testing.T) {
	root := localTree(t, map[string]string{
		"go.mod": "module ex.com/m\n\ngo 1.22\n\nrequire far.example/dep v1.0.0\n",
		"a.go": `package m

import (
	"fmt"

	"ex.com/m/store"
	"far.example/dep"
)

type S struct {
	db  *store.DB
	dep dep.Client
}

type Runner interface{ Run() }

func (s *S) Start(r Runner) {
	go s.loop()
	defer s.stop()
	s.db.Get("k")
	r.Run()
	s.dep.Unknown()
	fmt.Println(string("x"), len("y"))
	dep.Do(handler)
	append := func() {}
	append()
}

func (s *S) loop() { undefinedName() }
`,
		"b.go":              "package m\n\nfunc (s *S) stop() {}\n\nfunc handler() {}\n",
		"a_test.go":         "package m\n\nfunc newS() *S { return nil }\n\nfunc use() { newS().Start(nil) }\n",
		"gen.go":            "//go:build ignore\n\npackage main\n\nfunc main() { helper() }\n\nfunc helper() {}\n",
		"store/store.go":    "package store\n\nimport _ \"ex.com/m/cycle\"\n\ntype DB struct{}\n\nfunc (d *DB) Get(k string) {}\n",
		"cycle/cycle.go":    "package cycle\n\nimport \"ex.com/m/store\"\n\nfunc F(d *store.DB) { d.Get(\"\") }\n",
		"broken/ok.go":      "package broken\n\ntype T struct{}\n\nfunc (t T) A() { t.B() }\n",
		"broken/half.go":    "package broken\n\nfunc (t T) B() {}\n\nfunc (t T) C() { t.\n",
		"store/x/x_test.go": "package x_test\n\nimport \"ex.com/m/store\"\n\nfunc h(d store.DB) { d.Get(\"\") }\n",
	})
	for rel, want := range map[string][]string{
		"a.go": {
			".S.Start > .Runner.Run", ".S.Start > .S.loop", ".S.Start > .S.stop", ".S.Start > .handler", ".S.Start > /store.DB.Get",
			".S.Start > far.example/dep.Do", ".S.Start > fmt.Println", ".S.loop > .undefinedName",
		},
		"a_test.go":         {".use > .S.Start", ".use > .newS"},
		"gen.go":            {".main > .helper"},
		"cycle/cycle.go":    {"/cycle.F > /store.DB.Get"},
		"broken/ok.go":      {"/broken.T.A > /broken.T.B"},
		"store/x/x_test.go": {"/store/x_test.h > /store.DB.Get"},
	} {
		if got := localCalls(t, root, "ex.com/m", rel); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", rel, got, want)
		}
	}
}

// A tree without go.mod has no import paths, but each package still resolves.
func TestLocalTypesWithoutModule(t *testing.T) {
	root := localTree(t, map[string]string{
		"x/a.go": "package x\n\ntype T struct{}\n\nfunc (t *T) A() { t.B() }\n",
		"x/b.go": "package x\n\nfunc (t *T) B() {}\n",
	})
	if got := localCalls(t, root, "ex.com/m", "x/a.go"); !slices.Equal(got, []string{"/x.T.A > /x.T.B"}) {
		t.Errorf("calls = %q", got)
	}
	var none *LocalTypes
	if none.withFile("x/a.go", nil) {
		t.Error("a nil LocalTypes has no file")
	}
}
