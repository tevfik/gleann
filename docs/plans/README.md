# Collaborative Planning Workspace

Welcome to the Gleann architectural planning and RFC workspace.

This directory serves as the shared collaboration ground for both human engineers and AI coding agents (OpenCode, Antigravity, Claude, Cursor, etc.).

## Workflow: `Plan -> Audit -> Agree -> Build`

```
  ┌─────────────────┐       ┌─────────────────┐       ┌─────────────────┐       ┌─────────────────┐
  │ 1. Plan / RFC   │ ───>  │ 2. Agent Audit  │ ───>  │ 3. Human Signoff│ ───>  │ 4. Build & Test │
  │ (docs/plans/...)│       │ (Mutual review) │       │ (Maintainer OK) │       │ (Feature branch)│
  └─────────────────┘       └─────────────────┘       └─────────────────┘       └─────────────────┘
```

1. **Draft an RFC:**
   - Create a document named `<number>-<short-slug>.md` (e.g. `001-code-graph-rebuild.md`).
   - Use the standard RFC template (Motivation, Design, Schema, Backward Compatibility, Test Plan).

2. **Agent-to-Agent Audit:**
   - Both collaborators' agents review the plan against [AGENTS.md](../../AGENTS.md).
   - Verify: Zero-Python rule, build tags, edge-case safety, incremental indexing invariants.

3. **Human Agreement:**
   - Maintainers review the converged specification and give the green light.

4. **Implementation:**
   - Executed on a dedicated branch (e.g. `feature/graph-rebuild`) with small, test-backed commits.

---

## Active RFCs

- [001-code-graph-rebuild.md](./001-code-graph-rebuild.md) — Code graph: phantom symbol prevention, qualified identifiers, and unified multi-language AST extraction (invariants shipped in v1.20.x; the Kùzu design is superseded).
- [002-retrieval-quality.md](./002-retrieval-quality.md) — Retrieval quality: rerank stage and identifier gate, MiniLM-L6 pooler patch, HyDE query expansion, explanations, post-hoc citations.
- [003-storage.md](./003-storage.md) — Storage engine: SQLite record store, persisted FTS5 lexical index, code graph in SQL tables (implemented in v1.20.0).
- [004-v1.20-sqlite-only.md](./004-v1.20-sqlite-only.md) — v1.20.0: one SQLite store per index, Kùzu removed, format 2 only, memory entities carried over (implemented).
- [005-incremental-vectors.md](./005-incremental-vectors.md) — Incremental vector updates: delta file, stable slots, merge and compaction (implemented).
- [006-vector-db-benchmark.md](./006-vector-db-benchmark.md) — Vector database benchmark (bench/vectordb): gleann's HNSW/DiskANN against Qdrant, Chroma, LanceDB and sqlite-vec on recall-matched latency, updates and churn (approved).
- [007-a2a-multi-turn.md](./007-a2a-multi-turn.md) — Multi-turn A2A tasks: `message.taskId` resume, skills asking for input (`InputRequiredError`), waiting-task TTL (accepted 2026-11-21, not implemented yet).
- [008-retrieval-service.md](./008-retrieval-service.md) — One retrieval service (`internal/retrieval`): shared request planning, config resolution, and searcher lifecycle across CLI, REST, MCP, TUI, proxy, and A2A (accepted 2026-11-21; step 0a fixtures shipped in v1.20.2, the rest not implemented yet).
- [009-memory-tier-lifetime.md](./009-memory-tier-lifetime.md) — Memory tier lifetime: per-fact TTL > user setting > fixed default for short/medium, `compact --dry-run`, long-tier non-expiry guarantee (draft; long-tier exemption implemented, lifetime policy not implemented yet).
- [010-filter-index.md](./010-filter-index.md) — Metadata filter indexes: on-demand SQLite expression indexes per filtered key (cap 16, damaged-rows index, sure/maybe verification), filtered pre-selection without a full-table scan; no migration, no store_format change (implemented, released in v1.21.0; schema change approved 2026-11-21).
- [012-mcp-parity.md](./012-mcp-parity.md) — MCP parity: structured output and machine-readable errors, stored passages/sections, health/storage, upload/delete index tools, proxy-compatible retrieval, and an opt-in Streamable HTTP endpoint served by `gleann serve` (implemented 2026-12-18; default `core` profile unchanged).
- [019-linux-portability.md](./019-linux-portability.md) — Linux binary portability: glibc floor guard (done in v1.22.1), pinned glibc-2.28 build container, static eif/sound builds, installer glibc check with variant fallback (draft).
- [020-flat-backend.md](./020-flat-backend.md) — `flat` and `auto` vector backends: a scan of 4-bit codes with exact reranking instead of a graph for up to 200,000 vectors, and about 50 instead of thousands of recomputed passages in `recompute` storage (default since 2026-12-29).
- [021-document-dates.md](./021-document-dates.md) — Dates of documents instead of rules for questions: every passage gets a date (stated by the document, from the file name, or the file time), searches filter and order by it (`date_from`, `date_to`, `order`), and the caller's language model reads what "latest" or "last month" mean; the word lists and series guesses of v1.30.2 are removed (implemented, not released; the plan step is measured with one small local model).
