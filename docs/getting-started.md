# Getting Started with Gleann

This guide provides the initial setup and configuration steps for Gleann.

## Automated Setup: `gleann setup --auto`

Already have gleann installed ([Step 1](#step-1-install-gleann)) and Ollama running? Run one command inside any project directory:

```bash
cd ~/my-project
gleann setup --auto
```

`gleann setup --auto` performs the entire setup automatically:

1. **Detects** your Ollama instance and available models
2. **Shows** the proposed configuration for confirmation (type `y`; an empty answer cancels)
3. **Pulls** any missing models (embedding + LLM)
4. **Indexes** your current directory and writes a gleann section to its `AGENTS.md`
5. **Prints** next steps (MCP, chat, service)

Every option can be overridden:

```bash
gleann setup --auto --docs ./docs --name my-project --graph --host http://remote:11434
gleann setup --auto --yes   # auto-confirm, no prompts
```

For first-time setup or advanced configuration, continue with the steps below.

---

## Prerequisites

| Requirement | Why | Install |
|-------------|-----|---------|
| **Go 1.27+** | Only to build from source (Option B) | [go.dev/dl](https://go.dev/dl/) |
| **Ollama** | Local LLM + embeddings (not needed for the `bitllm` variant with local GGUF models, or another provider) | [ollama.com/download](https://ollama.com/download) |

## Step 1: Install Gleann

```bash
# Option A: One-liner install (Linux/macOS) — lite build
curl -sSL https://raw.githubusercontent.com/tevfik/gleann/main/scripts/install.sh | sh
# ...or with bitllm.c embeddings and the tree-sitter parsers (linux amd64/arm64, macOS arm64):
curl -sSL https://raw.githubusercontent.com/tevfik/gleann/main/scripts/install.sh | GLEANN_VARIANT=bitllm sh

# Option B: Build from source
git clone https://github.com/tevfik/gleann.git
cd gleann
go build -o gleann ./cmd/gleann/
sudo mv gleann /usr/local/bin/   # or: mv gleann ~/.local/bin/
```

## Step 2: Start Ollama & Pull Models

`gleann setup --auto` handles model pulling automatically. To do it manually:

```bash
# Start Ollama (if not already running)
ollama serve &

# Pull the embedding model (~1.5 GB)
ollama pull bge-m3

# Pull a chat model (the one `setup --auto` picks when none is installed)
ollama pull gemma3:4b

# Or any other Ollama-compatible model (e.g., llama3.2, phi4, qwen2.5)
```

## Step 3: Configure Gleann

```bash
# Quick auto-config (detects Ollama, picks installed models, downloads nothing)
gleann setup --bootstrap

# Or: interactive wizard with TUI
gleann setup
```

## Step 4: Index Your Documents

```bash
# Index a folder of documents
gleann index build my-docs --docs ./my-documents/

# Index source code (with AST graph for call analysis)
gleann index build my-code --docs ./src/ --graph
```

**Expected output:**
```
📂 Reading documents from ./my-documents/...
📝 Found 156 text chunks
⚡ Phase 1: Storing instant lexical passages for "my-docs"...
   ✅ Passages ready (156 chunks) — lexical BM25 search immediately active.
🧠 Phase 2: Computing vector embeddings with model bge-m3...
✅ Vector Index "my-docs" built: 156 passages in 8.2s
```

## Step 5: Search & Ask

```bash
# Search for relevant passages
gleann search my-docs "how does authentication work?"

# Ask a question (RAG-powered answer)
gleann ask my-docs "Explain the authentication flow"

# Interactive chat
gleann chat my-docs
```

**Expected output (gleann ask):**
```
Based on the documentation, the authentication flow works as follows:

1. Client sends credentials to /api/auth/login
2. Server validates against the user store
3. A JWT token is issued with 24h expiry
...
```

Add `--cite` to list the sources each sentence came from.

### Power-user search options

```bash
# Multi-index search — comma-separate any number of indexes
gleann search code,docs "rate limiter implementation"

# Search all indexes at once, also those hidden from MCP agents
gleann search --all "deployment pipeline"

# Enable cross-encoder reranking for higher precision
gleann search my-docs "authentication" --rerank
gleann search code,docs "cache invalidation" --rerank --rerank-url http://localhost:8085
```

Ollama has no rerank API. Reranking needs the `bitllm` variant (in-process model) or a
`llama-server --reranking` passed with `--rerank-url`; without one the search prints a
warning and keeps the original order.

## Step 6: Code Intelligence (AST Graph)

If you built your index with `--graph`, you can traverse the call graph:

```bash
# What does this function call?
gleann graph deps    myFunc --index my-code

# Who calls this function?
gleann graph callers myFunc --index my-code

# Full context: callers, callees, blast radius
gleann graph explain myFunc --index my-code

# Find symbols by name or pattern
gleann graph query   "handler" --index my-code

# Shortest dependency path between two symbols
gleann graph path    ServiceA ServiceB --index my-code

# Generate a Markdown report (god nodes, communities) → GRAPH_REPORT.md
gleann graph report  --index my-code

# Interactive HTML visualization
gleann graph viz     --index my-code
```

## Step 7: Long-term Memory

Gleann maintains persistent tiered memory that survives across sessions:

```bash
# Store a permanent fact (long-tier, default)
gleann memory remember "This codebase uses hexagonal architecture"

# Store sprint-scoped info (medium-tier)
gleann memory add medium "Sprint 14: focus on latency improvements"

# Session-only note (short-tier): lives in the memory of the running
# `gleann serve`; without a server it is stored as medium-tier
gleann memory add short "Current task: refactoring auth module"

# Recall everything
gleann memory list
gleann memory search "architecture"

# Housekeeping
gleann memory summarize --last   # compress last conversation into memory
gleann memory prune --age 90d    # remove short/medium entries older than 90 days (long-term facts stay)
gleann memory stats
```

## Step 8: Integrate with AI Editors

Install gleann into your AI coding platform in one command:

```bash
# Auto-detect your platform (OpenCode, Claude Code, Cursor, Codex, etc.)
gleann install

# Or target a specific platform
gleann install --platform opencode
gleann install --platform claude
gleann install --platform cursor
gleann install --platform windsurf   # Windsurf IDE
gleann install --platform cline      # Cline / Roo Code
gleann install --platform amp        # Amp
gleann install --platform kiro       # Kiro IDE
gleann install --platform amazonq    # Amazon Q Developer
gleann install --platform continue   # Continue
gleann install --platform zed        # Zed IDE
gleann install --platform neovim     # Neovim
gleann install --platform jetbrains  # JetBrains IDEs

# See all 17 supported platforms
gleann install --list
```

This writes the instructions for each platform, plus an MCP config, hook, skill or plugin where the platform has one; see [what gets written](mcp.md#what-gets-written-per-platform).

### MCP Token-Saving Tools (available to all platforms)

Once the MCP server is registered, AI agents can use these utility tools. `gleann_shell` and `gleann_gain` belong to the full profile: start the server with `gleann mcp --tools full` or set `GLEANN_TOOLS=full`.

| MCP Tool | Purpose |
|----------|---------|
| `gleann_shell` | Compress noisy CLI output (git, npm, go, docker) by 60–95% before injecting into context |
| `gleann_read` | Read files in smart modes: `map`, `signatures`, `entropy`, `diff`, `auto`, etc. Saves 60–90% tokens; for indexed PDFs, scans, office files and recordings it returns their extracted text |
| `gleann_doc_info` | What an indexed document is (type, how its text was obtained, pages, size) and a list of an index's documents and recordings |
| `gleann_gain` | Report total estimated token savings accumulated by `gleann_shell` and `gleann_read` since the MCP server started (or the last reset); per server process, not persisted |

## Step 9: Explore Further

```bash
# Launch the visual TUI
gleann tui

# Start the REST API + OpenAI-compatible proxy
gleann serve

# Use gleann as an OpenAI-compatible backend from any client
# (after gleann serve is running)
export GLEANN_API_TOKEN=$(gleann token show)
python3 -c "
from openai import OpenAI
client = OpenAI(base_url='http://localhost:8081/v1', api_key=__import__('os').environ['GLEANN_API_TOKEN'])
r = client.chat.completions.create(
    model='gleann/my-docs',
    messages=[{'role':'user','content':'How does auth work?'}]
)
print(r.choices[0].message.content)
"

# Auto-rebuild index whenever files change (incremental — only re-embeds changed files)
gleann index watch my-code --docs ./src/

# Check system health
gleann doctor

# Enable shell completions (bash/zsh/fish)
source <(gleann completion bash)
```

On Windows, a directory that has subdirectories cannot be renamed while it is watched; stop the watcher first.

## Quick Reference

| Task | Command |
|------|---------|
| Setup | `gleann setup` |
| Build index | `gleann index build <name> --docs <dir>` |
| Build with graph | `gleann index build <name> --docs <dir> --graph` |
| Auto-rebuild on change | `gleann index watch <name>` (incremental; `--docs <dir>` for a new index) |
| Search | `gleann search [name] <query>` |
| Multi-index search | `gleann search name1,name2 <query>` |
| Search all indexes | `gleann search --all <query>` |
| Search + rerank | `gleann search <name> <query> --rerank` |
| Ask (RAG) | `gleann ask <name> <question>` |
| Chat | `gleann chat <name>` |
| Find a definition | `gleann def <symbol> [--index <name>] [--kind <kind>] [-k <N>] [--json]` |
| List documents (PDFs, scans, recordings) | `gleann doc list [--index <name>] [--type pdf\|office\|audio\|video\|image\|all] [--prefix <p>] [--limit <n>] [--offset <n>] [--json]` |
| Describe a document | `gleann doc info <path> [--index <name>] [--json]` |
| Read a document's extracted text | `gleann doc read <path> [--mode full\|map\|lines\|task] [--lines a:b] [--query <q>] [--section <id\|title>] [--max-lines <n>] [--max-tokens <n>]` |
| Graph explain | `gleann graph explain <symbol> --index <name>` |
| Graph report | `gleann graph report --index <name>` |
| Memory store | `gleann memory remember "<fact>"` |
| Memory recall | `gleann memory list` |
| Generate AGENTS.md | `gleann agents [dump] [--dir <dir>] [--index <name>] [--stdout] [--force]` |
| Describe images/audio/video/PDF | `gleann multimodal analyze <file-or-dir> [--model <model>] [--host <url>]` |
| Install for AI editor | `gleann install [--platform <name>]` |
| Install (all 17 platforms) | `gleann install --list` |
| Read file (smart mode) | `gleann_read` (MCP tool: `mode=signatures\|map\|entropy\|auto`) |
| List indexes | `gleann index list` |
| TUI | `gleann tui` |
| API server | `gleann serve` |
| Background server | `gleann service start` |
| Auto-start on login | `gleann service install` |
| Server status | `gleann service status` |
| Shell completion | `gleann completion [bash\|zsh\|fish]` |
| Token estimate | `gleann tokens <file-or-dir>` |
| Health check | `gleann doctor` |
| Update | `gleann update [--check]` |
| Vector storage mode | `gleann index storage [<name>] [--set store\|recompute]` |
| Merge vector updates | `gleann index compact <name>` |
| Check / repair an index | `gleann index repair <name> [--check]` |
| API tokens | `gleann token create <name> [--scope query\|admin]` |
| Local GGUF models | `gleann models list` / `gleann models download <id>` |
| Background tasks | `gleann tasks` (needs `gleann serve`) |
| Uninstall | `gleann uninstall [--all] [-y]` (`--all` also removes `~/.gleann`, or the directory in `GLEANN_CONFIG_DIR` when it holds only gleann files) |
| Help | `gleann help` |

## Next Steps

- [Configuration Guide](configuration.md) — Fine-tune models, providers, and search parameters
- [Platform Install](mcp.md) — Auto-configure for OpenCode, Claude Code, Cursor, and more
- [Plugin System](plugins.md) — Add PDF, DOCX, audio support
- [Plugin Installation Guide](plugin-install-guide.md) — Step-by-step plugin setup
- [Graph Intelligence](graph.md) — Deep dive into AST call graph features
- [Long-term Memory](memory_engine.md) — Tiered memory, sleep-time engine, rotation
- [Cookbook](cookbook.md) — Real-world usage recipes
- [Environment Variables](env-vars.md) — Override config for Docker/CI
- [REST API Reference](api.md) — Build integrations (includes OpenAI proxy + A2A)
- [MCP Server](mcp.md) — Connect to AI editors (Cursor, Claude Desktop, VS Code)
- [Troubleshooting](troubleshooting.md) — Common issues and fixes
