package main

import (
	"fmt"
	"os"
	"path/filepath"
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
from openai import OpenAI
client = OpenAI(base_url="http://localhost:8080/v1", api_key=os.environ["GLEANN_API_TOKEN"])  # gleann token create x
r = client.chat.completions.create(
    model="gleann/<index-name>",
    messages=[{"role": "user", "content": "How does auth work?"}]
)
` + "```" + `

### A2A (Agent-to-Agent) HTTP API
` + "```bash" + `
# gleann serve also exposes the Google A2A protocol
curl -X POST http://localhost:8080/a2a/v1/message:send \
  -H 'Content-Type: application/json' \
  -d '{"message":{"role":"user","parts":[{"text":"explain validateToken"}]}}'
` + "```" + `

### MCP tools (default profile)
@@MCP_TOOLS@@

`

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
		skillContent := getSkillMDContent(getActiveInstallIndex(dir))
		if err := os.WriteFile(skillPath, []byte(skillContent), 0o644); err != nil {
			return fmt.Errorf("writing SKILL.md: %w", err)
		}
		fmt.Printf("  • %s\n", skillPath)
	}
	return nil
}

func uninstallClaw(dir, home string) error {
	if !installProjectScoped {
		skillPath := filepath.Join(home, ".openclaw", "skills", "gleann", "SKILL.md")
		_ = os.Remove(skillPath)
	}
	return removeAgentsSection(filepath.Join(dir, "AGENTS.md"))
}

// ─── GitHub Copilot CLI ───────────────────────────────────────────────────────

func installCopilot(dir, home string) error {
	skillDir := filepath.Join(home, ".copilot", "skills", "gleann")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return fmt.Errorf("creating skill dir: %w", err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte(getSkillMDContent("")), 0o644); err != nil {
		return fmt.Errorf("writing SKILL.md: %w", err)
	}
	fmt.Printf("  • %s\n", skillPath)
	return nil
}

func uninstallCopilot(dir, home string) error {
	if err := os.Remove(filepath.Join(home, ".copilot", "skills", "gleann", "SKILL.md")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
