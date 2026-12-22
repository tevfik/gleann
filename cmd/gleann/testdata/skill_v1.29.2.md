# gleann: Code Intelligence, Search & Memory

## When to use
Always call `memory_context` (MCP) or `gleann memory list` at session start to recall
persistent facts about this codebase.  Use gleann graph tools before exploring source code.

## Session start checklist
1. `memory_context` — load compiled memory window (all tiers)
2. `gleann graph map --index <name>` — compact repo map (or read `GRAPH_REPORT.md` if one exists)
3. `gleann index list` — check available indexes

## Long-term memory

### Tiers
| Tier | Lifetime | Use for |
|------|----------|---------|
| **short** | session | current task, transient notes |
| **medium** | days/sprints | active decisions, sprint goals |
| **long** | permanent | architecture, conventions, team |

### MCP tools
```
memory_context              → compiled <memory_context> window for LLM injection
memory_remember content=... tier=long|medium|short label=... tags=[...]
memory_forget   id_or_query=...
memory_search   query=...
memory_failure_add command=... error=... fix=... paths=[...]
```

### CLI equivalents
```bash
gleann memory remember "fact"               # store in long-term (default)
gleann memory remember "fact" --tag "arch"  # with tag
gleann memory add short "current task: ..."
gleann memory add medium "sprint goal: ..."
gleann memory search "architecture"
gleann memory list --tier long
gleann memory forget "outdated fact"
gleann memory stats
```

### Rotation & housekeeping
```bash
gleann memory summarize --last            # compress last conversation → memory
gleann memory summarize --last --extract  # also extract individual facts
gleann memory prune --age 90d             # remove entries older than 90 days
gleann memory clear --tier short          # wipe session-tier blocks
```

Enable background sleep-time consolidation (Letta-inspired):
```bash
export GLEANN_SLEEPTIME_ENABLED=1
export GLEANN_SLEEPTIME_INTERVAL=30m   # default
gleann serve                           # engine runs in background
```

## Knowledge graph

### Search
```bash
gleann search <name> "query string"              # semantic search
gleann search idx1,idx2 "query"                   # multi-index (comma-separated)
gleann search --all "query"                       # across all indexes
gleann search <name> "query" --rerank            # + cross-encoder reranking
gleann ask    <name> "natural language Q"        # RAG-powered Q&A
gleann index watch <name> --docs ./src/           # auto-sync on file changes
```

### Graph traversal
```bash
gleann graph map      --index <name>                 # compact repo map (stdout)
gleann graph explain  <fqn> --index <name>           # callers, callees, blast radius
gleann graph callers  <fqn> --index <name>           # who calls it
gleann graph deps     <fqn> --index <name>           # what it calls
gleann graph query    <pattern> --index <name>       # find FQNs by pattern, then BFS neighbourhood of the first match
gleann graph path     <from> <to> --index <name>     # shortest dependency path
gleann graph report   --index <name> [--output <path>] # Markdown report (read GRAPH_REPORT.md if one exists)
gleann graph viz      --index <name>                 # interactive HTML graph
```

### OpenAI-compatible proxy
```python
# gleann serve → exposes /v1/chat/completions
from openai import OpenAI
client = OpenAI(base_url="http://localhost:8080/v1", api_key=os.environ["GLEANN_API_TOKEN"])  # gleann token create x
r = client.chat.completions.create(
    model="gleann/<name>",
    messages=[{"role": "user", "content": "How does auth work?"}]
)
```

### A2A (Agent-to-Agent) HTTP API
```bash
# gleann serve also exposes the Google A2A protocol
curl -X POST http://localhost:8080/a2a/v1/message:send \
  -H 'Content-Type: application/json' \
  -d '{"message":{"role":"user","parts":[{"text":"explain validateToken"}]}}'
```

### MCP tools (default profile)
`gleann_search` · `gleann_read` · `gleann_doc_info` · `gleann_def` · `gleann_graph_neighbors` · `gleann_impact` · `gleann_sync` · `memory_remember` · `memory_failure_add` · `memory_context` · `memory_search` · `memory_forget`

`gleann mcp` exposes only these tools by default (the `core` profile). For more (RAG Q&A, multi-index search, whole-document reading, knowledge-graph editing, memory listing), start the server with `gleann mcp --tools full` or set `GLEANN_TOOLS=full`; `--tools a,b,c` selects individual tools.

