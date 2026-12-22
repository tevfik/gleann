package chunking

import (
	"go/parser"
	"go/token"
	"testing"
)

func TestChunkGoGenericReceiverNames(t *testing.T) {
	src := `package gen

type Set[T comparable] struct{}
func (s *Set[T]) Add(v T) {}

type Map[K comparable, V any] struct{}
func (m *Map[K, V]) Get(k K) V { var z V; return z }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "gen.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	c := NewASTChunker(DefaultASTChunkerConfig())
	chunks := c.ChunkGoFile(fset, f, src, "gen.go")
	hasSetAdd, hasMapGet := false, false
	for _, ch := range chunks {
		if ch.Name == "Set.Add" {
			hasSetAdd = true
		}
		if ch.Name == "Map.Get" {
			hasMapGet = true
		}
		if ch.Name == ".Add" || ch.Name == ".Get" {
			t.Fatalf("generic receiver name dropped: %q", ch.Name)
		}
	}
	if !hasSetAdd || !hasMapGet {
		t.Fatalf("expected Set.Add and Map.Get, got: %+v", chunks)
	}
}
