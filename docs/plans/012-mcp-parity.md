# RFC 012: MCP parity for index lifecycle, retrieval and HTTP transport

Status: implemented (2026-12-18) in slices 0/A–E as independently testable commits.
The default `core` profile (12 tools), existing tool names/text output, REST routes,
config keys and format 2/store schema are unchanged. This document remains the design
record.
Target: main, format 2, `github.com/mark3labs/mcp-go v0.44.1`.
Related: `docs/plans/008-retrieval-service.md`, `docs/plans/003-storage.md`,
`docs/graph.md`, `internal/mcp/`.

## 1. Problem & Motivation

The REST server and the MCP server expose different slices of gleann. A client that
uses the REST API for ordinary work cannot move to MCP without changing behaviour or
losing operations:

| Capability | REST today | MCP today | Gap |
|---|---|---|---|
| Server health/version/features | `GET /health` | `initialize` returns only the version string | features/capabilities are not exposed |
| All indexes, structured | `GET /api/indexes?all=true` | `gleann_list` returns text and only accessible/exposed indexes | no structured list; no admin all-index view |
| Storage report | `GET /api/storage` | none | missing tool |
| Stored passages/sections | `GET /api/indexes/{name}/passages`, `/sections` | `gleann_document_toc` parses document text; no stored-passage/section listing | missing tools; different source of truth |
| Index one uploaded file | `POST /api/indexes/{name}/upload` (multipart, new index only, strict reads, busy/retry) | `gleann_sync` takes paths under allowed roots, incremental/background, build config can differ | no byte upload; different build semantics/chunking |
| Delete an index | `DELETE /api/indexes/{name}` | none | missing tool |
| Retrieval with a caller's options | `/v1/chat/completions` pass-through and proxy helpers: top-k, alpha, min-score, max context chars, cover, rerank, multi-index fusion, exact context block, sources | `gleann_search*` has a subset of options, fixed text output, no proxy-equivalent block/sources | option and output drift |
| Transport / process model | `gleann serve` over HTTP, one cache/process, auth scopes | stdio only; a client starts a second process with its own cache and user/permissions | no long-lived HTTP MCP endpoint inside serve |
| Machine-readable results/errors | HTTP status + JSON body | mostly text (`mcp.NewToolResultText`) and English error strings | clients cannot branch on busy/not-found without parsing prose |

The search implementation itself is shared (`pkg/gleann`); the drift comes from surface
wiring. RFC 008 already records the same class of problems across CLI/REST/MCP/proxy.
This RFC adds the missing MCP surface without changing default search, existing tool
names, existing text output or the default `core` profile.

## 2. Goals and non-goals

### Goals

1. Give MCP clients structured equivalents for index listing/inspection, deletion,
   single-file upload, stored passages/sections, health/storage and proxy-compatible
   retrieval, with the same semantics as the REST routes where both exist.
2. Return `structuredContent` with `outputSchema` for the new tools and a machine-readable
   error envelope (`code`, `message`, `retry_after_s` where applicable); keep a readable
   text fallback in the same MCP result.
3. Share the implementation of operations rather than reimplementing them:
   - one index upload/delete path with shared lifecycle hooks;
   - one proxy retrieval/context builder used by REST and MCP;
   - shared health/storage/list helpers.
4. Add an opt-in Streamable HTTP MCP endpoint served by the running `gleann serve`
   process, sharing its searcher cache, index locks, build lifecycle and auth layer.
5. Preserve compatibility: default MCP tool set (`core`, 12 tools), existing tool names
   and text responses, REST routes, config keys, store format and pure-Go/CGo build rules.

### Non-goals (P0 of this RFC)

- Replacing or deprecating REST endpoints, CLI commands, A2A or TUI.
- Implementing the full RFC 008 retrieval-service migration in one step; only the
  minimal shared retrieval helper needed for parity is extracted here.
- Moving the pass-through chat proxy (streaming completions and `/stop`) behind MCP.
  `gleann_retrieve` gives a client the exact context block and sources so it can call
  its own LLM; streaming chat proxying stays REST until separately specified.
- New ranking features, graph expansion modes, or changes to default hybrid weights.
- Shipping a Python/Docker dependency or a new mandatory external binary.

## 3. Design

### 3.1 Shared result and error contract

Add MCP response helpers in `internal/mcp`:

- New structured tools use `mcp.WithOutputSchema[T]()` and
  `mcp.NewToolResultStructured(result, textFallback)` (both available in the pinned
  `mcp-go v0.44.1`).
- Errors use `IsError: true` plus `structuredContent: {"error":{"code":..., "message":...,
  "retry_after_s":N}}` and a readable text content block. Codes should be mapped from
  typed errors, not string matching: `invalid_argument`, `not_found`, `already_exists`,
  `busy`, `unauthorized`, `unsupported_format`, `extract_failed`, `internal`.
- Existing tools keep their current text content. Where useful, add
  `structuredContent` additively (same text remains the fallback) without changing field
  names expected by current callers.

### 3.2 Tool catalogue (names final in implementation)

All tools honour the existing MCP governance rules (`mcp_exposed`, `GLEANN_TAGS`,
name validation). New tools are added to the `full` profile and explicit tool lists;
the `core` profile stays at its current 12 tools during P0.

1. `gleann_health` — no arguments.
   Returns `{status, version, engine, features[]}` from the same capability source as
   `GET /health`. The server version/features must not be duplicated in two strings.
2. `gleann_storage` — no arguments.
   Returns the same shape as `GET /api/storage` (`IndexUsage` fields plus `data_dir`,
   `data_bytes`, `data_folders`). Extract the report measurement/cache from
   `internal/server/storage_handler.go` into a shared helper so REST and MCP agree.
3. `gleann_list` (extend existing tool) — optional `all: bool`.
   Adds structured `{indexes: [{name, backend, embedding_model, dimensions,
   num_passages, tags, description, mcp_exposed, ...}]}`. Default behaviour remains
   "accessible/exposed indexes"; `all: true` returns every index metadata row and requires
   admin scope on HTTP transport. Existing text output is preserved.
4. `gleann_passages` — `{index, offset, limit}`.
   Mirrors `GET /api/indexes/{name}/passages`: `{passages, count, limit, offset}`
   (add an optional `total` only if the shared listing helper can provide it without
   changing existing REST fields). Uses `gleann.ListStoredPassages` directly, no searcher
   load. Unknown index/old format map to structured errors.
5. `gleann_sections` — `{index, limit, offset}`.
   Mirrors `GET /api/indexes/{name}/sections` via `gleann.ListStoredSections`; returns
   `{sections, count, limit, offset}`. `doc_nodes`/`doc_toc_fts` are not required for this
   tool; it reports stored section groups (including `section_id` stored on passages).
6. `gleann_retrieve` — retrieval parity with the proxy.
   Inputs: `indexes[]` (names or `@tag`), `query`, optional `retrieval_query` (separate
   query sent to retrieval), `top_k`, `hybrid_alpha`, `min_score`, `max_context_chars`,
   `cover` (bool or thresholds `{margin, share, floor}`), `include_tests`, `kind`,
   optional metadata filters, `rerank`, `rerank_model`, `rerank_pool`.
   Output:
   ```json
   {
     "passages": [{"index": "...", "source": "...", "score": 0.0, "id": 0,
                    "text": "...", "metadata": {}}],
     "context": "exact numbered block the proxy injects",
     "sources": [{"index": "...", "source": "...", "score": 0.0}],
     "skipped_indexes": [{"index": "...", "reason": "busy; retry"}]
   }
   ```
   `context` must be byte-identical to the REST proxy's injected block for the same
   inputs/config: same per-index search, cross-index ranking (`rankProxyHits` /
   `CrossIndexScores`), `max_context_chars` cut, cover selection (`selectProxyHits`),
   labels and ordering. This is achieved by extracting the proxy's retrieval/formatting
   code from `internal/server/proxy_handler.go` and `proxy_cover.go` into a shared helper
   callable by both surfaces, not by copying the logic.
7. `gleann_index_delete` — `{index}`.
   Returns `{deleted: true, existed: true}`; missing index returns structured
   `not_found` (or `{deleted:false, existed:false}` if the contract is chosen that way;
   pick one in audit). Uses the same delete lifecycle as `handleDeleteIndex`: validate
   name, access check, stop/restore auto-watch, acquire index lock, invalidate cached
   searcher/graph handles, remove files; a held lock maps to structured `busy` with
   `retry_after_s`. Requires admin scope on HTTP transport.
8. `gleann_index_file` — upload one file and build a new index.
   Inputs: `index`, `source_name`, and either `content_base64` or `path` inside an
   explicitly configured upload inbox (not arbitrary filesystem paths under
   `allowed_roots`). Returns `{index, source, passages, sections, bytes}` plus status;
   errors: `already_exists` for a non-empty index, `busy`/`retry_after_s` for plugin/reader
   unavailability or a held index lock, `unsupported_format`, `extract_failed`, etc.
   Semantics must equal `POST /api/indexes/{name}/upload`: temp directory with only the
   uploaded file, `NoTracker`, `NoEmbeddingDiskCache`, `StrictReads`, `NewIndexOnly`,
   build cancellation on request end, temp cleanup and `BeforeDiscard`/`BeforeCommit`
   hooks, and the same chunking config (`serve`'s config when embedded; MCP config when
   standalone). Base64 input is capped by a configurable maximum and rejected before
   decoding when oversized; the path/inbox option avoids base64 expansion for large files.
   The source filename is reduced with the same `path.Base` sanitisation as REST; never
   trust client names as paths.

### 3.3 Shared implementation boundaries

- **Index operations:** extract the upload/delete lifecycle from `internal/server`
  into a small shared package (for example `internal/indexadmin` or a focused helper in
  `internal/indexing`/`pkg/gleann`) with hook interfaces for cache invalidation, graph
  pool close, auto-watch stop/restore and request-cancellation claim. REST handlers become
  thin adapters; MCP handlers call the same functions. `internal/mcp` must not import
  `internal/server`.
- **Retrieval parity:** extract a pure helper for the proxy context pipeline:
  inputs are the same `gleann.SearchOption` set, index names, `maxChars`, `coverConfig`,
  and config; outputs are numbered `context`, ordered `sources`, per-passage results and
  `skipped` indexes. Keep proxy HTTP header parsing in the REST handler and map
  `gleann_retrieve` arguments to the same options. Validate with a parity test that
  compares the helper and the REST proxy response.
- **Health/storage/list:** use existing `pkg/gleann` listing/usage functions and one
  shared feature/capability list instead of separate maps in REST and MCP.
- **MCP runtime seam:** add a small runtime/backend interface inside `internal/mcp`
  for:
  - acquiring/releasing searchers (the standalone MCP cache by default; `serve`'s cache
    when embedded);
  - running builds/upload/delete and invalidating caches/graph pools;
  - reporting index storage/health/list data.
  Standalone `gleann mcp` keeps its current behaviour and memory model. In `serve`,
  the adapter delegating to `server.Server` gives one process, one searcher cache, one
  in-process build ordering and the same index locks.

### 3.4 Streamable HTTP transport

- Mount a `mcp-go` Streamable HTTP handler at `/mcp` on the existing `serve` listener
  (the dependency already provides `server.NewStreamableHTTPServer`, which implements
  `http.Handler`). The handler sits inside the existing `securityMiddleware` so Host
  allow-listing, CORS, browser guards and bearer-token authentication apply.
- Add an opt-in flag/config switch for serving MCP over HTTP (for example
  `gleann serve --mcp-tools <profile>`; the exact flag name is a maintainer decision).
  Default remains off so a normal `serve` process exposes no extra surface. The existing
  `gleann mcp --tools` profile semantics are reused.
- **Auth scopes:** today `requiredScope` classifies routes, and `/mcp` carries many
  tools in one JSON-RPC endpoint. Carry the verified auth scope in the request context
  for all routes (generalising the existing A2A scope context), classify `/mcp` transport
  as query-level, and enforce per-tool required scope in the MCP tool wrapper: read tools
  need query scope; `gleann_index_file`, `gleann_index_delete`, `gleann_sync`, `all` index
  listing and other mutating tools need admin scope. Stdio keeps local-process trust.
- **Transport tests:** initialize/list_tools/call_tool over Streamable HTTP, tool-profile
  filtering, bearer scopes, session cleanup on shutdown, request cancellation, concurrent
  upload/search, and a search immediately after an upload/delete seeing the invalidated
  cache without a second process.
- Streamable HTTP session strategy (stateful by default vs stateless) is an open
  question to decide in audit; the tools must not depend on long-lived in-memory session
  state beyond the request.

### 3.5 Compatibility and security rules

- No new tables, no `store_format` change, no ranking-default change, no removal of
  existing tool/field names. Additive fields are `omitempty` or ignored by old clients.
- Structured content is returned in addition to readable text for new tools; old clients
  that only use `content[].text` keep working.
- Uploads: size cap, same filename sanitisation as REST, temporary directory cleanup,
  strict reads, never overwrite a non-empty index, no path leak in error text.
- Deletes and all-index listing require admin scope over HTTP; existing
  `mcp_exposed`/tag filtering remains the default for normal MCP tools.
- No new Python/Docker runtime; all code remains pure-Go `CGO_ENABLED=0` compatible and
  does not add build tags.

## 4. Implementation slices

Each slice is a small revertible commit with its own tests and the repository gates
(`gofmt`, `go vet ./...`, pure-Go build, focused/race tests, `-tags treesitter`/`eif`
builds). No push.

### Slice 0 — contracts and shared helpers

- Add structured result/error helper types and schema tests in `internal/mcp`.
- Extract shared health feature list, storage report measurement and any missing listing
  total metadata without changing REST response fields.
- Acceptance: existing MCP/REST text behaviour tests unchanged; new helper unit tests
  cover all error codes and JSON schema shape.

### Slice A — read-only parity tools

- Add `gleann_health`, `gleann_storage`, `gleann_passages`, `gleann_sections`.
- Extend `gleann_list` additively with structured `{indexes}` and optional `all`
  (admin-gated over HTTP when added in Slice D).
- Register in `full`/explicit profiles; update instructions/tool docs/doccheck.
- Acceptance: field-for-field parity with the corresponding REST routes on fixtures;
  pagination/order/metadata; structured `not_found` / old-format / busy errors; no searcher
  load for listing.

### Slice B — `gleann_retrieve` and shared proxy core

- Extract proxy retrieval/ranking/context-block pipeline from `internal/server` into a
  reusable helper; keep REST handlers as adapters.
- Add `gleann_retrieve` with the options in section 3.2 and structured result.
- Acceptance: byte-identical `context` and identical ordered `sources`/`passages` vs the
  REST proxy for: single index, multi-index, `hybrid_alpha = 0`, `top_k`,
  `max_context_chars`, `cover` on/off/thresholds, `min_score`, `retrieval_query`,
  rerank options, skipped unsupported index; structured error tests.

### Slice C — index delete and single-file upload

- Extract shared delete lifecycle helper; add `gleann_index_delete`.
- Extract shared upload helper (temp file, strict reads, new-index-only, cancellation,
  hooks, plugin error mapping); add `gleann_index_file` with base64 input and capped
  size; add optional inbox path after the base64 path is stable.
- Acceptance: parity tests against REST upload/delete (passages count/sections/chunks
  with explicit config, non-empty conflict, missing index, plugin unavailable busy+retry,
  cancellation cleanup, lock busy, cache invalidation); security tests for path names,
  oversize input and path containment; no leaked temp path.

### Slice D — embedded MCP runtime and Streamable HTTP

- Introduce the MCP runtime seam; adapt standalone `gleann mcp` to it; implement a
  `serve` adapter sharing searcher cache, graph pool, upload/build lifecycle and
  invalidation.
- Mount Streamable HTTP at `/mcp` behind `securityMiddleware`, add the opt-in serve
  flag/profile, per-tool auth scope enforcement and `/mcp` required-scope handling.
- Acceptance: HTTP initialize/list/call tests; read query token vs admin write token;
  upload → search and delete → search in one process; concurrent search/upload ordering;
  server shutdown cancels in-flight uploads and closes MCP resources; stdio tests remain
  green; `CGO_ENABLED=0` build green.

### Slice E — docs and rollout polish

- Update `docs/hierarchical_graphrag.md`/`docs/graph.md` only if tool descriptions need
  it, `docs/env-vars.md` for new switches (doccheck enforces coverage), MCP tool docs and
  agent templates if profiles change.
- Add a short operator note for enabling Streamable HTTP and its auth requirements.
- Acceptance: doccheck green; existing benchmark/CLI outputs unchanged; full
  `go test ./...` and race gates green.

## 5. Test and verification matrix

| Area | Required tests |
|---|---|
| Structured MCP output | `outputSchema` present; `structuredContent` matches JSON schema; readable text fallback still returned; error codes/retry fields parse without prose matching |
| Read parity | Same JSON values for indexes/list/passages/sections/storage/health vs REST on fixture indexes including empty, damaged, old-format and missing indexes |
| Retrieval parity | Byte-identical `context` and ordered `sources`/`passages` vs REST proxy across options; multi-index fusion, cover, max chars, alpha=0, min-score, rerank; skipped index reasons |
| Upload parity | Same passage/section counts and metadata as REST upload with same config; strict read failure; non-empty conflict; plugin unavailable busy+retry; oversize/base64 invalid; temp cleanup and no path leak; cancellation leaves no index |
| Delete parity | Existing/missing index, lock busy, auto-watch stop/restore, searcher/graph cache invalidation, subsequent search not found |
| Transport/auth | Streamable HTTP initialize/tool calls; profile filtering; bearer query vs admin scope; Host/CORS/CSRF guards; shutdown cleanup; stdio unchanged; concurrent operations |
| Build/platform | `gofmt`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/gleann`, `-tags treesitter`, `-tags eif`, targeted `go test -race`, full `go test ./...` |
| Compatibility | Existing tool count/text outputs/core profile tests unchanged; `apidiff`-safe `pkg/gleann` changes; no store format change; no new deps |

## 6. Risks and open questions

| Risk / question | Notes / proposed default |
|---|---|
| Tool names and argument names | Audit before implementation; keep `gleann_*` prefix and existing naming conventions; avoid aliases unless needed |
| Base64 upload memory and size limits | Hard configurable cap; validate encoded size before decode; offer an inbox path restricted to an explicit directory for large files |
| Upload config parity in standalone stdio | Standalone MCP uses MCP config; embedded in `serve` uses serve config; document the difference and expose chunk options only if needed |
| `gleann_list` privacy vs cleanup need | Default remains exposed/tag-filtered; `all` requires admin scope on HTTP and explicit opt-in on stdio |
| Delete authorization and watch coordination | Reuse REST lifecycle; admin scope on HTTP; lock busy is structured `busy` with retry; restore watch on failed delete |
| Streamable HTTP stateful vs stateless sessions | Decide in audit; tools should be request-local; avoid leaking sessions/goroutines after shutdown |
| Per-tool scope over one `/mcp` route | Carry auth scope in request context; classify `/mcp` as query transport and enforce admin in tool wrapper; test both tokens |
| RFC 008 overlap | Extract only the retrieval helper needed here; do not rewrite all surfaces; track where RFC 008 will later replace the seam |
| MCP profile growth | Keep `core` unchanged at 12; new tools in `full`/explicit lists; document promotion separately |

## 7. Code map (current main)

| Area | Files |
|---|---|
| MCP server/tool registration/stdio | `internal/mcp/server.go`, `cmd/gleann/cmd_mcp.go`, `internal/mcp/profile.go`, `internal/mcp/instructions.go` |
| MCP search/multi-search | `internal/mcp/server.go` (`handleSearch`), `internal/mcp/multi_search.go`, `internal/mcp/search_progressive.go` |
| REST index lifecycle/upload/delete | `internal/server/upload_handler.go` (`handleUpload`), `index_handler.go` (`handleDeleteIndex`), `build_handler.go` (`runBuild`, `buildOptions`), `internal/indexing/build.go` (`NewIndexOnly`, `StrictReads`) |
| REST listing/storage/health | `internal/server/passages_handler.go`, `storage_handler.go`, `server.go` (`handleHealth`), `index_handler.go` (`handleListIndexes`), `pkg/gleann/passage_listing.go`, `pkg/gleann/index_usage.go` |
| Proxy retrieval/context/cover | `internal/server/proxy_handler.go`, `proxy_cover.go`, `proxy_passthrough.go` |
| Security/auth | `internal/server/security.go`, `internal/auth/` |
| mcp-go capabilities | `mcp-go v0.44.1`: `mcp.WithOutputSchema`, `mcp.NewToolResultStructured`, `server.NewStreamableHTTPServer` |
