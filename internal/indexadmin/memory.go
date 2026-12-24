package indexadmin

import (
	"fmt"
	"os"
	"strings"

	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

// projectScope is the prefix of the scopes that belong to an index
// ("project:<index>").
const projectScope = "project:"

// MemoryTarget returns the memory scope a pin restricts a client to, or "" when
// it restricts none; "all" and "*" restrict nothing. Different targets are an
// error.
func MemoryTarget(pin clientpin.Pin) (string, error) {
	target := ""
	for _, n := range pin.Names() {
		n = memory.NormalizeScope(n)
		if n == "" || memory.IsAllScopesSentinel(n) || n == target {
			continue
		}
		if target != "" {
			return "", fmt.Errorf("access denied: target mismatch between %q and %q", target, n)
		}
		target = n
	}
	return target, nil
}

// CheckMemoryScope refuses a memory scope that belongs to an index outside
// GLEANN_TAGS. "project:<index>" always names an index, which must exist and
// match. Any other scope is free text; it belongs to an index when its first
// path element is the name of one. The empty scope is shared by all.
func CheckMemoryScope(indexDir, scope string) error {
	allowed := AllowedTags()
	scope = memory.NormalizeScope(scope)
	if len(allowed) == 0 || scope == "" {
		return nil
	}
	name, project := scope, false
	if len(scope) >= len(projectScope) && strings.EqualFold(scope[:len(projectScope)], projectScope) {
		name, project = scope[len(projectScope):], true
	}
	name, _, _ = strings.Cut(name, "/")
	entries, err := os.ReadDir(indexDir)
	if err != nil && !os.IsNotExist(err) {
		return ErrIndexForbidden(name) // it cannot be told whose scope this is
	}
	found := false
	for _, e := range entries {
		if !strings.EqualFold(e.Name(), name) {
			continue
		}
		if e.Type().IsRegular() {
			continue
		}
		found = true
		if meta, err := gleann.GetIndexMeta(indexDir, e.Name()); err != nil || !meta.HasAnyTag(allowed) {
			return ErrIndexForbidden(name)
		}
	}
	if project && !found {
		return ErrIndexForbidden(name)
	}
	return nil
}

// MemoryFilter tells which memory blocks a client may use under GLEANN_TAGS;
// nil without a restriction. It is made for one request: it remembers the
// answer for each scope.
func MemoryFilter(indexDir string) func(*memory.Block) bool {
	if len(AllowedTags()) == 0 {
		return nil
	}
	seen := map[string]bool{}
	return func(b *memory.Block) bool {
		ok, known := seen[b.Scope]
		if !known {
			ok = CheckMemoryScope(indexDir, b.Scope) == nil
			seen[b.Scope] = ok
		}
		return ok
	}
}

// OwnMemoryFilter narrows keep (nil: everything) to the blocks of one target
// itself, for changes made by a client that is pinned to it: the shared
// blocks and those of a parent scope can be read, but are not its own.
func OwnMemoryFilter(target string, keep func(*memory.Block) bool) func(*memory.Block) bool {
	if target == "" {
		return keep
	}
	return func(b *memory.Block) bool {
		return IsTargetScope(b.Scope, target) && (keep == nil || keep(b))
	}
}

// IsTargetScope reports whether scope is the memory of target: its name or
// "project:<name>".
func IsTargetScope(scope, target string) bool {
	return strings.EqualFold(scope, target) || strings.EqualFold(scope, projectScope+target)
}
