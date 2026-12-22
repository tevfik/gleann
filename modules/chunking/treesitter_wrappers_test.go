//go:build cgo && treesitter

package chunking

import (
	"strings"
	"testing"
)

func TestTreeSitterDecoratedAndExportedClassesNoDuplicateScope(t *testing.T) {
	config := DefaultASTChunkerConfig()
	config.AddLineNumbers = false

	pySrc := `@dataclass
class Foo:
    def bar(self):
        return 1
`
	pyChunks := treeSitterChunk(pySrc, "foo.py", LangPython, config)
	if len(pyChunks) == 0 {
		t.Fatal("expected Python chunks")
	}
	hasFoo, hasBar := false, false
	for _, ch := range pyChunks {
		if strings.Contains(ch.Name, "Foo::Foo") {
			t.Fatalf("duplicate wrapper class scope in Python chunk: %q (type=%s)", ch.Name, ch.NodeType)
		}
		if ch.Name == "Foo" {
			hasFoo = true
		}
		if ch.Name == "Foo::bar" {
			hasBar = true
		}
	}
	if !hasFoo || !hasBar {
		t.Fatalf("expected Foo and Foo::bar, got: %+v", pyChunks)
	}

	tsSrc := `export class Service {
  run() {
    return 1;
  }
}

export default class App {
  start() {
    return 2;
  }
}
`
	tsChunks := treeSitterChunk(tsSrc, "service.ts", LangTypeScript, config)
	if len(tsChunks) == 0 {
		t.Fatal("expected TypeScript chunks")
	}
	hasSvc, hasRun, hasApp, hasStart := false, false, false, false
	for _, ch := range tsChunks {
		if strings.Contains(ch.Name, "Service::Service") || strings.Contains(ch.Name, "App::App") {
			t.Fatalf("duplicate wrapper class scope in TypeScript chunk: %q (type=%s)", ch.Name, ch.NodeType)
		}
		switch ch.Name {
		case "Service":
			hasSvc = true
		case "Service::run":
			hasRun = true
		case "App":
			hasApp = true
		case "App::start":
			hasStart = true
		}
	}
	if !hasSvc || !hasRun || !hasApp || !hasStart {
		t.Fatalf("missing expected TS chunks (svc=%v run=%v app=%v start=%v): %+v", hasSvc, hasRun, hasApp, hasStart, tsChunks)
	}
}
