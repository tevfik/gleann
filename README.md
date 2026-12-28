# gleann

[![CI](https://github.com/tevfik/gleann/actions/workflows/ci.yml/badge.svg)](https://github.com/tevfik/gleann/actions/workflows/ci.yml)
[![Mentioned in Awesome Go](https://awesome.re/mentioned-badge.svg)](https://github.com/avelino/awesome-go#artificial-intelligence)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)
[![Go Reference](https://pkg.go.dev/badge/github.com/tevfik/gleann.svg)](https://pkg.go.dev/github.com/tevfik/gleann)
[![codecov](https://codecov.io/gh/tevfik/gleann/branch/main/graph/badge.svg)](https://codecov.io/gh/tevfik/gleann)

**High-performance local AI workspace, codebase intelligence, and persistent cross-session memory for AI coding agents and terminal power users.**

Single Go binary (~70 MB on linux/amd64 with embedded UI). Zero Python virtual environments, zero Docker required. Everything runs locally on your machine.

---

![Gleann terminal demo — index AI docs, semantic search, RAG Q&A, long-term memory, MCP setup](scripts/demo/gleann-demo.gif)

---

## ⚡ Quick Start (60 Seconds)

### 1. Install Gleann

```bash
# Go install (Recommended)
go install github.com/tevfik/gleann/cmd/gleann@latest

# Or One-Liner (Linux & macOS) — installs the lite build
curl -sSfL https://raw.githubusercontent.com/tevfik/gleann/main/scripts/install.sh | sh

# With bitllm.c local embeddings and the tree-sitter parsers
curl -sSfL https://raw.githubusercontent.com/tevfik/gleann/main/scripts/install.sh | GLEANN_VARIANT=bitllm sh
```

| `GLEANN_VARIANT` | Includes | Best For | Platforms |
|---|---|---|---|
| `lite` (default) | Pure Go (`CGO_ENABLED=0`), SQLite + FTS5 + HNSW/DiskANN, Go AST call graph & declarations for other languages | Fast zero-dependency installs alongside Ollama / llama.cpp / OpenAI-compatible servers | Linux, macOS, Windows (amd64 & arm64) |
| `bitllm` (alias `eif`) | + `bitllm.c` in-process GGUF/EIF embedding & cross-encoder reranking, and the CGo Tree-sitter parsers (multi-language call graphs) | Air-gapped or zero-daemon laptops & workstations, polyglot monorepos | `linux-amd64`, `linux-arm64`, `darwin-arm64` |

The FAISS build (`gleann-full`) is not published as a binary; build it from source with `make full`.

Later, update gleann and its plugins from the latest GitHub release:

```bash
gleann update --check   # is a newer release available?
gleann update           # replace this binary (refused when the release has no matching SHA-256 checksum)
gleann plugin update    # update installed plugins (e.g. docs) the same way
```

The macOS arm64 build of `bitllm` is added to a release after the others, sometimes hours later; until then `gleann update --check` says that it is not there yet. The release tests run on Linux: the macOS files are only started once, and the Intel Mac build is cross-compiled and never run.

### 2. Guided Onboarding & Local Models (Zero-Daemon Option)

```bash
# Auto-detect Ollama / local GGUF models and write initial config (non-interactive)
gleann setup --auto

# Or launch the interactive TUI wizard (pick provider, dual code/doc models, auto-download GGUFs)
gleann setup

# Download in-process bitllm.c models directly from the built-in catalog
gleann models list
gleann models download granite-embedding-30m-english
gleann models download bilge-embedding-1b-nanoquant   # 278 MB 1-bit Turkish/EN encoder
```

### 3. Index Your Codebase or Documents

```bash
# Index a codebase with AST call-graph intelligence
gleann index build my-code --docs ./src --graph

# Index documents, PDFs, or Markdown notes
gleann index build my-docs --docs ./documents

# Dual-model in-process build on Vulkan GPU, needs the bitllm variant (Granite-30M for code + Bilge 1-bit for Turkish/EN docs)
BITLLM_GPU=1 gleann index build workspace --docs ./repo --provider bitllm \
  --code-model granite-embedding-30m-english-Q8_0.gguf \
  --doc-model Bilge-embedding-1B-NanoQuant-1bit.gguf
```

### 4. Connect to Your AI Editors & Agents

```bash
# Auto-configure all detected AI tools (Cursor, Claude Code, Windsurf, Zed, etc.)
gleann install
```

Now ask questions, search semantically, or let your AI editor use Gleann over MCP:

```bash
# Semantic search
gleann search my-code "auth middleware rate limiting"

# RAG Q&A directly in your terminal
gleann ask my-code "How are database migrations handled?"
```

---

## 🏗️ System Architecture & Local Performance

```
  AI Agents / Editors (MCP, REST, A2A)         Terminal Users (CLI, TUI, Chat)
                 │                                            │
                 └─────────────────────┬──────────────────────┘
                                       ▼
                     ┌───────────────────────────────────┐
                     │           gleann Engine           │
                     │  Hybrid RRF + Φ Context Reranker  │
                     └─────┬───────────┬───────────┬─────┘
                           │           │           │
         ┌─────────────────┘           │           └─────────────────┐
         ▼                             ▼                             ▼
┌──────────────────┐         ┌───────────────────┐         ┌──────────────────┐
│  Vector Engine   │         │  SQLite Format-2  │         │  Memory & Plugins│
│  HNSW / DiskANN  │         │  Passages + FTS5  │         │  Tiered SQLite   │
│  + Delta Vectors │         │  AST & Doc Graph  │         │  docs / sound    │
└──────────────────┘         └───────────────────┘         └──────────────────┘
```

- **Incremental Chunk-Reuse Sync**: Modifying a single section of a 100-chunk file re-embeds only the edited chunk (**99% fewer embedding calls**).
- **Zero-Reembed Compaction (`gleann index compact`)**: Merges delta vectors and reclaims dead vector slots completely offline (**0 embedder calls**) while concurrent search queries keep running.
- **Bidirectional Code ↔ Doc Graph**: Links AST symbols (`CALLS`, `IMPLEMENTS`, `REFERENCES`) with Markdown, PDF, and Office sections (`EXPLAINS`) inside a single `<name>.db` SQLite store (in-memory linker benchmark: ~0.2 ms per 100 chunks with 2,000 symbols).

---

## 🎯 What Do You Want to Do?

Choose your workflow to see how Gleann accelerates your engineering:

### 🤖 1. Supercharge Your AI Agent / Editor (MCP & A2A)
Connect Gleann directly to **Claude Code**, **Cursor**, **Windsurf**, **Cline**, **Zed**, **JetBrains**, or **Neovim**.
- **1-Click Setup**: Run `gleann install` to automatically register the Model Context Protocol (MCP) server across 17+ AI platforms.
- **Context Field Theory (Φ Scoring)**: Dynamic re-ranking prioritizes recency, frequency, and code proximity.
- **Shell Output Compression** (`gleann_shell`): 86 built-in patterns collapse verbose Git, Go, NPM, and Docker logs before they reach the LLM context window.
- **Documents through MCP**: `gleann_read` returns the extracted text of indexed PDFs, scans, office files and recordings (never the raw bytes), `gleann_doc_info` describes and lists them, `gleann_sync` with `files` converts a new one; `gleann doc list|info|read` is the CLI.
- **Token Gain Tracking**: `gleann_gain` reports the tokens saved by `gleann_shell` and `gleann_read` since the MCP server started.
- **Tool Profiles**: `gleann mcp` registers a core set of 12 tools; `gleann_shell`, `gleann_gain` and the other extras need `gleann mcp --tools full`.
- 👉 Read the [MCP Setup Guide](docs/mcp.md) & [Agent Integration](docs/a2a.md).

---

### 🧠 2. Deep Code Intelligence & Blast Radius
Vector search alone misses function calls, callers, and dependencies. Gleann combines vector search with an AST code graph stored in the index's own SQLite database (every build, including the pure-Go one).
- **AST Chunking**: functions, structs, and interfaces are split at syntax boundaries, with `go/ast` for Go and Tree-sitter for other languages (`-tags treesitter`, included in the `bitllm` variant; the lite build uses pattern matching).
- **Call-Graph Traversal**: Discover callers and callees with `gleann graph callers <symbol> --index <name>`.
- **Blast Radius & Doc Links**: Trace upstream impact and view every Markdown/PDF document explaining a symbol with `gleann graph explain <symbol> --index <name>`.
- 👉 Read the [Code Graph Guide](docs/graph.md) & [Tree-sitter Details](docs/treesitter.md).

---

### 📄 3. Technical Documents, PDFs & Tables
Extract complex multi-page documents, PDFs, and spreadsheets without losing table structure.
- **Table-Aware Chunker**: Preserves Markdown tables atomically or splits rows while replicating headers across sub-chunks.
- **Docling BitNet Vision (bitllm.c)**: In-process IBM Docling BitNet 1.58-bit VLM for scanned/raster PDFs and diagrams.
- **Pure-Go Fast Path**: Digital PDFs and DOCX files extract in milliseconds without Python overhead.
- **Hierarchical Section Navigation & Tree Search**: `gleann doc read <path> --section <id|title>` (and MCP `gleann_read(..., section=...)`) reads exact sections instead of the whole document, avoiding unrelated content; `gleann ask <index> "<question>" --tree-search` uses opt-in two-stage hybrid + TOC navigation for deep cross-referenced documents.
- 👉 Read the [Hierarchical GraphRAG Guide](docs/hierarchical_graphrag.md) & [Plugin Architecture](docs/plugins.md).

---

### 💾 4. Persistent Long-Term Memory (Across Sessions)
Give your AI coding assistant institutional memory that survives terminal restarts.
- **Tiered Memory**: Short (session state), Medium (sprints/TODOs), and Long (permanent architectural decisions).
- **Auto-Injection**: Relevant memories are automatically injected into every prompt.
- **CLI Commands**:
  ```bash
  gleann memory remember "Database migrations must always use snake_case" --tag convention
  gleann memory search "architecture"
  gleann memory context
  ```
- 👉 Read the [Memory Engine Guide](docs/memory_engine.md).

---

### 🖥️ 5. Terminal RAG & Interactive Chat
Work directly from your shell without leaving the keyboard.
- **Interactive Chat**: Multi-turn conversations with streaming, cancellation, collapsible reasoning and source cards (`gleann chat my-code`). `/index` picks which indexes and tags to search, `@symbol` attaches a definition from the code graph. `--classic` selects the old interface.
- **Pipe Support**: Send compiler logs or diffs directly into Gleann (`git diff | gleann ask my-code "Review changes"`).
- **Multi-Index Fan-Out**: Query documentation and source code simultaneously (`gleann ask docs,code "How does auth work?"`).
- 👉 Read the [Cookbook](docs/cookbook.md).

---

## 🧩 Supported AI Tools & Platforms

Running `gleann install` auto-detects and installs configuration for:

| Platform | Integration Type | Supported Features |
|---|---|---|
| **Claude Code** | SessionStart Hook + CLAUDE.md | MCP Tools + Auto Memory Injection |
| **Cursor** | `.cursor/rules` + MCP Config | Semantic Code Search + Full Documents |
| **Windsurf** | `.windsurf/rules` | Graph Traversal + Impact Analysis |
| **Cline / Roo Code** | `AGENTS.md` + MCP Config | File Maps + AST Breadcrumbs |
| **Zed** | `AGENTS.md` | Fast Codebase Retrieval |
| **Neovim** | `AGENTS.md` | In-editor RAG & Context |
| **JetBrains** | `AGENTS.md` + `.junie/guidelines.md` | Multi-Index Knowledge Retrieval |
| **Gemini CLI / Codex** | SessionStart Hook + `GEMINI.md` / `AGENTS.md` | Auto Memory Injection |
| **Aider / OpenClaw** | `AGENTS.md` (+ OpenClaw skill) | Long-Term Memory Recall |

---

## 🛠️ Essential Command Reference

### Index Management
```bash
gleann index build my-code --docs ./src --graph   # Index source code with call graph
gleann index build my-docs --docs ./docs          # Index technical documentation
gleann index list                                 # List all indexes, status, and tags
gleann index sync my-code                         # Incrementally update changed chunks & graph edges
gleann index ingest notes --jsonl notes.jsonl     # Index records (tickets, commits, notes) instead of files
gleann index compact my-code                      # Merge delta vectors & reclaim dead slots (0 re-embedding)
gleann index migrate my-docs                      # Convert an index built by gleann v1.9 or earlier (see docs/releases/v1.20.0.md)
gleann index watch my-code --docs ./src --graph   # Auto-sync index on file changes
```

### Search & RAG
```bash
gleann search my-code "connection pool timeout"           # Fast semantic search
gleann search my-code "connection pool timeout" --rerank  # Search with cross-encoder reranking
gleann ask my-code "Explain how auth tokens are verified" # RAG Q&A with local/cloud LLM
gleann ask docs,code "How to configure SSL?"              # Multi-index federated query
```

### Documents (PDFs, scans, office files, recordings)
```bash
gleann doc list --type audio                              # Recordings and their transcripts' provenance
gleann doc info reports/scan_1.pdf                        # What it is, how the text was obtained, pages, size
gleann doc read reports/scan_1.pdf --mode map             # Extracted text (OCR / speech-to-text), never raw bytes
```

### Code Graph & Impact
```bash
gleann graph callers "HandleRequest" --index my-code      # Find all callers of a symbol
gleann graph deps "HandleRequest" --index my-code         # Downstream dependencies
gleann graph explain "HandleRequest" --index my-code      # Full blast radius context
```

### Memory & MCP
```bash
gleann memory remember "JWT secrets are rotated every 90 days"
gleann memory search "rotation"
gleann install                 # Auto-configure AI editors
gleann token create ci --scope query          # API token for the REST server (gleann serve prints the admin token path)
gleann index storage           # Show / switch vector storage (store | recompute)
gleann mcp                     # Launch stdio MCP server
```

### Utilities
```bash
gleann completion bash         # Generate shell completion (bash, zsh, fish)
gleann tokens ./src            # Estimate token consumption across read modes
```

---

## 🧭 Feature Status

gleann covers a lot of ground. This table says what is measured in CI on every change and what is still young.

| Area | Status | Notes |
|---|---|---|
| Index build and sync, hybrid search (HNSW, DiskANN, FTS5), metadata filters | **Core** | Recall gate (`bench/vectordb/gate`) and retrieval quality gate (`internal/quality`) run in CI |
| Code graph (Go AST; other languages with `-tags treesitter`) | **Core** | Stored in the index's SQLite database |
| MCP server, CLI, REST API | **Core** | |
| Long-term memory (blocks, tiers, failure memory) | **Core** | Retrieval floor and duplicate merge measured on a small evaluation set |
| A2A protocol | **Experimental** | Single-turn tasks only, no streaming; multi-turn is [RFC 007](docs/plans/007-a2a-multi-turn.md) |
| Multimodal (images, audio, video) | **Experimental** | Needs an external multimodal model or plugin; not covered by the quality gates |
| Web UI (`gleann serve`) | **Experimental** | Settings, chat and graph views; the CLI and TUI are the main interfaces |
| FAISS backend (`-tags faiss`), Rust core (`-tags native`) | **Optional builds** | Not in the release binaries; build from source |

Experimental features work, but their interfaces may change between minor versions.

---

## 📚 Documentation Deep Dives

- **[Getting Started Guide](docs/getting-started.md)** — Step-by-step onboarding walkthrough
- **[Cookbook & Recipes](docs/cookbook.md)** — Practical examples for real-world codebases
- **[Architecture & Internals](docs/architecture.md)** — In-depth engine mechanics & data flow
- **[Configuration & Models](docs/configuration.md)** — Model recommendations (Ollama, llama.cpp, Cloud)
- **[Hierarchical GraphRAG](docs/hierarchical_graphrag.md)** — Multi-level document structure & the document graph
- **[Plugin System](docs/plugins.md)** — Custom extractors for audio, video, and documents
- **[REST API Reference](docs/api.md)** — OpenAPI endpoints & curl examples
- **[Troubleshooting](docs/troubleshooting.md)** — FAQ and common resolutions

---

## 🤝 Contributing & License

Contributions are welcome! Please check [CONTRIBUTING.md](CONTRIBUTING.md) for development setup.

Licensed under the [MIT License](LICENSE).
