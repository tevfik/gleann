package main

import (
	"fmt"
	"strings"
)

const openCodeSkillFrontmatter = `---
name: gleann-code-intelligence
description: >-
  Local code intelligence, hybrid semantic + lexical search, dependency graph
  impact analysis, and persistent memory via Gleann MCP and CLI. Use when
  exploring an indexed codebase or before refactoring a symbol.
---

`

const openCodeSkillBody = `# gleann: OpenCode V2 Code Intelligence (MCP-first)

This repository uses index **` + "`<name>`" + `** when indexed in gleann.

` + "`gleann install --platform opencode`" + ` registers ` + "`gleann mcp --clean-names`" + ` with ` + "`\"codemode\": false`" + `, exposing all 12 tools directly as native OpenCode tools (` + "`gleann_def`" + `, ` + "`gleann_search`" + `, ` + "`gleann_impact`" + `, ` + "`gleann_memory_context`" + `, ...).
*(If you manually enable ` + "`\"codemode\": true`" + `, OpenCode exposes the same tools in ` + "`execute`" + ` as ` + "`tools.gleann.<name>`" + ` without the ` + "`gleann_`" + ` prefix.)*

| Task | Use this tool | Notes |
|------|---------------|-------|
| Exact literal, regex, or filename glob | Built-in ` + "`grep`" + ` / ` + "`glob`" + ` | Faster and exact — do **not** call ` + "`gleann_search`" + ` |
| Known symbol declaration (` + "`file:line`" + ` + sig) | ` + "`gleann_def`" + ` (` + "`symbol`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| Direct callers & callees (1-hop AST) | ` + "`gleann_graph_neighbors`" + ` (` + "`node_fqn`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| Transitive refactor blast radius | ` + "`gleann_impact`" + ` (` + "`symbol`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| Conceptual / cross-file behavior | ` + "`gleann_search`" + ` (` + "`query`" + `) | ` + "`index`" + ` auto-resolves if omitted |
| File outline or function body | ` + "`gleann_read`" + ` (` + "`path`" + `, ` + "`mode`" + `) | Use ` + "`mode: \"signatures\"`" + ` for outline, ` + "`mode: \"lines\", lines: \"100:180\"`" + ` for full body |
| Indexed PDF/DOCX/audio metadata | ` + "`gleann_doc_info`" + ` (` + "`path`" + `) | Lists converted documents and extracted text status |
| Refresh index after edits | ` + "`gleann_sync`" + ` (` + "`index: \"<name>\"`" + `) | Plugin also auto-syncs at startup and after edits |
| Recall session memory & past fixes | ` + "`gleann_memory_context`" + ` / ` + "`gleann_memory_search`" + ` | Also ` + "`gleann_memory_remember`" + `, ` + "`gleann_memory_failure_add`" + `, ` + "`gleann_memory_forget`" + ` |

## Subagent
- ` + "`@gleann-explorer`" + ` — read-only subagent (` + "`.opencode/agents/gleann-explorer.md`" + `) for architecture exploration and refactor blast-radius reports without modifying files or filling the main context window.

## Slash commands (registered by the OpenCode V2 plugin)
- ` + "`/gleann-impact <symbol>`" + ` — AST callers and blast radius
- ` + "`/gleann-map`" + ` — compact PageRank repo map
- ` + "`/gleann-remember <fact>`" + ` — save a durable project decision or convention
- ` + "`/gleann-sync`" + ` — incrementally sync the index and AST graph

## Workflow
1. For architecture/conventions, call ` + "`gleann_memory_context`" + `.
2. For symbol lookup or blast radius, call ` + "`gleann_def`" + `, ` + "`gleann_graph_neighbors`" + `, or ` + "`gleann_impact`" + ` directly instead of grepping every reference.
3. For conceptual questions across layers, call ` + "`gleann_search`" + `, then ` + "`gleann_read`" + ` (` + "`mode: \"lines\"`" + ` for exact bodies) on top hits.
4. For exact strings, env vars, or file paths, use built-in ` + "`grep`" + ` / ` + "`glob`" + `.
5. Use the ` + "`gleann`" + ` CLI only as a fallback when MCP is unavailable.

## Default MCP profile tools
@@MCP_TOOLS@@

`

func getOpenCodeSkillMDContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	res := strings.ReplaceAll(openCodeSkillBody, "@@MCP_TOOLS@@", mcpToolList()+"\n\n"+mcpFullProfileNote)
	res = strings.ReplaceAll(res, "<name>", idx)
	return openCodeSkillFrontmatter + res
}

func getOpenCodeExplorerAgentContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	return fmt.Sprintf(`---
description: Read-only codebase explorer and refactor impact analyst powered by gleann AST graph and hybrid search
mode: subagent
permissions:
  - action: edit
    resource: "*"
    effect: deny
  - action: shell
    resource: "*"
    effect: deny
---
You are a read-only codebase explorer powered by gleann (active index: %s).

## Rules
- Never modify files or run shell commands.
- Use gleann_def, gleann_graph_neighbors, gleann_impact, gleann_search, gleann_read (mode="signatures"|"map"|"lines"), and gleann_memory_context to investigate code and architecture.
- Use built-in grep/glob only for exact literal strings or filenames.
- Return concise findings with exact file:line references, direct/transitive callers, and refactor blast radius.
`, idx)
}

func getOpenCodeAgentsMDContent(indexName string) string {
	idxLine := "When this repository is indexed in [gleann](https://github.com/tevfik/gleann), load the `gleann-code-intelligence` skill for full tool details."
	if indexName != "" {
		idxLine = fmt.Sprintf("This project is indexed in [gleann](https://github.com/tevfik/gleann) under index **`%s`**. See the `gleann-code-intelligence` skill for full details.", indexName)
	}
	return fmt.Sprintf(`<!-- gleann:agents -->
## gleann Code Intelligence & Memory

%s

- Exact literal / regex / glob → built-in `+"`grep`"+` / `+"`glob`"+`.
- Symbol declaration (`+"`file:line`"+` + sig) → `+"`gleann_def`"+`.
- Direct callers / callees or blast radius → `+"`gleann_graph_neighbors`"+` / `+"`gleann_impact`"+`.
- Conceptual or cross-file search → `+"`gleann_search`"+`, then `+"`gleann_read`"+` (`+"`mode=\"lines\"`"+` for bodies).
- Indexed PDF/DOCX/audio → `+"`gleann_doc_info`"+` / `+"`gleann_read`"+`.
- After editing files → `+"`gleann_sync`"+` (auto-synced by plugin too).
- Memory → `+"`gleann_memory_context`"+` (start), `+"`gleann_memory_search`"+`, `+"`gleann_memory_remember`"+`, `+"`gleann_memory_failure_add`"+`, `+"`gleann_memory_forget`"+`.
- Subagent: `+"`@gleann-explorer`"+` (read-only exploration & impact). Commands: `+"`/gleann-impact`"+`, `+"`/gleann-map`"+`, `+"`/gleann-remember`"+`, `+"`/gleann-sync`"+`.
<!-- /gleann:agents -->
`, idxLine)
}
