//go:build cgo && treesitter

package indexing

import (
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var cTwins = map[string]string{
	"c/main.c": "#include \"api.h\"\nstatic int helper(int a) {\n  return one(a);\n}\nstatic int one(int a) {\n  return a;\n}\nint main(void) {\n  shared();\n  return helper(1);\n}\n",
	"c/util.c": "#include \"api.h\"\nstatic int helper(int a) {\n  return two(a);\n}\nstatic int two(int a) {\n  return a;\n}\nint shared(void) {\n  return helper(2);\n}\n",
	"p/a.py":   "def helper():\n    alpha()\n\ndef alpha():\n    pass\n\ndef run_a():\n    helper()\n",
	"p/b.py":   "def helper():\n    beta()\n\ndef beta():\n    pass\n\ndef run_b():\n    helper()\n",
}

// The helper of each file is a symbol of its own, called by its own file.
func TestGraphStaticFunctionsOfOneNamePerFile(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeTreeFiles(t, docs, cTwins)
	buildFormat2(t, env, docs)
	db := openGraphDB(t, env)
	want := []string{
		"c/main.c:helper > c/main.c:one",
		"c/main.c:main > c/main.c:helper",
		"c/main.c:main > c/util.c:shared",
		"c/util.c:helper > c/util.c:two",
		"c/util.c:shared > c/util.c:helper",
		"p/a.py:helper > p/a.py:alpha",
		"p/a.py:run_a > p/a.py:helper",
		"p/b.py:helper > p/b.py:beta",
		"p/b.py:run_b > p/b.py:helper",
	}
	if got := callEdges(t, db); !slices.Equal(got, want) {
		t.Errorf("calls:\n got %q\nwant %q", got, want)
	}

	// The owner of the plain name loses it.
	writeFile(t, filepath.Join(docs, "p", "a.py"), "def alpha():\n    pass\n")
	if err := os.Remove(filepath.Join(docs, "c", "main.c")); err != nil {
		t.Fatal(err)
	}
	syncG(t, env)
	if n := countRows(t, db, `SELECT count(*) FROM symbols WHERE fqn LIKE '%/b.py.%' OR fqn LIKE '%/util.c.%'`); n != 0 {
		t.Errorf("%d declaration(s) left alone still carry the FQN of a twin: %q", n, graphRows(t, db))
	}
	sameAsFreshBuild(t, env, docs, "owners gone")
}

// A prototype in a header is not a second function: callers go to the
// definition, whichever file comes first.
func TestGraphPrototypeIsNoTwin(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeTreeFiles(t, docs, map[string]string{
		"s/api.hpp":  "#pragma once\nint shared(int a);\n",
		"s/impl.cpp": "#include \"api.hpp\"\nint shared(int a) {\n  return a;\n}\n",
		"s/use.cpp":  "#include \"api.hpp\"\nint use() {\n  return shared(1);\n}\n",
	})
	buildFormat2(t, env, docs)
	db := openGraphDB(t, env)
	if got, want := callEdges(t, db), []string{"s/use.cpp:use > s/impl.cpp:shared"}; !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
	writeFile(t, filepath.Join(docs, "s", "use.cpp"), "#include \"api.hpp\"\n\nint use() {\n  return shared(2);\n}\n")
	syncG(t, env)
	sameAsFreshBuild(t, env, docs, "caller edited")
}

// K2: an edit of the caller alone kept no edge to a method of another file.
func TestGraphSyncKeepsCallsToMembersOfOtherFiles(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeTreeFiles(t, docs, map[string]string{
		"pkg/a.py": "class Store:\n    def load(self):\n        pass\n",
		"pkg/d.py": "def run_d(s):\n    return s.load()\n",
	})
	buildFormat2(t, env, docs)
	db := openGraphDB(t, env)
	want := []string{"pkg/d.py:run_d > pkg/a.py:Store::load"}
	if got := callEdges(t, db); !slices.Equal(got, want) {
		t.Fatalf("after the build: %q", got)
	}
	for _, src := range []string{"# note\ndef run_d(s):\n    return s.load()\n", "def run_d(s):\n    x = 1\n    return s.load()\n"} {
		writeFile(t, filepath.Join(docs, "pkg", "d.py"), src)
		syncG(t, env)
		if got := callEdges(t, db); !slices.Equal(got, want) {
			t.Errorf("after an edit of the caller: %q, want %q", got, want)
		}
	}
	writeFile(t, filepath.Join(docs, "pkg", "e.py"), "def run_e(s):\n    return s.load()\n")
	syncG(t, env)
	if got := callEdges(t, db); len(got) != 2 {
		t.Errorf("a new caller has no edge: %q", got)
	}
	sameAsFreshBuild(t, env, docs, "members")
}

// Whatever order declarations appear and go in, a synced graph is the graph of
// a new build.
func TestGraphSyncEqualsBuildOverRandomEdits(t *testing.T) {
	steps, seeds := 5, []int64{1, 2, 3}
	if testing.Short() {
		steps, seeds = 3, seeds[:1]
	}
	names := []string{"helper", "load", "run"}
	files := []string{"p/a.py", "p/b.py", "p/c.py", "c/a.c", "c/b.c", "c/c.c", "w/a.ts", "w/b.ts",
		"s/a.cpp", "s/b.cpp", "s/api.hpp", "g/a.go", "g/b.go", "g/c_test.go"}
	for _, seed := range seeds {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(rand.NewSource(seed))
			source := func(file string) string {
				src := map[string]string{"g/a.go": "package g\n\n", "g/b.go": "package g\n\n", "g/c_test.go": "package g_test\n\n"}[file]
				for _, n := range names {
					if rnd.Intn(3) == 0 {
						continue
					}
					callee := names[rnd.Intn(len(names))]
					switch filepath.Ext(file) {
					case ".py":
						if rnd.Intn(3) == 0 {
							src += "class K_" + n + ":\n    def " + n + "(self):\n        " + callee + "()\n\n"
						} else {
							src += "def " + n + "():\n    " + callee + "()\n\n"
						}
					case ".c":
						src += "static int " + n + "(void) {\n  return " + callee + "();\n}\n"
					case ".cpp":
						src += "int " + n + "() {\n  return " + callee + "();\n}\n"
					case ".hpp":
						src += "int " + n + "();\n"
					case ".go":
						src += "func " + n + "() { " + callee + "() }\n\n"
					case ".ts":
						if rnd.Intn(2) == 0 {
							src += "const " + n + " = () => {\n  " + callee + "();\n};\n"
						} else {
							src += "function " + n + "() {\n  " + callee + "();\n}\n"
						}
					}
				}
				return src + map[string]string{".py": "X = 1\n", ".c": "int filler;\n", ".ts": "let filler = 1;\n", ".cpp": "int filler;\n", ".hpp": "int filler;\n", ".go": "type filler int\n"}[filepath.Ext(file)]
			}
			env := newEnv(t)
			docs := t.TempDir()
			for _, f := range files {
				writeFile(t, filepath.Join(docs, f), source(f))
			}
			buildFormat2(t, env, docs)
			for step := 0; step < steps && !t.Failed(); step++ {
				for i := 0; i < 1+rnd.Intn(3); i++ {
					f := files[rnd.Intn(len(files))]
					if rnd.Intn(4) == 0 {
						_ = os.Remove(filepath.Join(docs, f))
					} else {
						writeFile(t, filepath.Join(docs, f), source(f))
					}
				}
				syncG(t, env)
				sameAsFreshBuild(t, env, docs, "step")
			}
		})
	}
}
