# MCP Server Guide & Platform Install

Gleann includes a built-in [Model Context Protocol (MCP)](https://modelcontextprotocol.io/) server that exposes your indexed knowledge base to AI editors like Cursor, Windsurf, Claude Desktop, and others.

## Zero-Friction MCP Installer (`gleann mcp install`)

To immediately configure gleann's MCP server for AI agents and editors without editing configuration files manually, run:

```bash
# Configure all targets (Claude Code, Cursor, Gemini/Antigravity, VS Code, OpenCode)
gleann mcp install --target all

# Or configure a specific client:
gleann mcp install --target claude-code   # Merges into ~/.claude.json
gleann mcp install --target cursor        # Merges into ~/.cursor/mcp.json
gleann mcp install --target gemini        # Merges into ~/.gemini/config/mcp_config.json (alias: antigravity)
gleann mcp install --target vscode        # Merges into .vscode/mcp.json
gleann mcp install --target opencode      # Merges into ~/.config/opencode/opencode.json, writes AGENTS.md there
```

The installer parses existing JSON configuration files, cleanly merges `gleann` under `mcpServers` (OpenCode: `mcp.servers`, VS Code: `servers`), preserves all other configured tools and settings, and automatically backs up corrupt files to `.bak`. A `.vscode/mcp.json` or `opencode.json` that is not plain JSON is reported and left unchanged. Depending on the target it also updates Claude Desktop, a workspace `.cursor/`, the Antigravity IDE and Roo Code when their directories exist. `--bin <path>` sets the binary to register and `--name <name>` the server name.

## One-command Platform Setup (`gleann install`)

The `gleann install` command auto-detects your AI coding platform and writes its integration files in one step: instructions for every platform, plus an MCP config, hook, skill or plugin where the table below lists one.

```bash
# Auto-detect and install for all platforms found in the current directory
gleann install

# Install for a specific platform (the name can also be given positionally:
# `gleann install claude` is the same as `gleann install --platform claude`)
gleann install --platform opencode
gleann install --platform claude
gleann install --platform cursor
gleann install --platform codex
gleann install --platform gemini
gleann install --platform claw      # OpenClaw
gleann install --platform aider
gleann install --platform copilot   # GitHub Copilot CLI
gleann install --platform windsurf  # Windsurf IDE
gleann install --platform cline     # Cline / Roo Code
gleann install --platform amp       # Amp
gleann install --platform kiro      # Kiro IDE
gleann install --platform amazonq   # Amazon Q Developer
gleann install --platform continue  # Continue
gleann install --platform zed       # Zed IDE
gleann install --platform neovim    # Neovim
gleann install --platform jetbrains # JetBrains IDEs (.junie)
gleann install --platform agents    # Any tool that reads AGENTS.md

# List all supported platforms and detection status
gleann install --list

# Remove integration files
gleann install uninstall
gleann install uninstall --platform cursor
```

### User-level vs project-level files

`claude`, `gemini` and `copilot` install **user-level** by default, so the instructions apply
to every project and nothing is written into the directory you ran the command in:
`~/.claude/CLAUDE.md` + `~/.claude/settings.json`, `~/.gemini/GEMINI.md` +
`~/.gemini/settings.json`, and `~/.copilot/skills/gleann/SKILL.md`. Pass `--project` (or an explicit `--dir <path>`) to write
`CLAUDE.md` / `GEMINI.md` / `.gemini/` / `.github/skills/` into the current project instead. `uninstall`
follows the same rule. All other platforms are project-level, as listed below.

### What gets written per platform

| Platform | Files written | Integration type |
|----------|--------------|-----------------|
| **opencode** | `AGENTS.md` · `.opencode/plugins/gleann.js` · `.opencode/skills/gleann-code-intelligence/SKILL.md` · `.opencode/agents/gleann-explorer.md` · `opencode.json` · `~/.config/opencode/{opencode.json,AGENTS.md}` | OpenCode V2 keyed instructions, scoped compaction, failure-memory loop, auto-sync, read-only subagent, skill + MCP |
| **claude** | `~/.claude/CLAUDE.md` (or `CLAUDE.md` with `--project`) · `~/.claude/settings.json` (user-level install only) | `SessionStart` hook (once per session: memory context, bounded to 2000 bytes; hint when a `GRAPH_REPORT.md` exists). Older `PreToolUse` gleann hooks are removed on install |
| **cursor** | `.cursor/rules/gleann.mdc` · `.cursor/mcp.json` | `alwaysApply: true` rules file |
| **codex** | `AGENTS.md` · `.codex/hooks.json` | `SessionStart` hook (hint when a `GRAPH_REPORT.md` exists). Codex runs it after you trust it with `/hooks` |
| **gemini** | `~/.gemini/GEMINI.md` + `settings.json` (or `GEMINI.md` · `.gemini/settings.json` with `--project`) | `SessionStart` hook (hint when a `GRAPH_REPORT.md` exists) |
| **claw** | `AGENTS.md` · `~/.openclaw/skills/gleann/SKILL.md` (not with `--project`) | Always-on skill |
| **aider** | `AGENTS.md` | Always-on AGENTS.md |
| **copilot** | `~/.copilot/skills/gleann/SKILL.md` (or `.github/skills/gleann/SKILL.md` with `--project`) | CLI skill |
| **windsurf** | `.windsurf/rules/gleann.md` | Rules |
| **cline** | `AGENTS.md` · `.cline/mcp.json` | Instructions + MCP config |
| **amp** | `AGENTS.md` | Instructions |
| **kiro** | `.kiro/rules/gleann.md` | Rules |
| **amazonq** | `AGENTS.md` | Instructions |
| **continue** | `AGENTS.md` | Instructions |
| **zed** | `AGENTS.md` | Instructions |
| **neovim** | `AGENTS.md` | Instructions |
| **jetbrains** | `AGENTS.md` · `.junie/guidelines.md` | Instructions + guidelines |
| **agents** | `AGENTS.md` | Instructions (universal) |

The `claude` and `gemini` sections are delimited by `<!-- gleann ... -->` / `<!-- /gleann -->`; `gleann install` replaces an older variant of the section instead of adding a second one. The user-level text applies only to projects that have a gleann index; a project-level install names the index. Hooks written by gleann end in the comment `# gleann-managed-hook`, and install and uninstall remove every gleann-owned hook from `PreToolUse` and `SessionStart` (foreign hooks stay).

`gleann install` adds its entry to an existing `mcp.json`, `hooks.json` or `settings.json` and keeps everything else in it. A file that is not valid JSON is left unchanged and reported as an error. Files that are symlinks are skipped unless you pass `--follow-symlink`.

Several platforms share the gleann section in `AGENTS.md`. Uninstalling one of them keeps the section while `codex`, `cline`, `jetbrains` or `opencode` still has gleann files in the project. The other platforms leave no trace of their own, so gleann removes the section and prints a note; run `gleann install <name>` again for a tool that still needs it. `gleann install uninstall agents` always removes the section.

For a platform without an MCP config in the table, register the server in the editor's own settings; see [Manual MCP Configuration](#manual-mcp-configuration).

The `claw` and `copilot` skill files end in a checksum line. `gleann install` updates a file it wrote and leaves one you edited unchanged.

### OpenCode in depth

#### OpenCode V1 / V2 support

| OpenCode Version | Status | Notes |
|------------------|--------|-------|
| **V2 (`>= 2.0.0`)** | **Supported** | Uses `Plugin.define({ id: "gleann", async setup(ctx) })`, `ctx.session.hook("compaction", ...)`, `.opencode/skills/gleann-code-intelligence/SKILL.md`, and `opencode.json` `mcp.servers.gleann` |
| **V1 (`< 2.0.0`)** | **Not supported** | Legacy `experimental.session.compacting` hooks and flat `mcp.gleann` entries are no longer generated or supported |

`gleann install --platform opencode` writes:

- `AGENTS.md` (and `~/.config/opencode/AGENTS.md`) — compact MCP-first routing card (~350 tokens) pointing to the auto-discovered skill for full details
- `.opencode/plugins/gleann.js` (also installed globally under `~/.config/opencode/plugins/gleann.js` unless `--project`/`--dir` is used) — auto-loaded OpenCode V2 plugin registering hooks and native slash commands via `Plugin.define({ id: "gleann", async setup(ctx) })` (resolves the absolute `gleann` binary from `GLEANN_BIN`, `opencode.json`, or standard install dirs so Desktop/GUI launches without a shell `PATH` work seamlessly):
  - `ctx.session.hook("context", ...)` — when the workspace matches a gleann index (cached 60s via `gleann index list --json`, honoring `GLEANN_INDEX`), attaches a compact routing hint via `ctx.session.instructions.entry.put({ sessionID, key: "gleann", value: hint })` (prompt-cache friendly, survives compaction/reverts; falls back to `event.system.push`) naming the active index, graph status, and direct native MCP tools (`gleann_def`, `gleann_graph_neighbors`, `gleann_impact`, `gleann_search`, `gleann_read`, `gleann_doc_info`, plus `memory_context`, prefixed by OpenCode as `gleann_` + tool name); stays silent for unindexed projects
  - `ctx.session.hook("compaction", ...)` — pushes the first 2,000 characters of `GRAPH_REPORT.md` if present, falling back to `gleann graph map --index <name>` when the index has an AST graph, plus repo-scoped `gleann memory context --scope . --max-bytes 2000` (run with `cwd: projectDir`, falling back to scoped `gleann memory list --scope . --json`) into `event.system`
  - `ctx.tool.hook("execute.after", ...)` — after completed file-mutating tool calls (`edit`, `write`, `patch`, `apply_patch`, `multiedit`) inside the project (ignoring `.git`, `.opencode`, and out-of-workspace paths), triggers a debounced (3s), non-blocking single-flight `gleann index sync <name> --quiet` in the background (plus a one-shot startup sync when `setup(ctx)` finds an existing index, so external edits such as `git pull` are picked up automatically; cleaned up on teardown). For shell tools (`bash`, `shell`, `terminal`, `run_command`), matches failed commands against repo failure memory (`gleann memory context --scope . --command <cmd>` with `cwd: projectDir`) and attaches hits under keyed session instruction `gleann-failure-hint`, then reminds the agent to record non-obvious fixes via `memory_failure_add` once the command recovers
  - `ctx.command.transform(...)` — registers four native slash commands: `/gleann-impact`, `/gleann-map`, `/gleann-remember`, and `/gleann-sync`
- `.opencode/skills/gleann-code-intelligence/SKILL.md` (also installed globally unless `--project`/`--dir`) — auto-discovered OpenCode V2 MCP-first skill mapping each coding task to its native `gleann_*` MCP tool vs. built-in `grep`/`glob`
- `.opencode/agents/gleann-explorer.md` (also installed globally unless `--project`/`--dir`) — auto-discovered read-only OpenCode V2 subagent (`@gleann-explorer`, `edit` and `shell` denied) for codebase exploration and refactor blast-radius reports
- `opencode.json` (and `~/.config/opencode/opencode.json`) — V2 MCP server registration under `mcp.servers.gleann` with `--clean-names` (which also strips `gleann-` from MCP prompt names so OpenCode exposes `/gleann:bug-hunter` and `/gleann:deep-refactor`). Both prompts auto-resolve `index` from the active workspace when omitted and enrich results with AST caller/blast-radius summaries (and matching `<failure_memory>` entries for `bug-hunter`). Pass `--mcp-url http://127.0.0.1:8081/mcp` to register a shared remote HTTP `/mcp` server instead of spawning per-workspace stdio processes. Project `opencode.json` defaults to `"codemode": false` (so tools appear directly as `gleann_def`, `gleann_search`, `gleann_impact`, and OpenCode-prefixed `memory_context`, ... with no `execute` sandbox indirection; explicit user `"codemode": true` is preserved), while global `~/.config/opencode/opencode.json` leaves `codemode` unset so unrelated unindexed projects do not carry native tool schemas on every turn.

When no index exists for the project yet, `gleann install --platform opencode` automatically builds an instant zero-embedder code + AST graph index (`--instant --graph --mode code`, no Ollama or API key required) and embeds its name into `AGENTS.md` and `SKILL.md`. Pass `--no-index` to skip auto-indexing. To upgrade to hybrid semantic vectors later, configure an embedding provider (or install the `bitllm` binary) and run `gleann index rebuild <name>`.

The `index` parameter is optional on `gleann_search`, `gleann_def`, `gleann_graph_neighbors`, and `gleann_impact` when `GLEANN_INDEX` is set or the workspace (or a nested subdirectory) matches an indexed repository's `source_dir`.

To generate a report (optional; `gleann graph map --index <name>` prints a compact repo map to stdout instead):

```bash
gleann graph report --index <name>   # writes GRAPH_REPORT.md
```

Register the MCP server manually in OpenCode V2 (`opencode.json`):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "gleann": {
        "type": "local",
        "command": ["gleann", "mcp", "--clean-names"]
      }
    }
  }
}
```

OpenCode V2 connects configured servers automatically (use `"disabled": true` instead of `"enabled"` if you need to pause a server). `gleann install --platform opencode` writes and maintains these files automatically, and `gleann install uninstall --platform opencode` removes the plugin, skill, `mcp.servers.gleann` entry, and `AGENTS.md` section.

---

## Manual MCP Configuration

If you prefer to configure the MCP server manually (without `gleann install`):

## Editor Configuration

### Cursor / Windsurf

Add to your MCP settings (`.cursor/mcp.json` or similar):

```json
{
  "mcpServers": {
    "gleann": {
      "command": "gleann",
      "args": ["mcp"]
    }
  }
}
```

### Claude Desktop

Add to `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "gleann": {
      "command": "gleann",
      "args": ["mcp"]
    }
  }
}
```

## Streamable HTTP MCP (`gleann serve`)

The existing REST server can expose the same MCP server on its listener instead of
spawning a stdio child process:

```bash
gleann serve --mcp-tools full
# MCP endpoint: http://127.0.0.1:8081/mcp
```

`--mcp-tools` accepts the same `core` / `full` / comma-separated profile syntax as
`gleann mcp --tools`. The endpoint is off unless the flag is given, sits behind the
normal Host/CORS/auth middleware, shares the server's searcher cache and index
invalidation path, and uses per-tool scopes over HTTP: read tools accept query-scope
tokens while upload/delete/sync/memory-write tools (and `gleann_list` with `all: true`)
require an admin token. Stdio `gleann mcp` keeps its local-process trust model.

The endpoint serves clients that use the `initialize` handshake and sessions (protocol
versions up to `2025-11-25`) and clients of the sessionless `2026-07-28` version side by
side; the version a request declares decides, and there is nothing to configure.

`gleann_index_file` caps decoded uploads with `GLEANN_MCP_MAX_UPLOAD_BYTES` (default
64 MiB) and only accepts the `path` form from `GLEANN_MCP_UPLOAD_INBOX` when that
directory is configured; see `docs/env-vars.md`. Without an inbox, send
`content_base64`. Uploading refuses a non-empty index and uses the same strict-read,
new-index-only build as `POST /api/indexes/{name}/upload`. It also refuses an index whose
metadata cannot be read, and a [reserved name](#gleann_sync).
Over HTTP the body limit of `/mcp` follows this limit (plus the base64 overhead), not `GLEANN_MAX_BODY_BYTES`.

## Server Instructions & Routing (gleann vs grep)

The `initialize` response includes server instructions that clients show to the
model before the first tool call. They describe the intended routing:

| Question | Use | Not |
|----------|-----|-----|
| "How does auth work?", "where are retries handled?" | `gleann_search` (or `gleann_search_ids` → `gleann_fetch`) | keyword grep |
| Exact literal, regex or identifier occurrences | grep/ripgrep, then `gleann_def`/graph tools on the hits | — |
| You know a symbol name | `gleann_def` | `grep "func X"` |
| Callers, callees, change impact | `gleann_graph_neighbors`, `gleann_impact`, `gleann_navigate_symbol` | text search over references |
| Read a file cheaply | `gleann_read` (`signatures`/`map`/`task`/`lines`) | dumping the whole file |
| What a PDF, scan, office file or recording says | `gleann_search` to find it, `gleann_read` to read its extracted text | `cat`, a PDF reader, or reading the raw file |
| What a document is, which recordings or scans exist | `gleann_doc_info` (with `path`, or a listing by `type` and `prefix`) | `ls` and guessing from file names |
| A document that is not indexed yet | `gleann_sync` with `files: ["path"]`, then `gleann_read` | giving up |
| Durable project facts, conventions, lessons | `memory_search` / `memory_context`, then `memory_remember` | re-asking the user |
| A command failed and was fixed | `memory_failure_add` | — |
| The workspace changed | `gleann_sync` | stale search results |

Indexes with a description are listed there by name, tags and description, so that an agent
knows which one holds the notes or the decisions. Set one with
`gleann index set <name> --desc "Decisions and rejected approaches"`. Indexes the client may not
see are left out.

## Available Tools

### RAG & Search Tools

| Tool | Description |
|------|-------------|
| `gleann_search` | Hybrid semantic + lexical search; prefer it over grep for conceptual or cross-file questions |
| `gleann_search_multi` | Fan-out search across multiple indexes |
| `gleann_def` | Go-to-definition for symbols (functions, methods, types, structs) and the members of types (`Config.MaxRetries`) |
| `gleann_list` | List available indexes with structured metadata (optional `all` includes private indexes subject to `GLEANN_TAGS`) |
| `gleann_health` | Server health, version and capability features (structured) |
| `gleann_storage` | Index directory and gleann data folder disk usage (structured) |
| `gleann_passages` | List stored passages of an index with offset/limit (structured) |
| `gleann_sections` | List stored section groups of an index with limit/offset (structured) |
| `gleann_retrieve` | Proxy-compatible multi-index retrieval with per-call ranking/cover/context options; returns structured passages, the exact context block, the text the proxy puts before it (`intro`: what the passages are and the language to answer in; only from `gleann serve`, and only with passages), ordered sources and skipped indexes |
| `gleann_index_file` | Upload one base64 file (or a path inside the configured upload inbox) and build it as a new index with the REST upload lifecycle |
| `gleann_index_delete` | Delete an index and its files with the REST delete lifecycle. Errors: `not_found` (no such index), `busy`, `unauthorized` (private or other tags; checked again after waiting for the index lock) |
| `gleann_ask` | RAG Q&A with an index |
| `gleann_graph_neighbors` | Query callers/callees of a symbol |
| `gleann_document_links` | Get document structure links |
| `gleann_document_toc` | Table of contents / heading outline of an indexed document (with short section IDs like `s0.1`, token estimates, extractive summaries, `[p. N-M]` page ranges, and auto-split sub-parts for sections >12,000 chars), or the list of indexed documents |
| `gleann_graph_stats` | Code graph statistics for an index: file count, symbol count, edge counts by type, and the health record (which graph extractor wrote it, exact or syntactic Go resolution and why, tree-sitter, when, dirty files, edges by confidence) with a rebuild hint when the graph is older |
| `gleann_symbols_in_file` | List the symbols (functions, methods, types) defined in one source file |
| `gleann_impact` | Blast radius analysis for a symbol |
| `gleann_read_full_document` | Retrieve intact full document text via the document graph's path resolution or graph chunks |
| `gleann_communities` | Run Louvain community detection on code graph |
| `gleann_risk_analysis` | Compute change risk scores for symbols via PageRank and coupling |
| `gleann_repo_map` | Compact text map of repository ranked by symbol importance |
| `gleann_navigate_symbol` | Navigate symbol definition, callers, and callees |

The tools that read the code graph (`gleann_graph_neighbors`, `gleann_impact`, `gleann_document_links`,
`gleann_graph_stats`, `gleann_symbols_in_file`, `gleann_document_toc`, and the four graph-analysis tools `gleann_communities`,
`gleann_risk_analysis`, `gleann_repo_map`, `gleann_navigate_symbol`) read the code graph. Every index serves all of
them, including the four analysis tools, from its SQLite graph in every build, so they are always advertised. Without tree-sitter, only Go files have CALLS edges, so communities, risk and the repo map
of other languages rest on declarations alone.
`gleann_def` stays and falls back to vector search when there is no graph.

### Progressive Disclosure Tools

Token-efficient two-phase search. First call `gleann_search_ids` to get compact
results (5–10× fewer tokens), then call `gleann_fetch` only for the passages you
actually need. Use `gleann_get` to resolve citation references at any time.

| Tool | Description |
|------|-------------|
| `gleann_search_ids` | Compact search returning ref/score/source/peek (no full text) |
| `gleann_fetch` | Hydrate full passage content for selected passage IDs from `gleann_search_ids` |
| `gleann_get` | Citation lookup — resolve a persistent `"indexname:id"` reference |

### Session Tracking Tools

Capture what an AI agent does during a gleann session. Sessions are stored in
the memory store (`memory.sqlite`; TierShort for events, TierLong for summaries) and survive process restarts.

| Tool | Description |
|------|-------------|
| `gleann_session_start` | Begin a named work session |
| `gleann_session_end` | Close the session with an optional summary |
| `gleann_session_status` | Show active session name and event count |

### Memory Engine Tools

These tools allow autonomous agents to **directly manipulate** gleann's generic
Knowledge Graph, bypassing the RAG pipeline entirely. This is useful for injecting
structured knowledge, linking requirements to code, and exploring multi-hop
relationships.

| Tool | Description |
|------|-------------|
| `inject_knowledge_graph` | Atomically upsert Entity nodes and RELATES_TO edges (rows merged; previous versions archived per call) |
| `delete_graph_entity` | Remove an entity and all its incident edges |
| `traverse_knowledge_graph` | Walk the graph N hops from a start node |

These three work in every build; the entities are kept in the memory database (`memory.sqlite`).

### Long-term Memory (Blocks) Tools

Persistent hierarchical memory (SQLite, `memory.sqlite`). Facts stored here are automatically
compiled into a `<memory_context>` system message for every LLM query. This
gives agents persistent knowledge across sessions.

| Tool | Description |
|------|-------------|
| `memory_remember` | Store a fact in long-term memory |
| `memory_forget` | Delete a memory block by ID or content match |
| `memory_search` | Full-text search across all memory tiers |
| `memory_list` | List memory blocks (optional tier filter) |
| `memory_context` | Show compiled memory context the LLM currently receives |
| `memory_failure_add` | Record a command failure and the fix that resolved it |
| `memory_failure_list` | List recorded command failures |

### Index Synchronization Tool

| Tool | Description |
|------|-------------|
| `gleann_sync` | Incrementally synchronize index and AST graph after code modifications; with `files`, also converts and indexes individual documents (see [Documents](#documents-pdfs-scans-office-files-recordings)) |

### Documents (PDFs, scans, office files, recordings)

Indexed PDFs (including image-only scans), office files, e-books, saved e-mail, images and audio/video
recordings are stored as extracted text: the text layer, OCR, speech-to-text or an office conversion,
depending on the extractors and plugins you have. `grep`, `cat` and PDF readers cannot see that text, and
the raw bytes of such a file are useless to an agent (one scanned page is over 100k tokens of binary), so
gleann serves the text instead:

| Tool | What it does for documents |
|------|----------------------------|
| `gleann_search` | Finds passages in documents and transcripts like in code |
| `gleann_read` | For a binary file returns the **extracted text**, never the bytes. Modes: `full`/`auto` (capped at about 6000 tokens, with a `mode=lines lines='N:M'` hint to continue), `lines`, `task`, `entropy`, `aggressive`, `map` (headings, and `--- Page N ---` markers where the index knows the page of a passage, with line numbers; `signatures` and `reference` also give the outline), not `diff`. Pass `section` (a short TOC ID like `s0.1`, full node ID, or heading title) to extract one section and its nested subsections directly (with token savings recorded in `gleann_gain`). A binary file with no extracted text is an error that says so, and names the `gleann_sync` call that converts it. Plain text files (`.md`, `.txt`, `.html`, code) are read from disk as before |
| `gleann_doc_info` | With `path`: type, how the text was obtained (text layer or OCR via a document plugin, built-in extraction, speech-to-text, vision model), plugin and version, pages, title, size, passage count, when it was indexed, whether the file changed since (`stale`). Without `path`: a paginated list of an index's documents, filter `type` (`converted` default, `all`, `pdf`, `office`, `audio`, `video`, `image`, or an extension) and `prefix`, `limit` (default 50, max 200) and `offset`; `format: json` for machines |
| `gleann_read_full_document` | Same text for a document, never raw bytes (`--tools full`) |

The text of a document is its passages in order. The index stores the heading breadcrumb and the chunk
overlap with each passage, so the reassembled text replaces the breadcrumb by one heading line per section
and drops the repeated overlap; it is a faithful reading copy, not byte-identical to the converter's output.
A passage continues the previous one when its chunk number follows it and it is in the same section (or both are
without one), so a heading is written once per section and a recording without headings reads as one run.
`--- Page N ---` markers appear only for documents whose passages record a page (PDFs read by a vision model);
plugin-converted PDFs record the page count, not the page of each passage, and have no markers.
UTF-16 text with a byte-order mark is text and is read from disk (not decoded); `.rtf`, `.eml`, `.msg`, `.mbox`, `.ics`, `.vcf` and `.mht` are converted types.

What the index knows about a document depends on when it was indexed. Plugin-converted documents indexed by
this version record the plugin name, its version and the page count the plugin reported; an index built
earlier shows these as unknown (the method is then inferred from the file type and marked as such). Duration
and language of recordings are not stored. OCR and text layer are not distinguished: both come from the
document plugin.

**Making a document readable.** A file inside the source directory of an index that is not indexed yet (or
changed) is converted by an explicit call: `gleann_sync` with `files: ["reports/scan.pdf"]`. It runs the same
incremental sync as `gleann index sync` for just those files, under the index lock. When `files` includes a
document and `mode` is not given, `gleann_sync` uses mode `all` with the plugins on (the default `code`
mode skips documents and plugins); an explicit `mode` or `no_plugins` wins. The named index must exist:
document `files` never create an index. Slow conversions (OCR of many
pages, long recordings) return `status: in_progress` after a few seconds; call `gleann_sync` again later to
get the result. The result lists `readable` files and, for files that produced no text, `no_text` with a note
(a missing or stopped plugin, an unsupported or empty file). `gleann_read` never converts by itself: a
conversion can take minutes and writes to the index, so it is always an explicit agent call.

Limits and safety: only files inside the source directory of an index exposed to MCP (and matching
`GLEANN_TAGS`) can be read or converted: a `gleann_sync` that can convert documents (document files, a mode other than `code`, or plugins on) refuses a
private or tag-filtered index, and a `docs_dir` that is not the index's own source directory (a symlinked
spelling of it is accepted and the real path is used); paths are resolved (symlinks included) and anything outside is
refused, as for `gleann_read`. One document may be at most 512 MiB. `GLEANN_MCP_DOC_INGEST=off` makes the
server refuse document conversion through `gleann_sync`: document files in `files` and the modes `docs` and `all`;
a code-mode sync (it converts nothing, even for a directory in `files`) and reading indexed documents are not affected.

The same from the command line, on the same index data and without an embedding server:
`gleann doc list [--index <name>] [--type <t>] [--prefix <p>] [--limit <n>] [--offset <n>] [--json]`,
`gleann doc info <path> [--index <name>] [--json]` and
`gleann doc read <path> [--index <name>] [--section <id|title>] [--mode <m>] [--lines a:b] [--query <q>] [--max-lines <n>] [--max-tokens <n>]`
(the CLI does not cap the output unless `--max-tokens` is given, and refuses binary files with no stored text
with the `gleann index sync <name> --files <path>` command that converts them).

The `initialize` instructions say all this in a few lines and, when the exposed indexes hold converted
documents, name how many (for example `docs: 92 pdf, 14 audio`).

### Batch Query Tool

| Tool | Description |
|------|-------------|
| `gleann_batch_ask` | Run 1–10 questions concurrently against a single index, returning all answers in one response |

### Tool Profiles (`--tools`)

Gleann supports scoping the MCP surface to prevent token bloat in client context windows:

```bash
# Core profile (default, 12 essential tools for fast coding agent loops)
gleann mcp --tools core

# Full profile (all tools registered; `all` is an alias)
gleann mcp --tools full

# Custom comma-separated list or aliases (e.g. search, recall, symbol, sync)
gleann mcp --tools "search,read,symbol,recall,sync"
```

The `core` profile exposes: `gleann_search`, `gleann_read`, `gleann_doc_info`, `gleann_def`, `gleann_graph_neighbors`, `gleann_impact`, `gleann_sync`, `memory_remember`, `memory_failure_add`, `memory_context`, `memory_search`, `memory_forget`.

You can also set the default profile using the `GLEANN_TOOLS` environment variable. Passing `--clean-names` strips the `gleann_` prefix (e.g. `search`, `read`, `impact`), as does `GLEANN_MCP_CLEAN_NAMES=1`. `--llm-model` and `--llm-provider` choose the LLM for `gleann_ask` and `gleann_batch_ask`.

### Tool Annotations

Every advertised tool carries MCP annotations (`title`, `readOnlyHint`,
`destructiveHint`, `idempotentHint`, `openWorldHint`). Definition, graph,
document, read and pure memory-query tools are read-only. `memory_context` is a
non-destructive write (it flags stale blocks as suspect) and `gleann_gain` is a
non-destructive write (`reset: true` zeroes the counters). `memory_remember`,
`memory_failure_add`, `inject_knowledge_graph`, `gleann_session_start`,
`gleann_index_file` and `gleann_sync` are non-destructive writes. `memory_remember`,
`memory_failure_add`, `inject_knowledge_graph`, `gleann_index_file`,
`gleann_session_start` and `gleann_session_end` are **not** idempotent:
repeating an identical remember/failure reinforces confidence and refreshes the
timestamp, while an identical re-inject archives the previous node versions and
re-embeds their content. Only `memory_forget`, `delete_graph_entity`,
`gleann_index_delete` and `gleann_session_end` are destructive — the last one prunes expired short-term
blocks when it closes the session.

The open-world tools come in two groups. Ten reach the configured embedder
or LLM over HTTP: `gleann_ask` and `gleann_batch_ask` (the configured LLM),
`gleann_search` and `gleann_search_ids` (the embedder on every query, plus a
configured LLM/reranker endpoint when passed `expand: true` or `rerank: true`),
and every tool that computes embeddings through the configured embedder:
`gleann_search_multi` and `gleann_retrieve` (query embedding), `gleann_index_file`
(the uploaded document, which may also go to a document plugin), `gleann_def` (its passage search
fallback when the code graph has no match), `gleann_sync` (source contents are
embedded to build or refresh the index) and `inject_knowledge_graph` (entity
content is re-embedded for the vector store). With the default provider these
are HTTP calls to the configured Ollama `/api/embed` endpoint
(`http://localhost:11434` by default); a saved config can point the embedder at
a remote host.

Seven more tools forward memory and session I/O over HTTP REST (`/api/blocks*`)
whenever a healthy `gleann` server answers: `memory_search`, `memory_list`,
`memory_context`, `memory_remember`, `memory_forget`, `gleann_session_start`
and `gleann_session_end`. The client uses `GLEANN_REMOTE_ADDR` when set;
otherwise it probes a saved `server_addr` in `~/.gleann/config.json`, the
address in `~/.gleann/server.pid`, then `http://localhost:8081`. Set
`GLEANN_REMOTE_ADDR=off` to disable that REST forwarding path (the embedder
and LLM tools still use their configured endpoint). This lets a running
`gleann serve` and the MCP server share one memory store. The remaining 28 tools — including `memory_failure_add`,
`memory_failure_list`, `gleann_session_status`, the code and document graph
tools, `gleann_fetch`/`gleann_get`/`gleann_list`, `gleann_read`/`gleann_shell`/
`gleann_gain`, `gleann_index_delete` and `delete_graph_entity` — work against the local index, files
and SQLite stores only. Clients can use these hints to auto-approve reads while
asking for confirmation on deletes.

### Context-Intelligence Tools

Token-saving utilities that help agents work smarter with large codebases.

| Tool | Description |
|------|-------------|
| `gleann_shell` | Compress noisy CLI output (git, npm, go, docker, cargo) before injecting into context. Reports compression ratio and token savings. |
| `gleann_doc_info` | Describe an indexed document (type, how its text was obtained, pages, size, staleness) or list an index's documents and recordings; see [Documents](#documents-pdfs-scans-office-files-recordings) |
| `gleann_read` | Read a file using one of 10 context-aware modes (`full`, `map`, `signatures`, `diff`, `entropy`, `lines:N`, `task`, `reference`, `aggressive`, `auto`). Saves 60–90% of tokens vs. raw cat. For an indexed PDF, scan, office file or recording it returns the extracted text instead of the bytes. With `index` the path is looked for in that index only; without it, a file of the current project wins. |
| `gleann_gain` | Report cumulative estimated token savings recorded by this server's `gleann_shell` and `gleann_read` calls since the server started (or the last `reset`). Gain per call = estimated tokens of the raw input (shell output, or whole file) minus estimated tokens of the compressed payload returned (~4 characters per token heuristic; metadata wrappers not counted). The counter lives in one MCP server process and is not persisted across restarts — useful for budget tracking. |

**Example: compress git log output**
```json
{ "command": "git log --stat -20", "output": "<long git log here>" }
```

**Example: read only function signatures from a Go file**
```json
{ "path": "/path/to/server.go", "mode": "signatures" }
```

---

### gleann_search

Search an index with optional filters and graph context:

```json
{
  "index": "my-code",
  "query": "how does authentication work?",
  "top_k": 5,
  "graph_context": true,
  "one_per_file": true,
  "filters": [
    {"field": "ext", "operator": "eq", "value": ".go"}
  ]
}
```

Only `query` is required. Other parameters: `top_k` (default 5), `include_tests` (do not rank test code lower),
`kind` (`code`, `docs` or `all`), `expand` (HyDE), `rerank`, `focus` (only the most relevant lines of each result), and `max_tokens` (cap on the returned text, at least 32).

`date_from`, `date_to` and `order` (`newest` or `oldest`) search by the dates of the
documents, as in the [REST API](api.md#search); `gleann_search_multi` takes them too.
The search does not read words about time, so the agent translates them: for "my
latest internet invoice" it sends `"query": "internet invoice", "order": "newest"`, for
"the meetings of November" `"query": "meeting", "date_from": "2026-11", "date_to":
"2026-11"`. With `order` the query may be empty, which lists the passages by date.
Each result of a document shows its date and where the date is from. An index built
by v1.30.2 or older answers with the command that gives it dates, `gleann index rebuild
<name>`.

`filters` (with `filter_logic`: `and`, the default, or `or`) are applied
during retrieval: a selective filter still returns `top_k` results when that
many passages match. The candidate pool widens until k pass (capped at 4096).
A format-2 index also pre-selects the matching IDs in SQL and scores just
those when the filter is estimated to match only a small fraction of the
index, or when the loop stops at the cap short; HNSW and DiskANN (loaded in
RAM or memory-mapped) score that set by exact vector distance. A filter
nothing matches returns 0.

`one_per_file` (boolean, default `false`; also accepted by `gleann_search_multi`
and `gleann_search_ids`) returns at most one result per source file, widening
retrieval first so the survivors stay relevant — useful for "which files touch
X" questions.

### Index Governance, Scoping & Federated Search

When managing multiple indexes across different projects or sensitivity levels, you can control which indexes are exposed to MCP AI agents and group them with tags:

#### 1. Controlling Index Visibility (`mcp_exposed`)
By default, indexes are exposed to MCP. To make an index private (hidden from `gleann_list` and inaccessible to MCP agents):
```bash
# Hide an index from MCP agents
gleann index set my-secret-repo --mcp=false

# Re-expose an index to MCP
gleann index set my-secret-repo --mcp=true

# Add a semantic description to help agents understand the contents
gleann index set my-code --desc "Core Go microservices and auth backend"
```
This setting is about agents only: `gleann search` in your terminal, also with `--all` or `@tag`, searches hidden indexes too.

#### 2. Tagging & Organizing Indexes
Assign tags to categorize indexes:
```bash
gleann index tag backend-api --add work --add backend
gleann index tag payment-svc --add work --add finance
gleann index tag personal-notes --add personal

# List indexes matching a tag or MCP status
gleann index list --tag work
gleann index list --mcp
```

#### 3. Restricting MCP Server with `GLEANN_TAGS`
In your AI editor's MCP configuration, you can set the `GLEANN_TAGS` environment variable to restrict the agent to only indexes matching those tags:
```json
{
  "mcpServers": {
    "gleann": {
      "command": "gleann",
      "args": ["mcp"],
      "env": {
        "GLEANN_TAGS": "work,backend"
      }
    }
  }
}
```

An index that `gleann_sync` or `gleann_index_file` creates on such a server gets the allowed tag. With several
allowed tags, as above, nothing says which one is meant, so both tools refuse to create an index: build it with
`gleann index build <name> --docs <dir> --tag <tag>`. Existing indexes are synced as usual.

The same rule holds for memory: the `memory_*` tools leave out blocks whose scope belongs to an index with other tags. Such
a server reads the memory store itself instead of asking a running `gleann serve`, so give both the same `GLEANN_TAGS`
and let the agent use the server's `/mcp` when both run at once. An index that does not exist is refused in the same words
as one with other tags.

Over HTTP (`/mcp`), a request with an `X-Gleann-Target` or `X-Gleann-Index` header is pinned to that index: every tool,
prompt and resource works on it alone, and the memory tools use its scope. The session tools are not available to a
pinned client, because a session belongs to the whole server. See [Restricted Clients](api.md#restricted-clients).

#### 4. Federated Multi-Index Search via `@tag`
Agents can search across all indexes tagged with a collection by prefixing the tag name with `@`:
```json
{
  "index": "@work",
  "query": "Where is the payment gateway webhook defined?",
  "top_k": 5
}
```
Gleann searches all accessible indexes tagged with `work`, combines and re-ranks the results by relevance score, and returns the top-K fragments annotated with their source index `[index: <name>]`.


### gleann_def

Go-to-definition for symbols (functions, methods, types, classes, structs). Returns file:line, signature, and documentation in a compact format (~500 tokens).

```json
{
  "symbol": "TokenManager",
  "index": "my-code",
  "kind": "struct"
}
```

`top_k` (default 5) limits the number of definitions.

### gleann_graph_neighbors

Find callers and callees of a function:

```json
{
  "index": "my-code",
  "node_fqn": "main.handleSearch"
}
```

### gleann_impact

Analyze the blast radius of changing a symbol:

```json
{
  "index": "my-code",
  "symbol": "pkg.Config",
  "max_depth": 3
}
```

`max_depth` defaults to 5 (maximum 10).

### gleann_read_full_document

Retrieve the complete text of an indexed document using its virtual or relative path (e.g. `docs/architecture.md`). Resolves the physical path via the document graph, falls back to reconstructing text from ordered graph chunks (`Chunk`), or reads directly from disk if accessible. A binary file (PDF, scan, office file, recording) is served as its extracted text from the index, never as raw bytes; with no extracted text it is an error.

```json
{
  "index": "my-docs",
  "vpath": "docs/architecture.md"
}
```

### inject_knowledge_graph

Inject Entity nodes and RELATES_TO edges in a single atomic transaction.
Entity and relation rows are merged (upsert), so no duplicate entities are
created; each call still archives the prior version of every updated node in
`entity_archive` and re-embeds node content in the vector store, so repeating an
identical payload has additional side effects.

The vectors go into the index `<index>_memory_vectors`. With `GLEANN_TAGS` set, this tool and
`delete_graph_entity` are refused when an index of that name carries other tags or its metadata cannot be read.

```json
{
  "index": "project-memory",
  "nodes": [
    {
      "id": "req-001",
      "type": "requirement",
      "content": "User must be able to log in with email and password",
      "attributes": {"priority": "high", "sprint": 3}
    },
    {
      "id": "feat-jwt",
      "type": "code_symbol",
      "content": "JWT authentication handler"
    }
  ],
  "edges": [
    {
      "from": "req-001",
      "to": "feat-jwt",
      "relation_type": "IMPLEMENTED_BY",
      "weight": 1.0
    }
  ]
}
```

**Node fields:**

| Field | Required | Description |
|-------|----------|-------------|
| `id` | ✅ | Globally unique stable key (UUID or slug) |
| `type` | ✅ | Semantic category (e.g. `requirement`, `concept`, `code_symbol`) |
| `content` | optional | Natural-language text → triggers vector embedding |
| `attributes` | optional | Arbitrary JSON metadata |

**Edge fields:**

| Field | Required | Description |
|-------|----------|-------------|
| `from` | ✅ | Source node ID |
| `to` | ✅ | Destination node ID |
| `relation_type` | ✅ | Edge label (e.g. `DEPENDS_ON`, `IMPLEMENTS`, `RELATED_TO`) |
| `weight` | optional | Numeric strength (default `1.0`) |
| `attributes` | optional | Arbitrary JSON metadata |

### delete_graph_entity

Remove an entity node and **all its incident RELATES_TO edges**:

```json
{
  "index": "project-memory",
  "id": "req-001"
}
```

### traverse_knowledge_graph

Walk the knowledge graph from a starting node up to `depth` hops.
Returns all reachable nodes and the edges connecting them.

```json
{
  "index": "project-memory",
  "start_id": "req-001",
  "depth": 3
}
```

**Example use case:** *"Which code symbols are linked to requirement req-001?"*
→ `start_id=req-001`, `depth=2`

The text result highlights the start node with `*` and lists edges as:
```
[*] id="req-001" type="requirement" content="User must be able to log in..."
[ ] id="feat-jwt" type="code_symbol"

=== Edges ===
  "req-001" -[IMPLEMENTED_BY]-> "feat-jwt" (weight=1.00)
```

---

### memory_remember

Store a fact in persistent long-term memory. Facts are injected into every
subsequent LLM query as part of the `<memory_context>` system message.

```json
{
  "content": "This project uses hexagonal architecture with ports and adapters",
  "tags": ["architecture", "convention"]
}
```

Optional: `tier` (default `long`), `label`, `scope`, `char_limit`, and the anchors `repo`, `paths`, `symbols` and
`commit`, which let gleann flag the fact as suspect when that code changes.

### memory_forget

Delete a memory block by ID (or unique ID prefix of 8+ hex characters) or by content match:

```json
{
  "id_or_query": "hexagonal architecture"
}
```

A query that matches several blocks deletes nothing and returns a tool error listing them (short ID, tier, excerpt). Add `"all": true` to delete every match.

### memory_search

Search across all memory tiers (optional `scope`):

```json
{
  "query": "architecture"
}
```

### memory_list

List all memory blocks, optionally filtered by `tier` and `scope`:

```json
{
  "tier": "long"
}
```

### memory_context

Returns the compiled memory context string — exactly what the LLM currently
receives as a system message. No arguments are required; `scope`, `command`, `paths`, `symbols` and `verbose`
narrow or extend it. The call is a
non-destructive write: blocks whose files or symbols changed since they were
stored are flagged as suspect (and later shown in `<suspect_memory>`).

```json
{}
```

### memory_failure_add

Record a failed command and its fix, so that the fix is recalled the next time. `command` and `error` are required:

```json
{
  "command": "go test ./...",
  "error": "missing go.sum entry",
  "fix": "go mod tidy",
  "scope": "my-repo"
}
```

`paths` and `symbols` anchor it to code. `memory_failure_list` lists the records (optional `scope`).

### gleann_sync

```json
{
  "index": "my-code",
  "files": ["internal/auth/token.go"]
}
```

All parameters are optional: `index`, `docs_dir` (the index's source directory), `files` (only these), `mode`
(`code`, `docs` or `all`) and `no_plugins`. See [Documents](#documents-pdfs-scans-office-files-recordings) for converting documents.

An index that does not exist is built. A new index may not have the name of another index's companion file (ending in
`.lock`, `.sync-bak`, `.sync.json`, `_graph.wal`, `_graph.shadow` or `_graph_file_hashes.db`), and an index whose
metadata cannot be read is refused rather than built anew (`gleann index rebuild <name> --docs <dir>` repairs it).

### gleann_batch_ask

Run multiple questions concurrently against a single index. Useful for agents
that need to explore a topic from several angles without sequential round-trips.

```json
{
  "questions": [
    "How does authentication work?",
    "What database is used?",
    "How are errors handled?"
  ],
  "index": "my-code",
  "top_k": 5,
  "concurrency": 3
}
```

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `questions` | array | *(required)* | 1–10 questions to answer; any after the tenth are ignored |
| `index` | string | *(required)* | Target gleann index name |
| `top_k` | number | `5` | RAG context chunks per question |
| `concurrency` | number | `3` | Parallel question slots (max 5) |

**Response** (text): numbered Q/A pairs with per-question latency.

---

### gleann_search_ids

Token-efficient search. Returns a compact result list — no full passage text.

```json
{
  "index": "my-code",
  "query": "authentication handler",
  "top_k": 10
}
```

`index` and `query` are required. `filters`, `filter_logic`, `include_tests`, `kind`, `one_per_file` and `rerank` work
as in `gleann_search`.

**Response fields per result:**

| Field | Description |
|-------|-------------|
| `id` | Passage ID, for `gleann_fetch` |
| `ref` | Persistent citation key (`"indexname:42"`) — pass to `gleann_get` |
| `score` | Relevance score as in `gleann_search`; compare it only within one result list |
| `source` | File path or document name |
| `ext`, `title` | File extension and title, when known |
| `type` | Chunk type (`text`, `code`, `heading`, …) |
| `peek` | First 120 characters of the passage |

Typical token savings: **5–10× vs `gleann_search`** because full passage text is omitted.

### gleann_fetch

Hydrate full passage content for one or more passage IDs returned by `gleann_search_ids`.

```json
{
  "ids": [42, 57],
  "index": "my-code"
}
```

| Field | Required | Description |
|-------|----------|-------------|
| `ids` | ✅ | Array of integer passage IDs from `gleann_search_ids` |
| `index` | ✅ | The index that `gleann_search_ids` searched |

### gleann_get

Citation lookup. Resolve a single `ref` to its full passage at any point in a
conversation — useful for sourcing a claim made earlier.

```json
{
  "ref": "my-code:42"
}
```

Returns the ref, the source path and the full passage text.

### Parameters of the other tools

Required parameters are in bold.

| Tool | Parameters |
|------|------------|
| `gleann_search_multi` | **`query`**, `indexes`, `top_k`, `max_tokens`, `include_tests`, `kind`, `one_per_file` |
| `gleann_ask` | **`index`**, **`question`**, `graph_context`, `filters`, `filter_logic` |
| `gleann_retrieve` | **`indexes`**, **`query`**, `retrieval_query`, `earlier_questions`, `top_k`, `min_score`, `hybrid_alpha`, `filters`, `filter_logic`, `include_tests`, `kind`, `rerank`, `rerank_model`, `rerank_pool`, `cover`, `cover_share`, `cover_floor`, `cover_margin`, `max_context_chars`, `max_tokens` |
| `gleann_index_file` | **`index`**, `source_name`, and `content_base64` or `path` |
| `gleann_list` | `all` |
| `gleann_passages`, `gleann_sections` | **`index`**, `limit`, `offset` |
| `gleann_document_toc` | **`index`**, `vpath`, `format` |
| `gleann_document_links` | **`index`**, **`doc_path`** |
| `gleann_symbols_in_file` | **`index`**, **`file_path`** |
| `gleann_navigate_symbol` | **`index`**, **`symbol`**, `depth` |
| `gleann_repo_map` | `index`, `top_k`, `max_tokens` |
| `gleann_risk_analysis` | `index`, `by_file`, `top` |
| `gleann_graph_stats`, `gleann_communities`, `gleann_index_delete` | **`index`** |
| `gleann_shell` | **`command`**, **`output`** |
| `gleann_read` | **`path`**, `index`, `mode`, `lines`, `max_lines`, `query`, `section` |
| `gleann_gain` | `reset` |

---

### gleann_session_start

Begin a named work session. All subsequent `gleann_search`, `gleann_search_ids`
and `gleann_ask` calls are automatically logged to this session.

```json
{
  "name": "auth-refactor"
}
```

### gleann_session_end

Close the active session. Optionally record a summary of your own to long-term
memory. Closing also prunes expired short-term blocks.

```json
{
  "summary": "Reviewed JWT handler. Identified path-traversal risk in token parser."
}
```

Omit `summary` to close without a user-written note; the generated session line
(name, duration and event count) is still recorded.

### gleann_session_status

Show the active session name and the number of events logged so far.

```json
{}
```

---

## Resources

The MCP server also exposes resources:

| Resource | URI | Description |
|----------|-----|-------------|
| Index List | `gleann://indexes` | List of all indexes |
| File Content | `gleann://{index}/{file_path}` | Read a file from an index |

and two prompts (`index` is optional in both):

| Prompt | Arguments | Description |
|--------|-----------|-------------|
| `gleann-bug-hunter` | `index`, `error_description` | Find the cause of a bug with search, the code graph and recorded failures |
| `gleann-deep-refactor` | `index`, `component` | Plan a refactoring with callers and blast radius |

## Searcher Cache

The MCP server caches loaded searchers (up to 16) using LRU eviction. Frequently accessed indexes stay warm in memory for fast responses. In addition to the count cap, an optional memory budget can be set via `searcher_cache_budget` in `config.json` or the `GLEANN_SEARCHER_CACHE_BUDGET` environment variable (e.g. `500MB`, `1GB`, `100MiB`). When total estimated resident size exceeds the budget, least-recently-used searchers are retired until cache usage fits.

## Memory Engine Lifecycle

Each Memory Engine store is a namespace in the memory database (`~/.gleann/memory/memory.sqlite`).
The first request opens the database; it stays open until the MCP server shuts down.

```
Agent                       gleann MCP server            memory.sqlite
  |                               |                          |
  |── inject_knowledge_graph ─────>|                          |
  |   {nodes: [...], edges: [...]} |── BEGIN IMMEDIATE ──────>|
  |                               |── upsert entities ──────>|
  |                               |── upsert relations ─────>|
  |                               |── COMMIT ───────────────>|
  |<── "OK — injected 2 nodes..." |                          |
  |                               |                          |
  |── traverse_knowledge_graph ──>|                          |
  |   {start_id: "req-001", depth:2}── recursive SELECT ────>|
  |                               |<── nodes + edges ────────|
  |<── formatted text result ─────|                          |
```
