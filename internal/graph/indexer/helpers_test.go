package indexer

import (
	"fmt"
	"strings"
	"time"

	gtypes "github.com/tevfik/gleann/internal/graph/types"
	"github.com/tevfik/gleann/modules/chunking"
)

// extractFile keeps the historical entry point for a single-module tree.
func extractFile(module, root, absPath, source string, r *ExactResolver) FileGraph {
	return extractFileWithModules(module, root, absPath, source, r, nil, nil)
}

// goDeclAnchors maps chunk symbol names to their declaration positions.
// Naming mirrors the chunker's chunkGo: functions as Name / Receiver.Name,
// type/var/const declarations by the names they declare.
func goDeclAnchors(relPath, source string) map[string]goAnchor {
	return goDeclAnchorsOf(parseGoSyntax(relPath, source))
}

// collectGoCallQueries inspects Go source with go/ast and returns CALLS edges
// plus callee stub symbols (to be batched into a transaction by the caller).
func collectGoCallQueries(module, relPath, source string, chunks []chunking.CodeChunk) (nodes []gtypes.SymbolNode, edges []gtypes.EdgeCalls, err error) {
	return collectGoCallQueriesOf(parseGoSyntax(relPath, source), module, relPath, chunks)
}

// collectGoImplementsEdges inspects Go source with go/ast and returns
// IMPLEMENTS edges based on:
//   - Struct embedding an interface type (explicit embedding)
//   - Interface embedding another interface
//
// Also extracts REFERENCES edges from:
//   - Function parameter types referencing imported/local types
//   - Function return types referencing imported/local types
//   - Struct field types referencing imported/local types
func collectGoImplementsEdges(module, relPath, source string, chunks []chunking.CodeChunk) (
	impls []gtypes.EdgeImplements, refs []gtypes.EdgeReferences, extraSyms []gtypes.SymbolNode,
) {
	return collectGoImplementsEdgesOf(parseGoSyntax(relPath, source), module, relPath, chunks)
}

// detectSourceHint inspects the bytes immediately preceding a symbol's
// start line and upgrades the hint when language-specific markers are
// found. The chunker collapses many language constructs (Python
// decorated_definition, Rust pub/impl, TS/JS export_statement, C++
// virtual/abstract) into bare "function"/"struct"/"class" kinds, so
// the kind alone under-weights the most important symbols.
//
// This is a small, bounded scan: at most 5 lines, early-exit on first
// match. It runs once per symbol (not per AST node) so the cost is
// amortised away.
func detectSourceHint(lang chunking.Language, source string, startLine int, kindHint string) string {
	if startLine <= 0 || source == "" {
		return kindHint
	}
	return detectSourceHintLines(lang, strings.Split(source, "\n"), startLine, kindHint)
}

// loadExactDirs is LoadExactDirs with the bound of the go/packages load as a
// parameter.
func loadExactDirs(module, root string, dirs []string, timeout time.Duration) (*ExactResolver, error) {
	mods, err := DiscoverModules(root)
	if err != nil {
		return nil, fmt.Errorf("discovering Go modules: %w", err)
	}
	return loadExactDirsModules(mods, module, dirs, timeout)
}

// LoadExactDirs is LoadExactDirsModules for one load of a tree.
func LoadExactDirs(module, root string, dirs []string) (*ExactResolver, error) {
	return loadExactDirs(module, root, dirs, exactSyncLoadTimeout)
}
