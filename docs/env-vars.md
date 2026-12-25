# Environment Variables

Gleann can be configured via environment variables. These override values in `~/.gleann/config.json` but are overridden by CLI flags; the exceptions are named in the tables.

Useful for Docker, CI/CD, and environments where editing config files is impractical.

## Core Settings

| Variable | Config Key | Default | Description |
|----------|-----------|---------|-------------|
| `GLEANN_INDEX_DIR` | `index_dir` | `~/.gleann/indexes` | Root directory for all index data |
| `GLEANN_FOLLOW_EXTERNAL_SYMLINKS` | — | off | `1` or `true` also indexes files that are symbolic links to a target outside the indexed directory. By default they are skipped and the build or sync prints how many, because a link in a checked-out repository could otherwise pull in any file you can read. Links to directories are never followed. Set it for `gleann serve` too when the server builds or syncs the index |
| `GLEANN_CONFIG_DIR` | — | `~/.gleann` | Directory that holds `config.json` and the other gleann state files (read by `configpath.GetConfigDir`); downloaded models live in `<config dir>/models`. `gleann service install` writes the value into the service on Linux and macOS; on Windows set it as a user variable |
| `GLEANN_MEMORY_DIR` | — | `~/.gleann/memory` | Directory of the long-term memory database (`memory.sqlite`) |
| `GLEANN_CONVERSATIONS_DIR` | — | `~/.gleann/conversations` | Directory of saved conversations |
| `GLEANN_PACKS_DIR` | — | `<index_dir>/packs` | Directory the server loads knowledge packs from at start-up |
| `GLEANN_THEME` | — | agenttui default | Colour theme of the agent chat TUI, by name (for example `opencode`, `dracula`, `nord`, `gruvbox`, `catppuccin`, `tokyo-night`) |
| `GLEANN_CHAT_UI` | — | agent chat | Set to `classic` to use the original chat interface (same as `--classic`) |
| `OLLAMA_HOST` | `ollama_host` | `http://localhost:11434` | Ollama server URL; beats a saved `ollama_host` |
| `OLLAMA_API_KEY` | `ollama_api_key` | — | Optional Ollama API key, sent as `Authorization: Bearer <key>` (Ollama behind an auth proxy / hosted Ollama). Beats a saved `ollama_api_key` |
| `GLEANN_MMAP` | `use_mmap` | unset | `1`/`true`: memory-map the vector index for every backend; `0`/`false`: load it into RAM. Unset: the per-backend keys decide (both default to memory-mapped) |
| `GLEANN_HNSW_DTYPE` | `hnsw_config.vector_dtype` | `f32` | Stored vector encoding for HNSW indexes: `f32` (32-bit float, default) or `f16` (16-bit half-precision float). Halves index file size and resident memory with distance evaluated on the fly |
| — (config key) | `storage_mode` | `store` | `store` keeps vectors in the index (fast search); `recompute` keeps none and re-embeds on every search (slow). Manage with `gleann index storage` or the Index Manager TUI |

## Authentication & Network

| Variable | Config Key | Default | Description |
|----------|-----------|---------|-------------|
| `GLEANN_API_TOKEN` | — | — | Token the CLI/MCP clients send; on the server, a value of 16+ characters is also accepted as an admin token (Docker/CI) |
| `GLEANN_AUTH` | `auth` | `on` | `off` disables API authentication (loopback bind only), `on` requires it; beats the `auth` config key |
| `GLEANN_ALLOWED_HOSTS` | — | — | Extra `Host` names accepted on a loopback bind (comma separated) |
| `GLEANN_ALLOWED_ROOTS` | `allowed_roots` | home directory | Directories the REST server (and the MCP `gleann_sync` `docs_dir`) may index on a client's request (path-list separated: `:` on Unix, `;` on Windows) |
| `GLEANN_CORS_ORIGINS` | `cors_origins` | — | Browser origins allowed cross-origin (comma separated); none by default |

## LLM Settings

| Variable | Config Key | Default | Description |
|----------|-----------|---------|-------------|
| `GLEANN_LLM_PROVIDER` | `llm_provider` | `ollama` | LLM provider: `ollama`, `openai`, `anthropic`, `eif` (requires a `-tags eif` build) (read only by MCP server) |
| `GLEANN_LLM_MODEL` | `llm_model` | `llama3.2:3b` | LLM model for ask/chat (read only by MCP server) |
| `GLEANN_THINK` | — | off | `1` or `true` asks reasoning models to think; unset or anything else keeps thinking off. Sent to Ollama and to OpenAI-compatible servers that can switch it per request (llama.cpp, vLLM, SGLang); not sent to OpenAI's own API |
| `GLEANN_REPEAT_PENALTY` | — | `1.1` | Repetition penalty of the chat (a positive number). With the embedded EIF runtime it defaults to `1.0` unless this or `GLEANN_REPETITION_PENALTY` is set |
| `GLEANN_REPETITION_PENALTY` | — | `1.1` | Alias for `GLEANN_REPEAT_PENALTY` (used when that one is unset) |
| `GLEANN_CONTEXT_TOKENS` | — | asked from the provider | Token window of the chat model, when gleann cannot learn it from Ollama or the OpenAI-compatible server; takes precedence over what the provider reports |
| `GLEANN_RERANK` | — | — | Set to `1` or `true` to rerank in the MCP server's search and ask tools even when the config has the reranker off (read only by MCP server) |
| `GLEANN_RERANK_MODEL` | — | — | Reranker model for the MCP server, used when the config names none (read only by MCP server) |
| `GLEANN_RERANK_PROVIDER` | — | config | Reranker provider for the MCP server, overriding the config (read only by MCP server) |
| `GLEANN_EMBEDDING_BASE_URL` | `embedding_base_url` | — | Separate OpenAI-compatible server for embeddings (`openai` embedding provider only). Takes precedence over `embedding_base_url` and `openai_base_url`; chat keeps using `openai_base_url` |
| `GLEANN_EMBEDDING_API_KEY` | `embedding_api_key` | — | API key for that embedding server; takes precedence over `embedding_api_key`. With a separate embedding URL, `openai_api_key` is never sent there |
| `OPENAI_API_KEY` | `openai_api_key` | — | OpenAI API key, used when `openai_api_key` is not set |
| `OPENAI_BASE_URL` | `openai_base_url` | — | OpenAI-compatible API base URL, used when `openai_base_url` is not set. No default: with neither set the `openai` provider fails instead of using api.openai.com |

## API Keys (Rerankers & Providers)

| Variable | Default | Description |
|----------|---------|-------------|
| `ANTHROPIC_API_KEY` | — | Anthropic API key (LLM provider), used when `anthropic_api_key` is not set |
| `GEMINI_API_KEY` | — | Google Gemini API key (embedding provider) |
| `GOOGLE_API_KEY` | — | Alias for `GEMINI_API_KEY` |
| `JINA_API_KEY` | — | Jina AI reranker API key |
| `COHERE_API_KEY` | — | Cohere reranker API key |
| `CO_API_KEY` | — | Alias for `COHERE_API_KEY` |
| `VOYAGE_API_KEY` | — | Voyage AI reranker API key |

## Rate Limiting & Timeout (Server Mode)

These variables configure the REST API server (`gleann serve`).

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_RATE_LIMIT` | `60` | Sustained request rate per IP (requests/second); beats the `rate_limit` config key. Clients on the same machine (loopback) are not limited |
| `GLEANN_RATE_BURST` | `120` | Maximum burst capacity per IP; beats the `rate_burst` config key |
| `GLEANN_TRUSTED_PROXIES` | — | Reverse proxies (addresses or networks such as `198.51.100.0/24`, comma separated) whose `X-Forwarded-For` and `X-Real-IP` name the client. Unset: loopback and private addresses are believed, within a limit of ten clients' worth of requests per address |
| `GLEANN_TIMEOUT_ASK_S` | `300` | Timeout in seconds for `/ask`, `/v1/chat/completions` and `/a2a/v1/message:send` |
| `GLEANN_TIMEOUT_SEARCH_S` | `30` | Timeout in seconds for `/search` endpoints |
| `GLEANN_TIMEOUT_BUILD_S` | `600` | Timeout in seconds for `/build`, `/upload`, `/index-path`, `/update` and `/mcp`; the HTTP write timeout follows it (`max(30 min, value + 3 x plugin start timeout + 5 min)`) |
| `GLEANN_TIMEOUT_DEFAULT_S` | `60` | Default timeout in seconds for all other endpoints |
| `GLEANN_MAX_BODY_BYTES` | `16777216` | Maximum POST/PUT/PATCH body size in bytes (16 MiB default; `0` disables the cap). Not for uploads (next row), `/v1/chat/completions` (64 MiB) and `/mcp`, which has room for one upload of `GLEANN_MCP_MAX_UPLOAD_BYTES` when that is larger |
| `GLEANN_MAX_UPLOAD_BYTES` | `2147483648` | Maximum uploaded file size in bytes for `POST /api/indexes/{name}/upload` (2 GiB default; `0` disables the cap) |
| `GLEANN_WEBHOOK_ALLOW_PRIVATE` | _(unset)_ | Set to `1` to allow webhook URLs whose hostname resolves to loopback / link-local / private addresses (off by default to block SSRF) |
| `GLEANN_PROXY_CONTEXT_INTRO` | config `proxy_context_intro` | Replaces the sentence that opens the retrieved context in pass-through proxy mode; gleann always appends the instruction to answer in the language of the user's question (Turkish and English questions get their own text; see the API reference) |
| `GLEANN_PROXY_UPSTREAMS` | config `proxy_upstreams` | Comma-separated base URLs of other LLM servers (for example `http://10.0.0.20:8080,http://10.0.0.21:8080`) that a pass-through request may choose with the `X-Gleann-Upstream` header; replaces the config list when it names any. Invalid entries are skipped with a warning. Requests to these servers carry no API key |
| `GLEANN_PROXY_RESPONSE_HEADERS` | config `proxy_response_headers` | Comma-separated extra upstream response headers that pass-through proxy mode copies to the client; refused names (hop-by-hop, `Set-Cookie`, `Content-Length`, `Access-Control-*`, `X-Gleann-*`, `WWW-Authenticate`, `Location`, `Content-Location`, `Refresh`) are skipped with a warning |
| `GLEANN_PROXY_MODE` | config `proxy_mode` | `passthrough` forwards `/v1/chat/completions` to the LLM server unchanged (plus the retrieved context) and handles `POST /stop` by request id or forwards it (see the API reference); any other non-empty value turns it off, overriding the config |
| `GLEANN_MODEL_DOWNLOAD_ALLOW_PRIVATE` | _(unset)_ | Set to `1` to let `POST /api/models/download` fetch from private, loopback or link-local addresses (off by default to block SSRF) |

Rate-limited requests receive `429 Too Many Requests` with a `Retry-After: 1` header. Timed-out requests receive `504 Gateway Timeout`. The `/health` and `/metrics` endpoints bypass rate limiting. SSE streaming endpoints bypass the timeout middleware.

## Searcher Cache & Memory Profile (Server & MCP)

| Variable | Config Key | Default | Description |
|----------|-----------|---------|-------------|
| `GLEANN_SEARCHER_CACHE_BUDGET` | `searcher_cache_budget` | `0` (unlimited) | Memory budget for cached index searchers in `gleann serve` and the MCP server (e.g. `500MB`, `1GB`, `100MiB`, or bytes as an integer). When total resident size exceeds the budget, least-recently-used searchers are evicted |

## Background Tasks & Maintenance (Server Mode)

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_MAINTENANCE_ENABLED` | `true` | Enable background maintenance scheduler (`false` or `0` to disable) |
| `GLEANN_MAINTENANCE_INTERVAL_H` | `24` | Hours between maintenance runs (promotes medium→long, prunes expired blocks) |
| `GLEANN_AUTO_INDEX_DIRS` | — | Directories the server's auto-indexer watches for changes, as `name1:dir1,name2:dir2` (an entry without both parts is skipped); indexes with `auto_watch` set in their metadata are watched too |
| `GLEANN_TASK_EVICTION_AGE_H` | `24` | Hours before finished (completed/failed) background tasks are evicted from memory history; beats the `task_eviction_age_hours` config key |

## Sleep-Time Compute (Letta-inspired)

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_SLEEPTIME_ENABLED` | `false` | Enable sleep-time engine — background agent that reflects on conversations and extracts memories (`true` or `1` to enable) |
| `GLEANN_SLEEPTIME_INTERVAL` | `30m` | Go duration between reflection cycles (e.g. `15m`, `1h`) |
| `GLEANN_SLEEPTIME_MAX_CONVS` | `5` | Maximum conversations to process per cycle (oldest unprocessed first) |

## Memory Block Limits

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_BLOCK_CHAR_LIMIT` | `0` (unlimited) | Default character limit for memory blocks. When set, new blocks are auto-truncated if they exceed this limit |
| `GLEANN_MEMORY_MAX_TOKENS` | `4000` | Cap on the memory injected into prompts and compiled context windows, in estimated tokens (~4 chars/token). `0` disables the cap. Over budget, whole blocks drop lowest-priority first (short, then medium, then long; older and less-accessed first). Also settable as `MaxContextTokens` on `memory.Manager` |
| `GLEANN_MEMORY_SEARCH_FLOOR` | on | Retrieval floor of memory search (`gleann memory search`, REST `/api/blocks/search`, MCP `memory_search`, `Manager.Search`/`SearchScoped`). On, a block matches only if it contains the query verbatim or at least `min(2, ceil(0.35 * n))` of the `n` topic words of the query (a one-word query needs that word), and hits scoring below 25% of the best non-phrase hit are dropped, so unrelated queries return nothing instead of loose one-word matches. `off`, `0` or `false` restores the old any-word matching |
| `GLEANN_MEMORY_NEAR_DEDUP` | on | Near-duplicate merging when a memory is written (`Remember`, REST `POST /api/blocks`, MCP `memory_remember`). On, a new block whose words overlap an existing block of the same scope and tier (token Jaccard 1.0 up to 3 distinct words, 0.8 up to 6, 0.7 above; never across differing negations or numbers) reinforces that block (`Confirms`+1) and the existing block is returned. Memories that are the same up to case, whitespace and surrounding punctuation are always merged. `off`, `0` or `false` disables only the similarity step |

## MCP Server Settings

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_TOOLS` | `core` | MCP tool profile (read only by MCP): `core` (essential tools; the graph tools only when a format-2 code graph can exist), `full` (all tools), or comma-separated list of tool names/aliases |
| `GLEANN_GRAPH_INDEX` | — | Index the git hook of `gleann graph hook install` refreshes after a commit; the hook does nothing while it is unset |
| `GLEANN_INDEX` | — | Index used when none is named: by the MCP tools, `gleann agents` and `gleann install` (before they fall back to the directory name) |
| `GLEANN_TAGS` | — | Comma-separated tags; indexes without one of them are hidden from the MCP server, the multi-index search, the OpenAI proxy (`/v1/models`, `/v1/chat/completions`, `@tag` models) and the server's `GET /api/indexes`. The HTTP server applies it to **every** index route, reads and writes (build, update, index-path, watch, upload, storage, delete, graph, memory). To a restricted client a missing or unreadable index looks exactly like a forbidden one (same `403`), so index names cannot be probed; a client query parameter cannot bypass it. With `GLEANN_TAGS` set, `POST /api/indexes/{name}/build` may create a NEW index only when the request's `tags` include an allowed tag (they are stored with the index in the same write that creates it, so it stays visible); otherwise it answers the same `403` as for an index with other tags. A restricted client may only set tags inside the allowed set, on `build`, `PATCH` and `index-path` (which appends them): any other tag, or a change that leaves none of the allowed tags, answers `403` (an index cannot be moved into another tenant). The rule covers every index a request writes: `index-path` with both `code_model` and `doc_model` needs access to `<name>-code` and `<name>-docs`, and memory writes (REST, and the MCP tools `inject_knowledge_graph` and `delete_graph_entity`) to the mirror index `<name>_memory_vectors`. An index that the MCP tools `gleann_sync` or `gleann_index_file` create gets the allowed tag; with several allowed tags they refuse to create one. `upload` creates one the same way when its `tags` form field includes an allowed tag. Conversations, memory blocks, background tasks and the storage report follow the same rule, and `GET /api/logs` is refused; see [Restricted Clients](api.md#restricted-clients) |
| `GLEANN_MCP_DOC_INGEST` | on | Set to `off` to make the MCP server refuse `gleann_sync` calls that convert documents: document files (PDF, office, audio, ...) in `files`, and the modes `docs` and `all`; a code-mode sync (which converts nothing) and reading indexed documents and code syncs are unaffected |
| `GLEANN_MCP_CLEAN_NAMES` | — | Set to `1` to strip the `gleann_` prefix from tool names (same as `--clean-names`) |
| `GLEANN_MCP_STRIP_PREFIX` | — | Alias for `GLEANN_MCP_CLEAN_NAMES` (`1`) |
| `GLEANN_MCP_MAX_UPLOAD_BYTES` | `67108864` (64 MiB) | Maximum decoded size of a `gleann_index_file` upload (`content_base64` or the inbox path form). Larger input is rejected before decoding |
| `GLEANN_MCP_UPLOAD_INBOX` | — | Directory allowed for the `path` form of `gleann_index_file`; unset disables path uploads (use `content_base64`) |

## A2A Protocol (Agent-to-Agent)

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_A2A_ENABLED` | `true` | Enable A2A protocol endpoints (`false` or `0` to disable) |
| `GLEANN_A2A_BASE_URL` | `a2a_base_url`, else derived from the server address | Base URL for the A2A Agent Card (e.g. `https://my-host:8443`); gleann appends `/a2a/v1`. Overrides the `a2a_base_url` config key (settings screen, Services). Read when `gleann serve` starts: restart after a change |

## Multimodal Processing

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_MULTIMODAL_MODEL` | — | Ollama model for media files during indexing (e.g. `gemma4:e4b`, `llava`), used when neither `--multimodal-model` nor the `multimodal_model` config key names one. `none`, `off` or `disable` (also as flag or key) switches media processing off. Without a model, only audio is indexed, through a registered transcription plugin |
| `GLEANN_MULTIMODAL_LANG` | `en` | Language of the multimodal prompts and descriptions: `tr` for Turkish, anything else is English |
| `GLEANN_MULTIMODAL_WORKERS` | `4` | Files processed in parallel when indexing a directory (1–64; other values keep the default) |
| `GLEANN_MULTIMODAL_CACHE` | on | `0`, `off` or `false` disables the on-disk cache of generated descriptions |
| `GLEANN_MULTIMODAL_CACHE_DIR` | `~/.gleann/cache/multimodal` | Directory of that cache |
| `GLEANN_EXIFTOOL` | off | Set to `1` to add `exiftool` output to a file's metadata (needs `exiftool` on `PATH`) |
| `GLEANN_PDF_MARKER_ONLY` | off | Set to `1` to extract PDF text with the marker plugin only, without the page-by-page vision pass |
| `GLEANN_TEXT_ENCODING` | `windows-1254` | Encoding of text files that are neither UTF-8 nor marked with a byte order mark (a label such as `windows-1251`, `iso-8859-2` or `shift_jis`). The default also reads Western European files. HTML files that declare an encoding use it |
| `GLEANN_AUDIO_PLUGIN_URL` | registered plugin | Base URL of the audio transcription plugin; `off` or `none` disables it. When unset, gleann takes the URL of a registered audio plugin and sets this variable for the process |
| `GLEANN_AUDIO_LANGUAGE` | config `audio_language`, else auto-detect | Language code (`tr`, `en`, ...) or comma list of candidates (`tr,en`) sent to the audio transcription plugin with every file; `auto` forces detection. The variable beats the config key; an invalid value is ignored. See `audio_language` in [configuration](configuration.md) |
| `GLEANN_VISION_PLUGIN_URL` | registered plugin | Base URL of the vision plugin; `off` disables it. When unset, gleann takes the URL of a registered vision plugin |
| `GLEANN_AUDIO_PLUGIN_TOKEN` | plugin token | Bearer token sent to the audio plugin at `GLEANN_AUDIO_PLUGIN_URL`. gleann sets it for the process from the plugin's stored token (or `token` in plugins.json) when it resolves the audio plugin |
| `GLEANN_VISION_PLUGIN_TOKEN` | plugin token | Bearer token sent to the vision plugin at `GLEANN_VISION_PLUGIN_URL`, set the same way |
| `GLEANN_MARKER_PLUGIN_URL` | `http://localhost:8766` | Base URL of the marker (PDF to text) plugin |
| `GLEANN_DOCLING_VLM` | — | Set to `1` by gleann (unless you set it) when the granite-docling model `~/.gleann/models/granite-docling/granite_docling_bitnet_dense.eifm` exists; gleann itself does not read it afterwards |

**Indexing**: When set, `gleann index build` processes images/audio/video files through the multimodal model, converting them to text descriptions for search.

**Chat**: Use `gleann ask <index> <question> --attach <file>` to analyze media during RAG queries.

## Plugin Settings

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_PLUGIN_OWNER` | — | Default GitHub owner for plugin downloads |
| `GLEANN_GITHUB_API` | `https://api.github.com` | Root of the GitHub REST API used to look up plugin releases (GitHub Enterprise, a mirror or a test server) |
| `GLEANN_SKIP_CHECKSUM` | — | `1` lets `gleann update`, `gleann plugin install` and `gleann plugin update` install a release file for which the release publishes no SHA-256 checksum. A checksum that does not match is refused all the same |
| `GLEANN_PLUGIN_STOP_GRACE` | `10s` | How long an auto-started plugin may take to exit after SIGINT before gleann kills it (a Go duration such as `30s` or `500ms`); invalid or non-positive values keep the default. The same value bounds the wait for the process to be reaped |
| `GLEANN_EMBEDDING_QUERY_TIMEOUT` | config `embedding_query_timeout`, else `10s` | How long a search waits for the embedding of its query (a Go duration; invalid, zero or negative values are ignored). Past it the search falls back to BM25 and the embedder is skipped for a cool-down; not applied to the in-process providers (`eif`, `native`). Beats the config key |
| `GLEANN_PLUGIN_START_TIMEOUT` | config `plugin_start_timeout`, else `30s` | How long gleann waits for a plugin it starts to become healthy (a Go duration such as `30s` or `4m`); the variable beats the config key. Invalid, zero or negative values are ignored; a value above `30m` is used as `30m`. Raise it on a slow device whose document reader needs minutes to start. A REST upload waits this long, then starts the plugin once more and waits again before answering `503` |
| `GLEANN_LAUNCHER` | — | Set by the self-extracting launcher of the full build to its own path; `gleann update` replaces that file and `gleann install` installs it. Do not set it by hand |
| `GLEANN_PLUGIN_TOKEN` | generated per plugin | Set by gleann in the environment of every plugin process it launches: the plugin's bearer token (the `token` configured in plugins.json, else the per-plugin token stored in `<gleann home>/auth/plugins/<name>.token`, created on first launch and shared by all gleann processes). The plugin must require `Authorization: Bearer <token>` on every route except `/health`. Do not set it by hand |

### Embedded runtime threads

`OMP_NUM_THREADS` sets the worker threads of the embedded `eif` runtime. Unset, gleann uses the
cores that are idle at the moment (at least 4).

### Vulkan encoder (`BITLLM_BERT_GPU`) - experimental, unsupported

`BITLLM_BERT_GPU=1` asks the embedded `eif` runtime to run the BERT encoder on
a Vulkan GPU, `BITLLM_BILGE_GPU=1` the bilge-embedding model; `BITLLM_GPU=1` is the
switch for all of them, and `BITLLM_GPU=0` turns them off. They only
have an effect in an `eif` build whose bitllm.c was built with Vulkan (`-DBITLLM_ENABLE_VULKAN=ON`; bitllm.c defaults to ON on Linux,
Windows, macOS and Android). The release assets, `make full` and the
Taskfile builds pass `-DBITLLM_ENABLE_VULKAN=OFF`, so the variables bring no GPU there;
`make build-eif` builds with Vulkan (`BITLLM_EIF_VULKAN=0` leaves it out).

The GPU path keeps one process-wide GPU context and is not thread-safe, while
gleann runs several model instances in parallel threads, so it crashed with
SIGSEGV. When one of the variables is set, gleann now logs a warning and lets only one
call into bitllm.c run at a time (embedding, reranking, and loading or freeing
a model share one lock) with a single embedding worker. That keeps the process
alive but gives no speed-up, and it is not tested on real GPUs. gleann cannot
tell whether the linked bitllm.c has Vulkan code, so the one-at-a-time mode
applies to every `eif` build while the variable is set, also to those that
ignore it otherwise: unset it to get the parallel CPU workers back. Treat the
GPU encoder as unsupported.

## Installer (`scripts/install.sh`)

Read by the install script. `GLEANN_SKIP_CHECKSUM` is also read by `gleann update` and the plugin commands (see [Plugin Settings](#plugin-settings)).

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_VARIANT` | `lite` | Build to install: `lite` (pure Go) or `bitllm` (alias `eif`: in-process embeddings and reranking; linux-amd64, linux-arm64 and darwin-arm64) |
| `GLEANN_BITLLM` / `GLEANN_EIF` | — | `1` is the same as `GLEANN_VARIANT=bitllm` |
| `GLEANN_VERSION` | latest release | Version to install, for example `v1.29.5` |
| `GLEANN_INSTALL_DIR` | `~/.local/bin` | Directory for the binary |
| `GLEANN_SKIP_CHECKSUM` | — | `1` installs without verifying the SHA-256 checksum |
| `GLEANN_REPO` / `GLEANN_RELEASES_URL` | `tevfik/gleann` / its GitHub releases | Another repository or a release mirror; `GLEANN_GITHUB_API` applies too |

## Standard Variables

`HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` apply to outgoing HTTP requests, except those to `proxy_upstreams` servers. `EDITOR`, then `VISUAL`, is the editor of `gleann config edit`.

## Benchmarks

Read by `gleann benchmark` and the benchmark runner; they only add retrieval strategies or output.

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_BENCH_RERANK` | — | `1` adds reranked strategies to the benchmark, using the saved reranker settings |
| `GLEANN_BENCH_RERANK_MODEL` | saved setting | Reranker model for those strategies |
| `GLEANN_BENCH_RERANK_PROVIDER` | saved setting | Reranker provider for those strategies |
| `GLEANN_BENCH_RERANK_URL` | — | Base URL of a reranking server (for example `llama-server --reranking`); selects the Jina-compatible provider |
| `GLEANN_BENCH_RERANK_POOL` | `20` | Candidates sent to the reranker |
| `GLEANN_BENCH_RERANK_CHARS` | `500` | Characters of each candidate the reranker sees (`0` or more) |
| `GLEANN_BENCH_EXPAND_MODEL` | — | Ollama model for HyDE query expansion; adds HyDE strategies (and HyDE plus rerank when reranking is on) |
| `GLEANN_BENCH_PERTASK` | — | File to write one JSON line per (task, strategy) to, for paired significance tests |

## CLI ↔ Server Coordination

The memory store (`memory.sqlite`) can be opened by several processes at once, so the CLI does not need a running server. When a local `gleann serve` instance answers, the memory commands (`remember`, `forget`, `list`, `search`, `clear`, `add`, `stats`) still route through its REST API, so that a deployment can keep every write in one server process.

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_REMOTE_ADDR` | `server_addr` from the config, then the running server's address, then `http://localhost:8081` | Base URL of a running `gleann serve` instance. Set to `off` to disable REST auto-routing and always open the local `memory.sqlite` |

When the auto-probe succeeds, affected commands print a `(via running server)` tag so it is obvious which path serviced the request.

## Index Format and Incremental Updates

Every index is format 2: one SQLite database `<index_dir>/<name>/<name>.db` with the passages, the persisted FTS5 lexical index (AND-first queries; in indexes of 10,000 passages or more, query words found in over 20% of the passages are dropped), the manifest and the code graph. `GLEANN_STORE_FORMAT`, `GLEANN_LEXICAL` and `GLEANN_LEXICAL_OPTS` were removed in v1.20: a value still set is ignored and gleann prints a one-line notice. Indexes built by gleann v1.9 or earlier are converted with `gleann index migrate <name>` (or rebuilt with `gleann index rebuild <name>`).

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_DELTA_MIN` / `GLEANN_DELTA_SHARE` | `4096` / `0.02` | Format-2 incremental updates (RFC 005): a sync keeps new vectors in a small delta file until it holds more than `max(GLEANN_DELTA_MIN, GLEANN_DELTA_SHARE x live passages)` entries; the sync that crosses the limit rebuilds the main vector file from the stored vectors (a merge, no re-embedding) |
| `GLEANN_DEAD_SHARE` / `GLEANN_DEAD_SHARE_PRUNED` / `GLEANN_DEAD_MIN` | `0.05` / `0.05` / `256` | Share of dead vector slots (removed or replaced passages) that triggers the same rebuild with dense slots, and the number of dead slots below which it never does; an explicit share sets the minimum to 0 unless `GLEANN_DEAD_MIN` is given |
| `GLEANN_BUILD_BATCH_FILES` / `GLEANN_BUILD_BATCH_MB` | `64` / `64` | Streaming batch limits for `gleann index build` on large corpora: files are read, embedded, and flushed in bounded batches (`Build` + `UpdateIndex`) to bound peak RAM. Set `GLEANN_BUILD_BATCH_FILES=0` to disable batching |
| `GLEANN_NATIVE_PDF_WORKERS` | `min(GOMAXPROCS/2, 2)` | Maximum concurrent pure-Go fallback PDF extractions (`ledongthuc/pdf`) during indexing (clamped to `1..8`) to prevent parallel PDF memory spikes |
| `GLEANN_SEMANTIC_HEADINGS` | `1` (on) | Set to `0` to disable semantic heading promotion during indexing; projected from `rag.ingestion.semantic_headings` by CLI build/rebuild/sync commands |
| `GLEANN_DISABLE_SEMANTIC_HEADINGS` | _(unset)_ | Set to `1` to disable semantic heading promotion during indexing (alias for `GLEANN_SEMANTIC_HEADINGS=0`) |
| `GLEANN_GRAPH_EXACT` | on | `0`/`false`/`off`/`no` turns off exact `go/types` call resolution in format-2 graph builds and incremental syncs (syntactic `go/ast` only) |

## LLM Context Window

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_OLLAMA_NUM_CTX` | `32768` (only when `--no-limit` / `max_tokens=0`) | Force the `num_ctx` value sent to Ollama. When the user requests unbounded generation (`--no-limit`), Gleann widens the context window to avoid silent truncation of large RAG payloads. Set to a smaller value to cap VRAM usage; setting it in budgeted mode (`max_tokens>0`) also overrides the model default |

## Docker Example

```yaml
# docker-compose.yml
services:
  gleann:
    image: gleann:latest
    environment:
      GLEANN_INDEX_DIR: /data/indexes
      OLLAMA_HOST: http://ollama:11434
    volumes:
      - gleann-data:/data/indexes
```

## CI/CD Example

```bash
# GitHub Actions
env:
  OPENAI_API_KEY: ${{ secrets.OPENAI_API_KEY }}
  OPENAI_BASE_URL: https://api.openai.com/v1
  GLEANN_INDEX_DIR: /tmp/gleann-indexes

# Build and search in CI
gleann setup --bootstrap
gleann index build docs --docs ./docs/
gleann search docs "API breaking changes" --json
```

## Shell Configuration

Add to your `~/.bashrc`, `~/.zshrc`, or `~/.config/fish/config.fish`:

```bash
# Use a remote Ollama server
export OLLAMA_HOST=http://gpu-server.local:11434

# Use OpenAI API key
export OPENAI_API_KEY=sk-...

# Custom index directory
export GLEANN_INDEX_DIR=/data/gleann/indexes
```

## Precedence

Settings are resolved in this order (highest priority first):

1. **CLI flags** — `gleann ask --model gpt-4 ...`
2. **Environment variables** — `OLLAMA_HOST=http://... gleann ask ...` (except the ones the tables above call a fallback)
3. **Config file** — `~/.gleann/config.json`
4. **Built-in defaults** — Defined in source code
