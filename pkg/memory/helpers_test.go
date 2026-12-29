package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// filterScope returns blocks that are global (Scope=="") or match the given scope.
//
// Hierarchical scope: when the query scope contains a "/" separator (e.g.
// "myorg/backend/feature-x"), the filter also returns blocks scoped to any
// ancestor in the path ("myorg", "myorg/backend"). This enables
// project/repo/branch-level memory inheritance: facts stored at a parent scope
// are automatically visible to all descendants. Global blocks (Scope=="") are
// always visible regardless of scope structure.
//
// Examples (query scope -> visible scopes):
//
//	"myorg/backend/x" -> {"", "myorg", "myorg/backend", "myorg/backend/x"}
//	"acme"            -> {"", "acme"}
//	"" (no scope)     -> all blocks
func filterScope(blocks []Block, scope string) []Block {
	return filterScopeAliases(blocks, scope, nil)
}

// removeExportedFile deletes the regular file name under dir without ever
// following a symlink: the export root is resolved once, then every path
// component below it is Lstat-ed and a symlinked directory or file refuses the
// removal. It reports whether a file was deleted; a missing file is not an
// error.
func removeExportedFile(dir, name string) (bool, error) {
	removed, _, err := removeExportedFileReason(dir, name)
	return removed, err
}

// likeContainsPattern wraps a token in % wildcards, escaping LIKE
// metacharacters so they match literally (paired with ESCAPE '\').
func likeContainsPattern(token string) string {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + esc.Replace(strings.ToLower(token)) + "%"
}

// LegacyScopeNames returns the bare-basename scopes that were already stored
// when the store switched to collision-safe scopes. They stay readable from the
// matching "local:"/"dir:" scope but never receive new blocks.
func (s *Store) LegacyScopeNames() []string {
	var out []string
	for name := range s.legacyScopes {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// EntityNamespaceEmpty reports whether the given index namespace has no rows in entities.
func (s *Store) EntityNamespaceEmpty(ns string) (bool, error) {
	var count int
	err := s.reader.QueryRow(`SELECT count(*) FROM entities WHERE ns = ?`, ns).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("checking entity namespace %s: %w", ns, err)
	}
	return count == 0, nil
}

// Revert reverts a reflection run by ID, deleting the blocks it added.
func (e *SleepTimeEngine) Revert(runID string) (*ChangeSet, error) {
	if e.manager == nil {
		return nil, fmt.Errorf("no manager configured")
	}
	return e.manager.RevertReflection(runID)
}

// RunOnce executes a single sleep-time cycle synchronously. Useful for testing.
func (e *SleepTimeEngine) RunOnce(ctx context.Context) error {
	return e.processCycle(ctx)
}
