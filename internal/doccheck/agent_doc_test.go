package doccheck

import (
	"fmt"
	"go/ast"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var backtickName = regexp.MustCompile("`([a-z0-9_-]+)`")

// TestA2ASkillsMatchDoc keeps the skill table of docs/a2a.md equal to the
// skills the server registers.
func TestA2ASkillsMatchDoc(t *testing.T) {
	root := repoRoot(t)
	code := map[string]bool{}
	ast.Inspect(parseFile(t, filepath.Join(root, "internal/server/a2a_handler.go")), func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && strings.HasSuffix(callName(c), ".RegisterSkill") && len(c.Args) > 0 {
			if s, ok := stringArg(c.Args[0]); ok {
				code[s] = true
			}
		}
		return true
	})
	if len(code) == 0 {
		t.Fatal("found no registered A2A skills; the scanner is broken")
	}
	section, ok := sectionByTitle(readFile(t, filepath.Join(root, "docs/a2a.md")), "Agent Card")
	if !ok {
		t.Fatal("docs/a2a.md has no Agent Card section")
	}
	docs := map[string]bool{}
	for _, line := range strings.Split(section, "\n") {
		if m := backtickName.FindStringSubmatch(line); m != nil && strings.HasPrefix(line, "| `") {
			docs[m[1]] = true
		}
	}
	diff(t, "A2A skills", code, docs, "docs/a2a.md")
}

// TestMCPCoreProfileMatchesDoc keeps the core tool list of docs/mcp.md, and
// the number next to it, equal to toolEnabledForProfile.
func TestMCPCoreProfileMatchesDoc(t *testing.T) {
	root := repoRoot(t)
	code := map[string]bool{}
	ast.Inspect(parseFile(t, filepath.Join(root, "internal/mcp/profile.go")), func(n ast.Node) bool {
		if c, ok := n.(*ast.CaseClause); ok {
			for _, e := range c.List {
				if s, ok := stringArg(e); ok {
					code[s] = true
				}
			}
		}
		return true
	})
	if len(code) == 0 {
		t.Fatal("found no core profile tools; the scanner is broken")
	}
	text := readFile(t, filepath.Join(root, "docs/mcp.md"))
	_, rest, ok := strings.Cut(text, "The `core` profile exposes:")
	if !ok {
		t.Fatal("docs/mcp.md no longer lists the core profile")
	}
	line, _, _ := strings.Cut(rest, "\n")
	docs := map[string]bool{}
	for _, m := range backtickName.FindAllStringSubmatch(line, -1) {
		docs[m[1]] = true
	}
	diff(t, "core profile tools", code, docs, "docs/mcp.md")
	if want := fmt.Sprintf("%d essential tools", len(code)); !strings.Contains(text, want) {
		t.Errorf("docs/mcp.md should say %q", want)
	}
}
