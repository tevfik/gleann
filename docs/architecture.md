# Architecture & Design

## Overview

```
┌──────────────────────────────────────────────────────────────────────┐
│          TUI / CLI / REST API / MCP Server / A2A Protocol            │
├──────────────────────────────────────────────────────────────────────┤
│  Middleware Layer                                                     │
│  ├── Rate Limiter  (per-IP token bucket, 429)                        │
│  ├── Timeout       (per-path context deadline, 504)                  │
│  └── CORS / Logging                                                  │
├───────────────────┬──────────────────────────────────────────────────┤
│  LeannBuilder     │  Searcher Interface                              │
│  (build index)    │  ├── LeannSearcher (single index)                │
│  .gleannignore    │  └── MultiSearcher (fan-out merge)               │
├───────────────────┤                                                  │
│  LeannChat        │  Conversations / Roles / Format                  │
│  (LLM Q&A)       │  Stdin · Pipe · Raw · Quiet                       │
│  + retry logic    │  ↑ memory context injected as system message     │
├───────────────────┴──────────────────────────────────────────────────┤
│  Retry Layer  (pkg/retry — exponential backoff + circuit breaker via failsafe-go)        │
│  ├── DefaultResilienceConfig  (3 retries, 1s→30s backoff, CB opens at 5 failures, 5 min) │
│  └── EmbeddingResilienceConfig  (5 retries, 10 min, higher CB threshold for GPU pressure) │
├──────────────────────────────────────────────────────────────────────┤
│  A2A Protocol Layer  (internal/a2a — Agent-to-Agent communication)   │
│  ├── Agent Card   (/.well-known/agent-card.json)                     │
│  ├── Skills       (semantic-search, ask-rag, code-analysis, memory,  │
│  │                 code-communities, repo-map)                       │
│  ├── Skill Router (keyword match → scoring-based fallback)           │
│  ├── Task FSM     (qmuntal/stateless — 6 states: SUBMITTED/WORKING/  │
│  │                 COMPLETED/FAILED/CANCELED/INPUT_REQUIRED)         │
│  └── Task Store   (in-memory, bounded at 1000)                       │
├──────────────────────────────────────────────────────────────────────┤
│  Unified Memory API  (internal/server/unified_memory_handler.go)     │
│  ├── Ingest       (facts → blocks, relationships → graph)            │
│  ├── Recall       (parallel: blocks + graph + vector search)         │
│  └── Project field (syntactic sugar for scope + index)               │
├──────────────────────────────────────────────────────────────────────┤
│              Backend Registry                                        │
├──────────────────┬───────────────────────────────────────────────────┤
│  Pure Go         │  FAISS (optional, CGo)                            │
│  HNSW Graph      │  HNSW via libfaiss C API                          │
│  CSR Format      │  AVX2/SIMD, OpenMP                                │
├──────────────────┴───────────────────────────────────────────────────┤
│  Passage Store    │  Lexical      │  Chunking                        │
│  (SQLite)         │  (FTS5, BM25) │  (sentence/AST/markdown)         │
├───────────────────┴───────────────┴──────────────────────────────────┤
│  Embedding Server  (goroutine pool + retry)                          │
├──────────────────────────────────────────────────────────────────────┤
│  Graph Layer (SQLite: index database + memory.sqlite)                │
│  ├── Code Graph  (CodeFile, Symbol, CALLS, IMPLEMENTS …)             │
│  ├── Document Graph  (Folder, Document, Heading, Chunk …)            │
│  ├── Memory Engine  (Entity, RELATES_TO — external agent memory)     │
│  ├── Community Detection  (Louvain — god nodes, clusters, cohesion)  │
│  └── Visualization  (vis.js HTML, Markdown report, GraphML export)   │
├──────────────────────────────────────────────────────────────────────┤
│  Long-term Memory Layer  (pkg/memory)                                │
│  ├── Short-term  in-process  session notes → promoted on exit        │
│  ├── Medium-term SQLite     conversation summaries, daily digests    │
│  ├── Long-term   SQLite     permanent facts, preferences, knowledge  │
│  └── Maintenance Scheduler  (background goroutine, 24h cycle)        │
├──────────────────────────────────────────────────────────────────────┤
│  Background Task Manager  (internal/background)                      │
│  ├── Worker Pool   (bounded, default 2 workers)                      │
│  ├── Task FSM      (qmuntal/stateless — 5 states: QUEUED/RUNNING/    │
│  │                  COMPLETED/FAILED/CANCELLED; direct QUEUED→CANCELLED) │
│  ├── Progress Tracking  (real-time 0.0–1.0 + messages)               │
│  ├── Auto-Index    (fsnotify watcher → incremental vector update)    │
│  └── CLI: gleann tasks  · REST: GET /api/tasks                       │
├──────────────────────────────────────────────────────────────────────┤
│  Auto-Bootstrap  (internal/autosetup)                                │
│  └── Detects Ollama, picks best models, creates config automatically │
├──────────────────────────────────────────────────────────────────────┤
│  Event Bus  (internal/eventbus — Watermill GoChannel pub/sub)        │
│  ├── 19 typed topics: index lifecycle, search, memory, tasks, A2A,   │
│  │    plugin load/unload/error                                        │
│  └── Decoupled consumers: plugins, TUI, metrics — no import cycles   │
├──────────────────────────────────────────────────────────────────────┤
│  Multimodal Layer  (internal/multimodal)                             │
│  ├── Media Detection  (image/audio/video classification)             │
│  ├── Model Capability Detection  (Ollama + heuristics)               │
│  ├── Processor  (base64 → Ollama /api/chat → text description)      │
│  ├── PDF Vision  (pdftoppm → VLM → table/chart extraction)          │
│  ├── Index-time: --multimodal-model → media → text → embed           │
│  └── Chat-time: --attach → base64 → LLM with RAG context            │
└──────────────────────────────────────────────────────────────────────┘
```

### Package Layout

| Package | Role |
|---------|------|
| `cmd/gleann` | CLI front-end: flag parsing, terminal rendering (pre-flight estimate, decision gate, progress pacer), exit codes. `index build/sync/watch` are thin wrappers over `internal/indexing`. |
| `internal/indexing` | **The index build/sync pipeline**, shared in-process by the CLI, REST server and MCP server: file walking + mode filters (`CollectEligibleFiles`), plugin / native / multimodal extraction, chunking (`ReadDocuments`), embedding (`NewEmbedder`, scoped embedded llama.cpp), `Build` (incl. dual code/docs model builds), `Sync` (Merkle manifest fast path + vault tracker fallback), `RebuildIndex` (watch mode), graph hooks (`BuildGraphIndex`, `GenerateGraphReport`). Never exits, never writes to `os.Stdout`/`os.Stderr` directly: messages go to caller-supplied writers, progress to a callback, failures are returned as errors; cancellation via `context`. Builds of the same index are serialised in-process and the default vault tracker handle is shared (refcounted) and open only while an operation uses it. |
| `internal/indexing/graph_format2.go` | Code and document graph write path into the index database (`internal/graphstore`), every build; `-tags treesitter` only adds the tree-sitter parsers. |
| `internal/openaichat` | Chat requests to OpenAI-compatible servers, shared by `pkg/gleann` and the two summarizers: the thinking switch (dropped for servers that refuse it) and the reasoning fields of replies. |
| `internal/server` | REST API. `POST /api/indexes/{name}/index-path` and `/upload` call `indexing.Build` in-process with the server lifetime context (Stop cancels running builds) and invalidate the searcher cache on success. |
| `internal/mcp` | MCP server. `gleann_sync` runs `indexing.Build` / `indexing.Sync` in-process in the background (bound to the server lifetime, cancelled by `Close`), feeding progress (pct/rate/ETA) straight into the task status. `mcp.Config.BuildConfig` carries the full CLI-equivalent config (backend, chunking, ...). |
| `pkg/gleann` | Public core API: config/types, `LeannBuilder`, `LeannSearcher`, `LeannChat`, plugins, manifest. |
| `pkg/backends` | Public backend registrations (HNSW, DiskANN, and `faiss-hybrid` with `cgo && faiss`). |
| `pkg/backends/faiss` | FAISS CGo backend (`cgo && faiss`). Lives under `pkg/` so the public `pkg/backends` registration does not depend on an `internal/` package. |

Self-exec is gone: neither server re-runs its own binary (`os.Executable` + `exec.Command ... index build`) to build or sync an index anymore.

### Three Intelligence Pillars

gleann combines three capabilities into one coherent system.  Each pillar feeds
the others automatically at query time:

```
┌────────────────────────────────────────────────────────┐
│  1. Document & Code Search  (index + search + ask)     │
│     Build semantic vector indexes from any docs/code.  │
│     Ask questions → RAG-powered answers from your data.│
├────────────────────────────────────────────────────────┤
│  2. Code Intelligence  (graph + treesitter)            │
│     AST-level call graphs stored in SQLite.            │
│     Trace dependencies, callers, blast-radius.         │
│     Search results enriched with structural context.   │
├────────────────────────────────────────────────────────┤
│  3. Long-term Memory  (pkg/memory → SQLite)            │
│     Persistent facts, preferences, conversation sums.  │
│     Injected as a system message into EVERY LLM query. │
│     Human: /remember  •  CLI: gleann memory remember   │
└────────────────────────────────────────────────────────┘
         All three active simultaneously during ask/chat
```

### Two Memory Subsystems

gleann has two distinct memory subsystems that serve different audiences:

| Subsystem | Storage | Interface | Audience |
|-----------|---------|-----------|----------|
| **Long-term Memory** (`pkg/memory`) | SQLite (`memory.sqlite`) | `gleann memory *` · `/remember` in chat | Human users & agents via CLI |
| **Memory Engine** (`pkg/memory`) | SQLite (`memory.sqlite`) | MCP tools · REST `/api/memory/{name}/*` | External AI agents (programmatic API) |

The Long-term Memory layer stores natural-language facts and conversation
summaries that are compiled into `<memory_context>` XML and automatically
prepended to every LLM query.

The Memory Engine is a low-level graph store for structured entity-relationship
knowledge that external agents inject via MCP or REST (no CLI interaction).

### `recompute` storage mode

In `recompute` storage mode (opt-in since v1.8.11; the default is `store`, which keeps the vectors in the index), gleann stores only the HNSW graph structure (CSR format) and recomputes embeddings on-demand during search. This is the core LEANN innovation:

1. **Build time**: Insert all vectors into HNSW graph, convert to CSR, prune embeddings
2. **Search time**: Traverse graph structure, recompute embeddings only for visited nodes
3. **Result**: Dimension-dependent storage reduction with full pruning — about 54% at 128d, 78% at 384d, 88% at 768d — at 98.8%+ recall@10 (see `modules/hnsw/csr_test.go` and the recall gate)

The `flat` backend keeps 4-bit codes of all vectors instead of a graph and recomputes only its best candidates, about 50 per search ([RFC 020](plans/020-flat-backend.md)).

## Design Decisions

### Pure Go vector backends (default, no FAISS/CGo)

- `auto`, the default, builds no graph up to 200,000 vectors (`flat`) and HNSW beyond (RFC 020)
- Zero external C dependencies → easy cross-compilation
- Single binary deployment (~70 MB on linux/amd64 with embedded UI)
- HNSW: 98.8%+ recall@10 on the committed recall benchmarks (99.9% at ef=128 on 10k synthetic vectors; 98.8% at 5K×128d)

### Optional FAISS Backend (CGo)

- FAISS index types (IVF, PQ, SQ8) and a slightly faster search: 1.2–1.3x that of the pure-Go HNSW, whose builds are as fast or faster (see `docs/faiss.md`)
- Same `BackendFactory` interface — just change backend name
- Enabled via `-tags faiss` build flag — excluded by default
- Implementation in `pkg/backends/faiss`; `pkg/backends/faiss_hybrid.go` registers the `faiss-hybrid` backend

### Memory Engine: Generic AI Agent Memory

gleann has a **Memory Engine** that transforms the system from a
closed RAG box into a generic knowledge graph backend for autonomous AI agents.

```
External Agent (e.g. Cursor, Claude)
        │
        │  MCP tools:                    HTTP endpoints:
        │  inject_knowledge_graph   ←→   POST /api/memory/{name}/inject
        │  delete_graph_entity      ←→   DELETE /api/memory/{name}/nodes/{id}
        │  traverse_knowledge_graph ←→   POST /api/memory/{name}/traverse
        │
        ▼
  SQLite entities / relations schema (memory.sqlite)
  ├─ Node: {id, type, content, attributes}
  └─ Edge: {from, to, relation_type, weight, attributes}
        │
        ▼ (when content is non-empty)
  gleann index `<name>_memory_vectors` (via VectorSyncer, every build)
```

**Key design properties:**

| Property | Implementation |
|----------|---------------|
| **Generic schema** | `entities`, `relations` and `entity_archive` tables in `memory.sqlite`, one namespace per index |
| **Idempotent writes** | `INSERT … ON CONFLICT DO UPDATE` — safe to re-inject the same payload |
| **Atomic batches** | `BEGIN / COMMIT` transaction per `InjectEntities` call |
| **Vector sync** | Optional `VectorSyncer` interface — graph write commits first, then vector store is updated |
| **Cascade deletes** | Deleting an entity removes its incident relations in the same transaction |
| **Traversal** | Recursive SQL (`WITH RECURSIVE`) over `(id, depth)`, depth cap at 10 |
| **Co-existence** | Entities live in `memory.sqlite`, apart from the code/document graph in the index database |

### Hierarchical GraphRAG & Extractive Summarization

- Explicitly models the structural layout of files, folders, and markdown headings in the index database alongside AST code symbols.
- Zero-config Extractive Summarizer: High-density sentences are extracted algorithmically during build time, completely bypassing slow/costly LLMs, enabling zero-latency "Smart Summaries".

### Goroutine Embedding Server (no ZMQ)

- Python LEANN uses ZMQ for embedding server communication
- gleann-go uses goroutine workers + channels (idiomatic Go)
- No external process needed — embeddings computed in-process

### CSR Graph Format

- Binary format with magic `0x474C454E` ("GLEN"), versions 1 and 2
- Per-level CSR adjacency + per-node level tracking
- Selective embedding storage with entry-point preservation
- O(1) node lookup by position

### One SQLite Database per Index

- `<IndexDir>/<name>/<name>.db` holds the passages (stable IDs), the persisted FTS5 lexical index, the file manifest, the code graph and the document graph (format 2, the only index format since v1.20)
- Pure-Go driver (`modernc.org/sqlite`), so every build has it, `CGO_ENABLED=0` and Windows included
- One transaction per source file: passages, lexical rows, manifest and graph change together
- WAL mode (one writer, many readers; `journal_mode=DELETE` on a network file system); builds and syncs of an index are serialised by the index lock `<IndexDir>/<name>.lock`
- The vector file is published crash-safely next to it; a sync appends new passages to a small delta file and marks removed ones as dead slots until a merge or compaction (RFC 005)

## Comparison with Python LEANN

### Feature Parity

| Feature | Python LEANN | gleann-go |
|---------|:---:|:---:|
| HNSW Vector Index | ✅ FAISS | ✅ Pure Go + optional FAISS |
| CSR / Graph Pruning | ✅ | ✅ |
| Embedding Providers | Ollama, OpenAI, Gemini, MLX, SentenceTransformers | Ollama, OpenAI, Gemini, llama.cpp (embedded in the bitllm build) |
| Prompt Templates | ✅ | ✅ |
| Token Limit Detection | ✅ | ✅ |
| Metadata Filtering | ✅ | ✅ |
| LLM Chat (`ask`) | Ollama, OpenAI, Anthropic, Gemini, HuggingFace | Ollama, OpenAI, Anthropic, llama.cpp (embedded in the bitllm build) |
| Multi-Index Chat | — | ✅ (comma-separated indexes) |
| Conversations | — | ✅ (persist, continue, manage) |
| Named Roles | — | ✅ (built-in + custom in config) |
| Stdin/Pipe Support | — | ✅ (auto-raw when piped) |
| `.gleannignore` | — | ✅ (gitignore-style exclusions) |
| ReAct Agent | ✅ | ✅ |
| AST-aware Chunking | tree-sitter | go/ast + optional tree-sitter |
| Hierarchical GraphRAG | — | ✅ (Folders, Documents, Headings) |
| Extractive Summarizer | — | ✅ (Build-time NLP algorithm) |
| MCP Server | ✅ | ✅ (built-in) |
| Memory Engine (AI agent memory) | — | ✅ (entities and relations in SQLite) |
| Long-term Memory (SQLite blocks) | — | ✅ (short/medium/long tiers, auto-injection) |
| Rate Limiting | — | ✅ (per-IP token bucket, 429) |
| Request Timeouts | — | ✅ (per-path context deadline, 504) |
| Retry Logic | — | ✅ (failsafe-go: exponential backoff + circuit breaker, per-call timeout) |
| Batch Query (MCP) | — | ✅ (`gleann_batch_ask` — 10 concurrent questions) |
| Background Maintenance | — | ✅ (auto-promote blocks, prune expired) |
| Sleep-Time Compute | — | ✅ (Letta-inspired background reflection on conversations) |
| A2A Skill Router | — | ✅ (keyword + scoring-based fallback routing) |
| Temporal Graph Edges | — | ✅ (auto `created_at`/`updated_at` on edges) |
| Project-scoped Memory | — | ✅ (`project` field → scope + index shorthand) |
| Memory Block Limits | — | ✅ (per-block char limit with auto-truncation) |
| Scoped Memory Blocks | — | ✅ (conversation/session isolation) |
| OpenAI-Compatible Proxy | — | ✅ (`/v1/chat/completions`) |
| File Sync (incremental) | ✅ | ✅ |
| Hybrid Search (BM25) | — | ✅ (BM25 + vector (HNSW/DiskANN) RRF $k=60$ + symbol boost) |
| REST API Server | — | ✅ |
| DiskANN Backend | ✅ | ✅ (native pure Go Vamana graph + PQ) |
| IVF Backend | ✅ | — |
| Local Embeddings (torch) | ✅ | — |
| Interactive TUI | ✅ | ✅ (Bubble Tea) |

### Architecture Comparison

| Dimension | Python LEANN | gleann-go |
|-----------|-------------|-----------|
| Language | Python 3.10+ | Go 1.27+ |
| Deployment | `pip install` + system deps | Single binary |
| Embedding Server | ZMQ (external process) | Goroutine pool (in-process) |
| Concurrency | asyncio / threading | Goroutines + channels |
| AST Parser | tree-sitter (C bindings) | go/ast for Go + regex for other languages (default), optional tree-sitter (`-tags treesitter`) |
| Storage Format | Custom binary | CSR binary (`GLEN` magic) |
| Backends | 3 (HNSW, DiskANN, IVF) | 6 (`hnsw`, `auto`, `flat`, `diskann`, `faiss`, `faiss-hybrid`) |
| CLI Framework | Click | hand-written dispatch + Bubble Tea TUI |
| File Walker | os.walk | unified `pkg/walker` + `.gleannignore` |
| External Dependencies | ~40 PyPI packages | 0 (pure Go default) |

---

## Component Lifecycle & Scope Boundary (Frozen Components)

In alignment with the core mission of `gleann` as a lean, reliable agent memory and code intelligence layer, the following peripheral components are **FROZEN** (maintenance only / no new feature development):

- **TUI Chat & Onboarding** (`internal/tui`): Kept for basic manual inspection; active development frozen.
- **Multimodal Layer** (`internal/multimodal`): Peripheral vision/audio ingestion frozen.
- **A2A Protocol** (`internal/a2a`): Agent-to-Agent protocol frozen.
- **Webhooks & Event Bus consumers** (`internal/eventbus` peripheral consumers): Frozen.
- **OpenAI-Compatible Proxy** (`/v1/chat/completions`): Frozen.
- **Plugins & Packs** (`pkg/gleann` plugin runtime, `internal/packs`): Dynamic plugin system frozen.
- **System Service Management** (`internal/service`): Background daemon/service helpers frozen.
- **Vault / Secret Management** (`internal/vault`): Secret tracking frozen.

**Active Core Focus:**
1. High-accuracy, low-token Vector & Hybrid Code Search (pure Go HNSW + CSR + Okapi BM25).
2. AST Code Graph & Call Graph navigation with exact FQN resolution (SQLite code graph + go/ast + Tree-sitter).
3. Session-persistent, deduplicated, scoped Agent Memory (`pkg/memory`).

---

## Planned refactors

### Split `pkg/gleann` (god package, ~30k non-test lines)

`pkg/gleann` mixes the searcher/builder core, the LLM chat client
(`chat.go`, ~1.8k lines, plus `chat_eif.go`, `react.go`), the plugin
installer/runtime (`plugin.go`, `plugin_installer.go`, `plugin_download.go`,
`markitdown.go`, `doc_extractor.go`) and configuration. The goal is to move
the chat client to `internal/llm` and the plugin system to
`internal/plugins` while keeping the public `pkg/gleann` API source
compatible via type aliases and forwarding functions.

**Why it was not done in the in-process-indexing refactor:** a direct move
creates import cycles. The implementations depend on types that must stay
in `pkg/gleann` (`LeannChat` uses `Searcher`, `SearchResult`,
`SearchOption`, `Reranker`, `Config`; the plugin runtime uses `PluginResult`,
`PluginNode`, `PluginEdge`, `Config`), so `internal/llm` would import
`pkg/gleann` while `pkg/gleann` imports `internal/llm` for the aliases.
Several white-box tests in `pkg/gleann` also exercise unexported chat
helpers (`chatOllama`, `chatOpenAIStream`, ...) and would have to move.

Step-by-step plan:

1. **Extract leaf types.** Create `pkg/gleann/core` (public, no
   dependencies on the rest of `pkg/gleann`) holding the shared value
   types and interfaces: `Config` and its sub-configs, `SearchResult`,
   `SearchOption`/`SearchOptions`, `Searcher`, `Reranker`,
   `EmbeddingComputer`, `ChatMessage`, `PluginResult`/`PluginNode`/
   `PluginEdge`, `PluginMeta`. In `pkg/gleann`, replace each definition with
   an alias (`type Config = core.Config`, ...) — aliases keep method sets,
   struct literals and type switches working for downstream users.
   Coordinate with in-flight edits to `types.go` (do this in a quiet window).
2. **Move the chat client.** Move `chat.go`, `chat_eif.go` (keep its build
   tags), `react.go` and their tests to `internal/llm`, importing only
   `pkg/gleann/core`. Expose `llm.Chat` with the current method set. In
   `pkg/gleann` keep `type LeannChat = llm.Chat`, `type ChatConfig =
   llm.Config`, `type StreamCallback = llm.StreamCallback`, `type
   LLMProvider = llm.Provider` plus the provider constants, and forwarding
   funcs `NewChat`, `DefaultChatConfig`, `LoadMediaFiles`. White-box tests
   move with the code.
3. **Move the plugin system.** Move `plugin.go`, `plugin_installer.go`,
   `plugin_download.go` (and `markitdown.go` / `doc_extractor.go` if they
   only serve plugins) to `internal/plugins`, importing `pkg/gleann/core`.
   Keep aliases (`PluginManager`, `Plugin`, `PluginRegistry`, capability
   constants) and forwarding funcs (`NewPluginManager`, `InstallPlugin`,
   `UninstallPlugin`, ...) in `pkg/gleann`. The `os.Setenv` in
   `ResolveMultimodalPluginEnv` should become an explicit return value
   passed to `internal/multimodal` at the same time.
4. **Verify API compatibility.** Run `apidiff` (golang.org/x/exp/cmd/apidiff)
   between the old and new `pkg/gleann` export data; the only acceptable
   diff is "type X is now an alias". Build every in-repo consumer
   (`cmd/...`, `internal/...`, `tests/...`) under all CI tag sets.
5. **Deprecate later, not now.** Only once downstream projects have had a
   release to migrate should the forwarding funcs gain `// Deprecated:`
   comments pointing at their new homes (if those homes become public).
