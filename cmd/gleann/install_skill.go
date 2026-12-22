package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func getSkillMDContent(indexName string) string {
	idx := indexName
	if idx == "" {
		idx = "<name>"
	}
	res := strings.ReplaceAll(skillMDContent, "@@MEMORY_TOOLS@@\n", mcpMemoryToolLines())
	res = strings.ReplaceAll(res, "@@MCP_TOOLS@@", mcpToolList()+"\n\n"+mcpFullProfileNote)
	res = strings.ReplaceAll(res, "<name>", idx)
	res = strings.ReplaceAll(res, "<index>", idx)
	res = strings.ReplaceAll(res, "<index-name>", idx)
	return res
}

var agentsMDSection = getAgentsMDContent("")

const skillMDContent = `# gleann: Code Intelligence, Search & Memory

## When to use
Always call ` + "`memory_context`" + ` (MCP) or ` + "`gleann memory list`" + ` at session start to recall
persistent facts about this codebase.  Use gleann graph tools before exploring source code.

## Session start checklist
1. ` + "`memory_context`" + ` — load compiled memory window (all tiers)
2. ` + "`gleann graph map --index <name>`" + ` — compact repo map (or read ` + "`GRAPH_REPORT.md`" + ` if one exists)
3. ` + "`gleann index list`" + ` — check available indexes

## Long-term memory

### Tiers
| Tier | Lifetime | Use for |
|------|----------|---------|
| **short** | session | current task, transient notes |
| **medium** | days/sprints | active decisions, sprint goals |
| **long** | permanent | architecture, conventions, team |

### MCP tools
` + "```" + `
@@MEMORY_TOOLS@@
` + "```" + `

### CLI equivalents
` + "```bash" + `
gleann memory remember "fact"               # store in long-term (default)
gleann memory remember "fact" --tag "arch"  # with tag
gleann memory add short "current task: ..."
gleann memory add medium "sprint goal: ..."
gleann memory search "architecture"
gleann memory list --tier long
gleann memory forget "outdated fact"
gleann memory stats
` + "```" + `

### Rotation & housekeeping
` + "```bash" + `
gleann memory summarize --last            # compress last conversation → memory
gleann memory summarize --last --extract  # also extract individual facts
gleann memory prune --age 90d             # remove entries older than 90 days
gleann memory clear --tier short          # wipe session-tier blocks
` + "```" + `

Enable background sleep-time consolidation (Letta-inspired):
` + "```bash" + `
export GLEANN_SLEEPTIME_ENABLED=1
export GLEANN_SLEEPTIME_INTERVAL=30m   # default
gleann serve                           # engine runs in background
` + "```" + `

## Knowledge graph

### Search
` + "```bash" + `
gleann search <index> "query string"              # semantic search
gleann search idx1,idx2 "query"                   # multi-index (comma-separated)
gleann search --all "query"                       # across all indexes
gleann search <index> "query" --rerank            # + cross-encoder reranking
gleann ask    <index> "natural language Q"        # RAG-powered Q&A
gleann index watch <name> --docs ./src/           # auto-sync on file changes
` + "```" + `

### Graph traversal
` + "```bash" + `
gleann graph map      --index <name>                 # compact repo map (stdout)
gleann graph explain  <fqn> --index <name>           # callers, callees, blast radius
gleann graph callers  <fqn> --index <name>           # who calls it
gleann graph deps     <fqn> --index <name>           # what it calls
gleann graph query    <pattern> --index <name>       # find FQNs by pattern, then BFS neighbourhood of the first match
gleann graph path     <from> <to> --index <name>     # shortest dependency path
gleann graph report   --index <name> [--output <path>] # Markdown report (read GRAPH_REPORT.md if one exists)
gleann graph viz      --index <name>                 # interactive HTML graph
` + "```" + `

### OpenAI-compatible proxy
` + "```python" + `
# gleann serve → exposes /v1/chat/completions
import os
from openai import OpenAI
client = OpenAI(base_url="http://localhost:8081/v1", api_key=os.environ["GLEANN_API_TOKEN"])  # gleann token create x
r = client.chat.completions.create(
    model="gleann/<index-name>",
    messages=[{"role": "user", "content": "How does auth work?"}]
)
` + "```" + `

### A2A (Agent-to-Agent) HTTP API
` + "```bash" + `
# gleann serve also exposes the Google A2A protocol
curl -X POST http://localhost:8081/a2a/v1/message:send \
  -H "Authorization: Bearer $GLEANN_API_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"message":{"role":"user","parts":[{"text":"explain validateToken"}]}}'
` + "```" + `

### MCP tools (default profile)
@@MCP_TOOLS@@

`

// skillFrontmatter heads the generic skill. Copilot and OpenClaw both require
// name (the directory name) and a one-line description.
const skillFrontmatter = `---
name: gleann
description: Local code search, code graph and persistent memory with gleann. Use when exploring a codebase or before changing a symbol.
---

`

// skillMarkPrefix starts the last line of a skill file. The line holds a
// checksum of everything before it, which tells an untouched file from an
// edited one.
const skillMarkPrefix = "<!-- gleann:skill "

// releasedSkillHashes identify the skill files written before the checksum
// line existed, by the hash of their text without the index name.
var releasedSkillHashes = map[string]bool{
	"c335b2c523ed3b12": true, // v1.3.0 to v1.6.0
	"888da0d81afa188d": true, // v1.7.0 to v1.8.10
	"e3a293e79154e570": true, // v1.8.11 to v1.9.0
	"f847f956f073ad61": true, // v1.20.0 to v1.20.2
	"804d7f82376a7e9d": true, // v1.21.0 to v1.25.0
	"5da4c17335feb24a": true, // v1.26.0 to v1.29.1
	"a9331e1fd5de22d4": true, // v1.29.2
}

// skillIndexName matches the places of a skill text that hold the index name.
var skillIndexName = regexp.MustCompile(`(--index |gleann search |gleann ask    |index watch |model="gleann/)[^\s"]+`)

func skillHash(s string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:16]
}

// skillFileContent is the complete SKILL.md: frontmatter, text, checksum line.
func skillFileContent(indexName string) string {
	s := skillFrontmatter + getSkillMDContent(indexName)
	return s + skillMarkPrefix + skillHash(s) + " -->\n"
}

// isUntouchedSkill reports whether content is exactly what some version of
// gleann wrote.
func isUntouchedSkill(content string) bool {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if i := strings.LastIndex(content, skillMarkPrefix); i >= 0 {
		return content[i:] == skillMarkPrefix+skillHash(content[:i])+" -->\n"
	}
	return releasedSkillHashes[skillHash(skillIndexName.ReplaceAllString(content, "${1}@"))]
}

// writeSkillFile writes or updates the generic skill at path. A symlink is
// left alone unless --follow-symlink is given, and so is a file the user
// changed.
func writeSkillFile(path, indexName string) error {
	if skipSymlink(os.Stdout, path) {
		return nil
	}
	if old, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(old)) != "" && !isUntouchedSkill(string(old)) {
		fmt.Printf("  ⚠ %s was changed by hand; left unchanged (delete it and install again to get the current version)\n", path)
		return nil
	}
	if err := os.WriteFile(path, []byte(skillFileContent(indexName)), 0o644); err != nil {
		return fmt.Errorf("writing SKILL.md: %w", err)
	}
	fmt.Printf("  • %s\n", path)
	return nil
}

// ─── OpenClaw ─────────────────────────────────────────────────────────────────

func installClaw(dir, home string) error {
	agentsPath := filepath.Join(dir, "AGENTS.md")
	content := getAgentsMDContent(getActiveInstallIndex(dir))
	if err := upsertAgentsSection(os.Stdout, os.Stdout, agentsPath, content); err != nil {
		return fmt.Errorf("writing AGENTS.md: %w", err)
	}
	fmt.Printf("  • %s\n", agentsPath)

	if !installProjectScoped {
		skillDir := filepath.Join(home, ".openclaw", "skills", "gleann")
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			return fmt.Errorf("creating skill dir: %w", err)
		}
		skillPath := filepath.Join(skillDir, "SKILL.md")
		if err := writeSkillFile(skillPath, getActiveInstallIndex(dir)); err != nil {
			return err
		}
	}
	return nil
}

func uninstallClaw(dir, home string) error {
	if !installProjectScoped {
		skillPath := filepath.Join(home, ".openclaw", "skills", "gleann", "SKILL.md")
		_ = removeFileUnlessSymlink(skillPath)
	}
	return removeSharedAgentsSection(dir)
}

// ─── GitHub Copilot CLI ───────────────────────────────────────────────────────

// copilotSkillPath is the personal skill, or the repository's own skill when
// --project or --dir keeps the install out of the home directory.
func copilotSkillPath(dir, home string) string {
	if installProjectScoped {
		return filepath.Join(dir, ".github", "skills", "gleann", "SKILL.md")
	}
	return filepath.Join(home, ".copilot", "skills", "gleann", "SKILL.md")
}

func installCopilot(dir, home string) error {
	skillPath := copilotSkillPath(dir, home)
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		return fmt.Errorf("creating skill dir: %w", err)
	}
	indexName := "" // the personal skill serves every project
	if installProjectScoped {
		indexName = getActiveInstallIndex(dir)
	}
	return writeSkillFile(skillPath, indexName)
}

func uninstallCopilot(dir, home string) error {
	return removeFileUnlessSymlink(copilotSkillPath(dir, home))
}
