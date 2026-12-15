package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIDocRead_SectionFlag(t *testing.T) {
	e := newCLIEnv(t)
	e.seedDocIndex("demo", nil)

	docPath := filepath.Join(e.Docs, "architecture.md")
	e.write("architecture.md", strings.Join([]string{
		"# Platform Guide",
		"",
		"Top-level intro.",
		"",
		"## Storage Engine",
		"",
		"Uses SQLite WAL mode.",
		"",
		"### Compaction",
		"",
		"Runs nightly at 02:00 UTC.",
		"",
		"## Networking",
		"",
		"HTTP/2 with TLS 1.3.",
	}, "\n"))

	// 1. Select by short section ID (s0.0 = Storage Engine + nested Compaction).
	r := e.run("doc", "read", docPath, "--section", "s0.0")
	wantExit(t, r, 0)
	mustContain(t, "section by ID", r.Out, "Storage Engine", "Uses SQLite WAL mode.", "Runs nightly at 02:00 UTC.")
	if strings.Contains(r.Out, "HTTP/2 with TLS 1.3.") {
		t.Errorf("section read leaked sibling section:\n%s", r.Out)
	}

	// 2. Select by heading title (case-insensitive).
	r = e.run("doc", "read", docPath, "--section", "networking")
	wantExit(t, r, 0)
	mustContain(t, "section by title", r.Out, "Networking", "HTTP/2 with TLS 1.3.")
	if strings.Contains(r.Out, "SQLite WAL") {
		t.Errorf("section read by title leaked unrelated section:\n%s", r.Out)
	}

	// 3. Unknown section returns exit code 1 with clear error.
	r = e.run("doc", "read", docPath, "--section", "nonexistent-section")
	wantExit(t, r, 1)
	mustContain(t, "unknown section error", r.Err, "nonexistent-section")
}

func TestCLIAsk_TreeSearchFlagHelpAndValidation(t *testing.T) {
	e := newCLIEnv(t)

	r := e.run("ask", "--help")
	wantExit(t, r, 0)
	mustContain(t, "ask help lists --tree-search", r.Err, "--tree-search")
}
