package main

import (
	"strings"
	"testing"
)

// graph and def answer for the symbol asked for, before and after a sync.
func TestCLIGraphAnswersForTheSymbolAskedFor(t *testing.T) {
	e := newCLIEnv(t)
	e.write("go.mod", "module example.com/go3\n\ngo 1.21\n")
	e.write("x/x.go", "package x\n\nfunc helper() {}\n")
	e.write("y/y.go", "package y\n\nfunc helper() {}\n\nfunc RunY() { helper() }\n")
	e.write("y/z.go", "package y\n\nfunc Deep() { RunY() }\n\nvar Cmd = struct{ Run func() }{Run: func() { runCmd() }}\n\nfunc runCmd() {}\n")
	e.build("go3", "--graph")

	check := func(step string) {
		t.Helper()
		r := e.run("graph", "callers", "example.com/go3/x.helper", "--index", "go3")
		if strings.Contains(r.Out, "RunY") {
			t.Errorf("%s: callers of x.helper are those of y.helper:\n%s", step, r.Out)
		}
		r = e.run("graph", "explain", "example.com/go3/x.helper", "--index", "go3")
		if strings.Contains(r.Out, "RunY") || strings.Contains(r.Out, "Deep") {
			t.Errorf("%s: explain of x.helper shows y.helper:\n%s", step, r.Out)
		}
		r = e.run("graph", "callers", "example.com/go3/y.helper", "--index", "go3")
		mustContain(t, step+": callers of y.helper", r.Out, "RunY")
		r = e.run("graph", "callers", "runCmd", "--index", "go3")
		mustContain(t, step+": callers of runCmd", r.Out, "y.Cmd")
	}
	check("build")
	e.write("y/z.go", "package y\n\n// Deep goes deeper.\nfunc Deep() { RunY() }\n\nvar Cmd = struct{ Run func() }{Run: func() { runCmd() }}\n\nfunc runCmd() {}\n")
	wantExit(t, e.run("index", "sync", "go3"), 0)
	check("sync")

	// Without a graph, def reads the passages.
	e.write("y/make.go", "package y\n\nimport \"example.com/go3/p\"\n\nfunc Make() p.Gamma {\n\treturn p.Gamma{}\n}\n")
	e.build("nograph")
	r := e.run("def", "Gamma", "--index", "nograph")
	if strings.Contains(r.combined(), "func Make") {
		t.Errorf("def Gamma reports a function returning it:\n%s", r.combined())
	}
	r = e.run("def", "Make", "--index", "nograph")
	mustContain(t, "def Make", r.Out, "func Make() p.Gamma")
}
