# Configuration Guide

Gleann uses a layered configuration system. Settings are loaded in this order (later sources override earlier ones):

1. **Built-in defaults** (in source code)
2. **Config file** (`~/.gleann/config.json`, created by `gleann setup`)
3. **Environment variables** (`GLEANN_*`, `OLLAMA_HOST`, … — see [Environment Variables](env-vars.md))
4. **CLI flags** (highest priority)

A few settings differ: `OPENAI_BASE_URL`, `OPENAI_API_KEY` and `ANTHROPIC_API_KEY` are fallbacks *below* the config file (used only when it has no value).

## Setup Wizard

The easiest way to configure Gleann:

```bash
gleann setup
```

This interactive TUI guides you through:
- Embedding provider selection (Ollama, OpenAI, etc.)
- Model selection
- Index directory
- Plugin installation

## Config Validation

To verify the structure and validity of your config file and perform connection diagnostics, run:

```bash
gleann config validate
```

This command parses `~/.gleann/config.json`, displays active providers/models/directories, and runs checks to:
- Verify that the configured `index_dir` exists and is writeable.
- Verify connectivity to the Ollama service (if selected as provider) and print hints if unreachable or if it rejects the request with HTTP 401/403 (missing `ollama_api_key`).

## Ollama Behind an Auth Proxy / Hosted Ollama

Plain local Ollama needs no key. If your Ollama endpoint requires authentication
(reverse proxy with bearer auth, hosted/OpenAI-compatible Ollama), configure an
optional key; gleann then sends `Authorization: Bearer <key>` on every Ollama request
(chat, streaming chat, embeddings, reranker, `/api/tags` model listing, multimodal,
model pulls, `gleann doctor`):

```bash
gleann config set ollama_host https://ollama.example.com
gleann config set ollama_api_key <key>     # aliases: ollama-api-key, ollama_key
export OLLAMA_API_KEY=<key>                # alternative: environment variable (beats the saved key)
gleann ask docs "question" --ollama-api-key <key>   # one-off override
gleann setup --bootstrap --host https://ollama.example.com --ollama-api-key <key>
```

Precedence: `--ollama-api-key` flag → `OLLAMA_API_KEY` → `ollama_api_key` in
`~/.gleann/config.json`, in every command, the MCP server and the TUI. The key is chosen per provider: the embedding and LLM providers are
resolved independently, `ollama` uses `ollama_api_key`, `openai` uses `openai_api_key`,
so an OpenAI key is never sent to Ollama (and vice versa). `--api-key` still overrides the
key for whichever LLM provider is active.

The setup wizard (`gleann setup`) asks for this key in an optional, masked step right after
the Ollama URL (press Enter to skip), and the Web UI exposes it in the API Key field when
the provider is `ollama`. `gleann config show` and `gleann config get <key>` mask all API keys.

## Config File

Location: `~/.gleann/config.json`

```json
{
  "embedding_provider": "ollama",
  "embedding_model": "bge-m3",
  "ollama_host": "http://localhost:11434",
  "index_dir": "~/.gleann/indexes",
  "backend": "diskann",
  "llm_provider": "ollama",
  "llm_model": "llama3.2:3b",
  "word_wrap": 0,
  "roles": {
    "devops": ["You are a DevOps expert. Focus on CI/CD, containerization, and infrastructure."],
    "security": ["You are a security auditor. Identify vulnerabilities and suggest fixes."]
  },
  "format_text": {
    "json": "Respond ONLY with valid JSON. No markdown, no explanation.",
    "csv": "Respond with CSV data. Use commas as separators, include a header row."
  }
}
```

### Fields

| Field | Default | Description |
|-------|---------|-------------|
| `embedding_provider` | `ollama` | Provider for embeddings: `ollama`, `openai`, `llamacpp`, `eif` (requires `-tags eif`), `gemini` |
| `embedding_model` | `bge-m3` | Embedding model name |
| `code_embedding_provider` | — (embedding provider) | Optional embedding provider override for source code indexing (e.g. `eif`/`bitllm`, `ollama`, `openai`). Empty uses `embedding_provider`. CLI: `--code-provider` |
| `code_embedding_model` | — (embedding model) | Embedding model for source code in mixed indexes. Empty uses `embedding_model`. CLI: `--code-model` |
| `doc_embedding_provider` | — (embedding provider) | Optional embedding provider override for document indexing (e.g. `eif`/`bitllm`, `ollama`, `openai`). Empty uses `embedding_provider`. CLI: `--doc-provider` |
| `doc_embedding_model` | — (embedding model) | Embedding model for documents in mixed indexes. Empty uses `embedding_model`. CLI: `--doc-model` |
| `ollama_host` | `http://localhost:11434` | Ollama server URL. `OLLAMA_HOST` overrides it. CLI: `--host` |
| `ollama_api_key` | — | Optional API key for Ollama, sent as `Authorization: Bearer <key>` on every Ollama request (chat, embeddings, reranker, model listing, multimodal). Only needed when Ollama sits behind an auth proxy or is a hosted Ollama endpoint. The `OLLAMA_API_KEY` environment variable beats it. Never sent to OpenAI/Anthropic |
| `openai_api_key` | — | OpenAI API key (if using openai provider). Never sent to Ollama |
| `openai_base_url` | — | OpenAI-compatible API base URL (vLLM, LM Studio, llama-server, Ollama's `/v1`, ...); `http://host:8000` and `http://host:8000/v1` are the same. **Required for the `openai` provider** (chat and embeddings): without it (or `OPENAI_BASE_URL`) gleann refuses to send anything and never falls back to OpenAI's cloud. Set `https://api.openai.com/v1` to use OpenAI's cloud, which sends your documents and questions there. The Ollama host is never used as an OpenAI endpoint |
| `embedding_base_url` | — | A separate OpenAI-compatible server for embeddings, used by the `openai` embedding provider instead of `openai_base_url` (chat keeps `openai_base_url`). Same URL rules: trailing slashes and a trailing `/v1` are dropped. Unset: embeddings use `openai_base_url`, as before. Env: `GLEANN_EMBEDDING_BASE_URL` (wins over the config key). `--openai-base-url` on `gleann index build`, `sync` or `gleann search` also wins over the config key; on `ask`, `chat` and `serve` that flag names the chat server only. Not used by `ollama`, `eif`, `gemini` or the embedded `llamacpp` server. Takes effect on the next embedding call in `gleann serve` after a save |
| `embedding_api_key` | — | API key for `embedding_base_url`, sent as `Authorization: Bearer <key>` to the embedding server only. A secret: redacted in `GET /api/config` and `/api/settings`, never logged. Env: `GLEANN_EMBEDDING_API_KEY`. While a separate embedding URL is set, `openai_api_key` is **not** used for it (the chat key stays with the chat server) |
| `embedding_batch_size` | `0` | Texts per embedding request, for every provider. `0` = `batch_size`, else the provider default (Ollama 256, llama.cpp 32, built-in 64, others 100) |
| `embedding_concurrency` | `0` | Embedding requests in flight at once, for every provider. `0` = `concurrency`, else the provider default (Ollama and llama.cpp 2, built-in 1, others 20) |
| `embedding_max_chars` | unset | Character cut applied to each text before it is embedded. Unset or `-1`: the token-limit estimate of the model (about 448 tokens for a model that reads 512, about 800 bytes for an unknown model name), except for the built-in `eif` engine, which tokenizes itself and gets the whole text. `0`: no cut, the whole text goes to the server, which must truncate by tokens itself. A positive number: cap at that many bytes. A change alters the vectors of long passages: rebuild existing indexes (the embedding cache keys on the cut, so stale vectors are not reused) |
| `anthropic_api_key` | — | Anthropic API key (if using the `anthropic` LLM provider). Never sent to Ollama |
| `index_dir` | `~/.gleann/indexes` | Root directory for all index data. Each named index `<name>` is a directory `<name>/` holding one SQLite database `<name>.db` (passages, FTS5 lexical index, manifest, code and document graph), the vector files and the metadata, plus the index lock file `<name>.lock` next to it; a memory namespace's vector index is the index `<name>_memory_vectors`. Memory entities live in `memory.sqlite` in the gleann home, not here |
| `backend` | `auto` (`faiss` in a build with FAISS) | Vector search backend of new indexes: `auto`, `hnsw`, `flat`, `diskann`, `faiss`, `faiss-hybrid` (see [Vector Backends](#vector-backends)) |
| `use_mmap` | unset | `true`: memory-map the vector index for every backend; `false`: load it into RAM. Unset: the per-backend keys decide; both default to memory-mapped. The old keys `hnsw_config.use_mmap` and `diskann_config.use_mmap` are still read when `use_mmap` is unset. On Windows the "mapped" mode reads the file into memory and closes it (Windows cannot rename a new generation over a mapped or open file, which every incremental update and merge does while `serve` keeps the old searcher), so an open index costs its file size in RAM there. CLI flag: `--no-mmap`, env: `GLEANN_MMAP` |
| `searcher_cache_budget` | `0` (unlimited) | Memory budget for cached index searchers in `gleann serve` and the MCP server (e.g. `500MB`, `1GB`, `100MiB`, or bytes as an integer). Evicts least-recently-used searchers when total estimated resident size exceeds the budget. Env: `GLEANN_SEARCHER_CACHE_BUDGET` |
| `batch_size` / `concurrency` | `0` (provider default) | Texts per embedding request and requests in flight; `embedding_batch_size` and `embedding_concurrency` win over them. CLI: `--batch-size` / `--concurrency` |
| `hnsw_config`, `diskann_config`, `faiss_config` | — | Parameters of the vector backends (see [Vector Backends](#vector-backends)). Keys left out keep their defaults, a value out of range is skipped with a warning |
| `llm_provider` | `ollama` | Provider for ask/chat: `ollama`, `openai`, `anthropic`, `eif` (requires `-tags eif`: the `gleann-full` and `gleann-eif` builds), `llamacpp` (a local GGUF in `llm_model`; `gleann ask`, `gleann chat` and the TUI start an embedded llama-server for it, the REST API, the web UI and the MCP server refuse it) |
| `llm_model` | `llama3.2:3b` | LLM model for ask/chat commands when the config sets none. The interactive `gleann setup` wizard saves the model you pick, or `gemma3:4b` when it lists no models; `setup --bootstrap` picks a model from the ones it detects on your LLM server (`gemma3:4b` when none are reachable) |
| `llamacpp_config.auto_download` | `false` | Explicit opt-in to foreground model downloads. When `true` and the llamacpp embedding model (and the llamacpp LLM, if configured) is a model of the catalogue (`gleann models list`) that is not installed, the next command that starts the embedded engine (`gleann serve`, `index build`, `search`, ...) downloads it right then through the same code as `gleann models download <id>`: progress on stderr, size and sha256 checked, written to a `.part` file that is renamed only when complete (a failure or Ctrl-C leaves no file). Already installed models and models that are not in the catalogue are left alone. `false` or unset: gleann never downloads a model by itself, and it never downloads in the background. A catalogue id in `embedding_model` (the first-run default `bge-m3` works) is mapped to the installed file at start; the config is left as written. The same resolver runs for index builds and syncs started by `gleann mcp` (`gleann_sync`) or the server: with the flag on, such a call blocks until the foreground download finishes; with it off it fails fast with the `gleann models download` hint. |
| `setup_notice` | — | Written by first-run auto-setup, `setup --bootstrap` and `setup --auto` when Ollama is not reachable: how to get models (install Ollama, or use `llamacpp` and `gleann models download <id>`, or opt in with `llamacpp_config.auto_download`). Informational only; it is removed again once Ollama answers or the configured local embedding model is installed |
| `temperature` | `0.7` | Sampling temperature for the interactive chat (`gleann chat`), REST `/ask` and the OpenAI proxy (0–2): 0 = focused and repeatable, higher = more creative. 0 is a value of its own, not "unset"; delete the key for the default. A Claude model that refuses a temperature is asked without it. Not read by a one-off `gleann ask` |
| `repeat_penalty` | `1.1` | Repeat penalty (1–2): 1.0 = off, higher discourages the model from repeating itself. Read by `gleann ask` and the interactive chat |
| `max_tokens` | `2048` | Upper limit on the length of one answer in the interactive chat, REST `/ask` and the OpenAI proxy (64–131072). `setup --bootstrap` saves `4096`. A Claude model that thinks gets up to 8192 tokens on top for its thinking, which Anthropic counts and bills as output |
| `system_prompt` | — (gleann default) | Instructions given to the model before every conversation in the interactive chat, REST `/ask` and the OpenAI proxy. Empty uses gleann's built-in system prompt |
| `rerank_enabled` | `false` | Rerank search results (CLI `search`/`ask`, REST, MCP, chat). `--rerank` turns it on for one command, `--no-rerank` off |
| `rerank_provider` | `auto` | Reranker engine: `auto`, `eif` (built-in bitllm.c cross-encoder), `ollama`, `llamacpp`, `jina`, `cohere`, `voyage`. `auto` uses the built-in engine when the build has it and the model is a local GGUF, otherwise the embedding provider |
| `rerank_model` | built-in: `mmarco-mMiniLMv2-L12-H384-v1-Q8_0.gguf`; server: `bge-reranker-v2-m3` | Reranker model: a catalog id, a GGUF in `~/.gleann/models` or a path for the built-in engine, a model name for a server |
| `rerank_url` | — | A `/v1/rerank` server (`llama-server --reranking`), for example `http://127.0.0.1:8791`. Setting it selects the `llamacpp` engine when `rerank_provider` is `auto`; an explicit `rerank_provider` stays. With `llamacpp` and no URL gleann uses `http://localhost:8787`. CLI: `--rerank-url`; REST: `reranker_config.base_url` (only this URL for a query-scope token; another one needs admin) |
| `rerank_max_chars` | `2000` for the built-in engine; no cut for a server | Each candidate is cut to this many characters before the reranker reads it. `0` = the default for the engine, `-1` = never cut. The same value is accepted as `search_config.reranker_config.max_doc_chars` in `config.json` (the flat key wins). The `llamacpp` engine also cuts to what the server's context holds. CLI: `--rerank-chars`; REST: `reranker_config.max_doc_chars` |
| `expand` / `expand_model` | `false` / chat model | HyDE query expansion (see Query expansion), off by default. `--expand` turns it on for one command, `--no-expand` off; save `expand: true` to enable it for every search |
| `translate_questions` | `true` | In `ask`, chats, the OpenAI proxy, MCP `gleann_ask` and A2A, a question in another language than the index is translated by the model that answers, and the search uses the translation; an index with Turkish and English text is searched for both (see Query expansion). The same model reads what a question says about time ("the latest invoice", "last month") and the search is limited or ordered by the dates of the documents; that is one more short request per question (see [REST API](api.md#ask-rag)). `false` turns both off; `--no-expand` or `"expand": false` does so for one question |
| `top_k` | `10` | Passages retrieved per question (1–100). CLI: `--top-k`. A question about a time gets more of them when they are short (see [REST API](api.md#ask-rag)) |
| `storage_mode` | `store` | Vector storage of new indexes: `store` or `recompute` (see below) |
| `proxy_cover` | `false` | Pass-through answers over several indexes: an index whose best passage is close to the overall best keeps it in the context (`X-Gleann-Cover` per request). See [REST API](api.md) |
| `proxy_cover_margin` | `0.1` (0 = default) | Cover: largest vector distance gap to the overall best that still counts as close. A starting point, tune it for your embedding model (`X-Gleann-Cover-Margin`) |
| `proxy_cover_share` | `0.6` (0 = default) | Cover: smallest fraction (0-1) of the overall best BM25 score that counts as close (`X-Gleann-Cover-Share`) |
| `proxy_cover_floor` | `1.0` (0 = default) | Cover: smallest BM25 score that counts as close at all (`X-Gleann-Cover-Floor`) |
| `embedding_query_timeout` | `10s` | How long a search waits for the embedding of its query, as a Go duration (`10s`, `1m`). When it passes, that search answers from BM25 and the embedder is skipped for a 20 s cool-down. The first embedding of a loaded index only falls back (the model may still be loading), and the in-process providers (`eif`, `native`) have no deadline. Raise it for a big model or a slow or busy embedding server. Invalid, zero and negative values mean the default; applies at once to a running server. `GLEANN_EMBEDDING_QUERY_TIMEOUT` overrides it. Editable in the TUI, `PUT /api/settings` and `gleann config set embedding_query_timeout 30s` |
| `build_prompt_template` | unset | Text put in front of every passage when an index is built: a plain prefix, not a template (there is no `{text}` placeholder; the text is `prefix + passage`). See [Prompt prefixes](#prompt-prefixes-build_prompt_template-and-query_prompt_template). |
| `query_prompt_template` | unset | Text put in front of every search query, as recorded by the build. Instruction models want only this one. |
| `plugin_start_timeout` | `30s` | How long gleann waits for a document reader plugin it starts to become healthy, as a Go duration (`30s`, `4m`; a value above `30m` is used as `30m`). Raise it on a slow device whose reader needs minutes to start (for example while a large model loads after boot). Invalid, zero and negative values mean the default, and a value above `30m` is used as `30m`; a save through `gleann config set`, `PUT /api/settings` or `POST /api/config` refuses them. `GLEANN_PLUGIN_START_TIMEOUT` overrides it. Editable in the settings screens (group Indexes), `PUT /api/settings` and `gleann config set plugin_start_timeout 4m`; applies live to the next build, sync, upload or plugin call made by the server, no restart (the `gleann plugin` commands and the TUI plugin screen use the variable or the default only). A REST upload waits up to this long, starts the plugin once more and waits again before it answers `503` with `Retry-After` (see [REST API](api.md#upload-a-document)) |
| `audio_language` | — (auto-detect) | Language of the speech in audio files, a two or three letter ISO 639 code such as `tr`, `en` or `yue` (region forms such as `pt-br` are refused), or a comma list of candidates such as `tr,en` (each code is checked, duplicates are dropped, the order is kept); the plugin then detects the language among the listed ones and transcribes with the most probable. Empty or `auto` lets the plugin detect among all languages. Whisper's detection can pick a wrong language for short clips (for example Turkish heard as Hungarian), so set it when your audio is in one known language. gleann sends it as the form field `language` with every file of a build, sync, watch update and upload. A single code is global: audio in another language than the one set is transcribed badly. For a corpus in a few known languages use a list (`tr,en`); the list is part of the cache key. List the preferred language first: gleann-plugin-sound uses the first listed language when no candidate is clearly detected (below 10% probability). A plugin without support for the field or for lists (an older one, or one of 1.5 with a backend other than whisper) uses its own configured language, which is plain detection only when it has none set. The language is part of the transcript cache key, so a rebuild with another language transcribes again; `index sync` leaves unchanged audio files alone, so rebuild the index to re-transcribe what is already indexed (and after upgrading an old plugin, clear `~/.gleann/cache/multimodal` first: its text was cached under the language key too). The plugin's own language setting (`language` in its settings screen or `sound.json`, `--language` in its registered command) works with any version, applies to everything it transcribes and needs a restart of the plugin. `GLEANN_AUDIO_LANGUAGE` overrides it. Editable in the settings screens (group Indexes), `PUT /api/settings` and `gleann config set audio_language tr`; applies live to the next build, sync or upload, no restart. Needs gleann-plugin-sound 1.3.5 or newer; an older one ignores it. Up to version 1.5 of the plugin only its whisper backend honours it; later versions pass it to every model, and TinyASR takes the language pack that has it. An invalid `GLEANN_AUDIO_LANGUAGE` prints a warning and the config value applies. A running `gleann index watch` CLI keeps the config it started with, so restart it after changing the setting (the server picks the change up live) |
| `proxy_context_intro` | — | The sentence that opens the retrieved context in pass-through mode. Unset, it follows the language of the user's last message (attachments left out): Turkish gets a Turkish text ending "Kullanıcının sorusunun dilinde (Türkçe) yanıt ver." with a `Bağlam:` label; English gets "Use the following context, retrieved from the user's documents, to answer. If it does not contain the answer, say so." and "Answer in English, the language of the user's question."; anything else gets the English sentence and "Answer in the language of the user's question." A configured intro always wins and gets the English rule for an English question, the neutral rule otherwise, so it can be in any language or name your documents. `GLEANN_PROXY_CONTEXT_INTRO` overrides it. See [REST API](api.md) |
| `proxy_upstreams` | — | A list of other LLM servers (base URLs such as `["http://10.0.0.20:8080","http://10.0.0.21:8080"]`) that a pass-through request may choose with the `X-Gleann-Upstream` header, for example when several machines each serve a model. The configured LLM server is always allowed with its key. Requests to the listed servers carry **no API key**. Entries are stored in canonical form `scheme://host[:port]` (no user name, query or path); an invalid entry makes a settings save fail (`gleann config set`, `PUT /api/settings`, `POST /api/config`) and is skipped with a warning when found in the config file or in `GLEANN_PROXY_UPSTREAMS`. Prefer IP addresses: a host name is trusted as your DNS resolves it. Editable in the settings screens and `PUT /api/settings` (admin scope; not a protected key); changes apply without a restart. `GLEANN_PROXY_UPSTREAMS` (comma-separated) replaces it: while it is set the settings screens and `GET /api/settings` show the field as locked, and a save that changes the list answers with a notice. Messages about a refused entry show only its `scheme://host[:port]`. See [REST API](api.md) |
| `proxy_response_headers` | — | A list of extra upstream response headers that pass-through mode copies to the client, besides `Content-Type`, `Cache-Control` and `X-Request-Id` (case-insensitive), e.g. `["X-Upstream-Budget"]`. Hop-by-hop headers, `Set-Cookie`, `Content-Length`, `Access-Control-*`, `X-Gleann-*`, `WWW-Authenticate`, `Location`, `Content-Location` and `Refresh` are refused. Editable in the settings screens and `PUT /api/settings` (not a protected key); changes apply without a restart. `GLEANN_PROXY_RESPONSE_HEADERS` (comma-separated) overrides it. See [REST API](api.md) |
| `proxy_mode` | — | `passthrough` makes `POST /v1/chat/completions` forward the client's request unchanged (plus the retrieved context) and stream the LLM server's reply back byte for byte; empty uses gleann's chat client. `GLEANN_PROXY_MODE` overrides it. See [REST API](api.md) |
| `auth` | `on` | REST API authentication: `on` (token required) or `off` (accepted only on a loopback address). `GLEANN_AUTH` overrides it |
| `cors_origins` | — | Origins whose web pages may call the API, e.g. `["https://app.example.com"]`. `GLEANN_CORS_ORIGINS` adds more. These origins are also the only foreign ones allowed to send `POST`/`PUT`/`PATCH`/`DELETE` requests; any other `Origin` gets `403` |
| `allowed_roots` | home directory | Directories a REST client may have the server index or read: `index-path`, `update` `docs_root`, `watch` `dir`, graph `docs_dir`. Other paths and gleann's own data get `403`. `GLEANN_ALLOWED_ROOTS` (path-list separated) overrides it. The command line is not restricted. See [REST API](api.md) |
| `rate_limit` / `rate_burst` | `60` / `120` | Requests per second / burst per client address (loopback clients are not limited). `GLEANN_RATE_LIMIT` / `GLEANN_RATE_BURST` override them |
| `server_enabled` | `false` | Include the REST API server in the installation: `gleann setup` prints the start command for `gleann serve` (web UI and REST API) with `server_addr`. Install-time choice (`gleann setup` → All Settings, Services) |
| `server_addr` | `127.0.0.1:8081` | host:port that `gleann serve` binds when neither `--addr` nor `--port` is given; the service unit and the remote memory client use it too. `0.0.0.0` exposes it to the network (a token is required). CLI: `serve --addr` / `--port` |
| `mcp_enabled` | `false` | Register gleann's MCP server with supported editors (Claude Code, Cursor, …) during installation so AI agents can use gleann's tools. `setup --bootstrap` saves `true`. Install-time choice like `server_enabled`; `gleann mcp install` registers it at any time |
| `word_wrap` | `0` | Wrap output at N columns (0 = terminal width) |
| `multimodal_model` | — | Ollama model for media files (see [Multimodal Processing](#multimodal-processing)). Env, when unset: `GLEANN_MULTIMODAL_MODEL` |
| `a2a_enabled` / `a2a_base_url` | `true` / derived | Agent-to-Agent endpoints (see [A2A Protocol](#a2a-protocol)) |
| `rag` | — | Object with the retrieval, graph, reranker, context and chunking settings (see [Retrieval pipeline](#retrieval-pipeline-rag)) |
| `roles` | — | Custom named roles (map of name → system prompt lines) |
| `format_text` | — | Custom format instructions (map of format name → instruction) |

Most fields above are also editable from `gleann setup` → All Settings and from the web UI (System → Settings); both are built from the same list, so they offer the same values and checks. The screens do not list `use_mmap`, `searcher_cache_budget`, `batch_size`, `concurrency` and the backend parameters (`gleann config set use_mmap false`, `gleann config set hnsw_config.ef_search 256`), `rag` (`gleann config set rag.<group>.<key> <value>`), or `llamacpp_config`, `roles` and `format_text` (edit the file with `gleann config edit`). Saves from the screens and `gleann config set` keep every key they do not show. gleann itself writes `setup_notice`, `completed`, `install_path` and `install_completions`. `gleann config set` before the first setup does not count as a setup: a later `gleann setup --bootstrap` keeps the values you set.

### Retrieval pipeline (`rag`)

An optional object in `config.json`; keys left out keep their defaults. Set one key with, for example, `gleann config set rag.context.token_budget 8000`. CLI flags and flat keys that are set (`top_k`, `rerank_*`, `expand*`) win over it. With a `rag` object present, its defaults apply to every key it does not name: new indexes use chunks of 500 instead of 512 (unless the size [follows the embedding model](#chunk-size-and-the-embedding-model)), and a failing reranker is an error (`rerank.strict`).

| Group | Keys and defaults |
|-------|-------------------|
| `rag.retrieval` | `top_k` 10, `hybrid_alpha` 0.7, `fusion` `rrf` (or `convex`), `adaptive_alpha` false, `min_score` 0, `one_per_file` false, `doc_prior` false, `doc_prior_weight` 0.15 (0–0.5), `kind` empty (`code`, `docs`), `include_tests` false, `max_bm25_passages` 0, `filters` none, `filter_logic` `and`, `expand` false, `expand_model` empty |
| `rag.graph` | `context` false, `crossref` true, `crossref_scan_top_k` 5, `crossref_max_refs` 2, `crossref_max_hops` 2, `crossref_decay` 0.6, `parent_merge` true, `max_section_chars` 6000, `max_total_chars` 24000 |
| `rag.rerank` | `enabled` false, `provider` `eif`, `model` empty, `pool` 20, `skip_identifiers` false, `strict` true, `max_chars` 0 |
| `rag.context` | `mode` `auto` (or `expand`, `budget`, `none`), `token_budget` 0 (off), `preserve_top_m` 3, `prompt_overhead_tokens` 16, `trace` false; `celf.alpha` 1.0, `celf.gamma` 0.15, `celf.crossref_lambda` 0.5, `celf.vector_similarity` true; `tree_search.enabled` false, `tree_search.max_sections` 5, `tree_search.hybrid_anchors` 3 |
| `rag.ingestion` | `semantic_headings` true, `chunk_size` 500, `chunk_overlap` 50 |

### A separate embedding server

Chat and embeddings can live on different OpenAI-compatible servers. Keep `openai_base_url` for chat and point the embeddings elsewhere:

```bash
gleann config set embedding_provider openai
gleann config set openai_base_url http://chat-host:8000/v1       # chat (llm_provider openai)
gleann config set embedding_base_url http://embed-host:9000/v1   # embeddings only
gleann config set embedding_api_key <key>                        # optional, sent to embed-host only
gleann config set embedding_max_chars 0       # the embedding server truncates by tokens itself
gleann config set embedding_batch_size 16
gleann config set embedding_concurrency 2
```

`gleann doctor` prints the embedding endpoint in use (the key is never printed). The same keys are in the TUI settings screen and `GET/PUT /api/settings`; unlike `index_dir` or `auth` they are not protected keys, in line with `openai_base_url`: the key is tied to its endpoint: both `POST /api/config` and `PUT /api/settings` drop the stored key when `embedding_base_url` (or `openai_base_url` while that is empty) changes without a new key in the same request, and a submitted `********` placeholder keeps the stored value. With `GLEANN_EMBEDDING_BASE_URL` set, the config `embedding_api_key` is sent to that URL (the environment replaces the URL, not the key); no other key, including `OPENAI_API_KEY`, is sent to a separate embedding server. `gleann config set` can reset the embedding keys (empty value, or `0` for the sizes).

## CLI Flags

CLI flags override both defaults and config file values.

### Embedding Options

```bash
--model <model>         # Embedding model (default: bge-m3)
--provider <provider>   # Embedding provider: ollama (default), openai, llamacpp, eif (-tags eif), gemini
--host <url>            # Ollama host URL
--ollama-api-key <key>  # Optional Ollama API key (auth proxy / hosted Ollama; env: OLLAMA_API_KEY)
--batch-size <n>        # Embedding batch size
--concurrency <n>       # Max concurrent embedding batches
```

### Search Options

```bash
--top-k <n>             # Number of results (default: 10)
--metric <metric>       # Distance metric: l2, cosine, ip
--json                  # Output as JSON
--rerank                # Enable two-stage reranking (on by default when rerank_enabled is saved)
--no-rerank             # Do not rerank, even when rerank_enabled is saved
--rerank-model <model>  # Reranker model (overrides rerank_model)
--rerank-provider <p>   # Reranker engine (overrides rerank_provider): auto, eif, ollama, llamacpp, jina, cohere, voyage
--rerank-chars <n>      # Cut each candidate to n characters for the reranker (0 = default, -1 = no cut)
--rerank-pool <n>       # Candidates sent to the reranker (default: 20 for the built-in reranker, max(4*top-k, 50) for a server)
--rerank-url <url>      # Rerank through a llama-server --reranking endpoint (/v1/rerank), e.g. http://127.0.0.1:8791
--no-hybrid             # Disable BM25 hybrid scoring (vector only)
--hybrid-alpha <float>  # Vector weight in hybrid scoring: 0.0 = BM25 only, 1.0 = vector only (default: 0.7)
                        # Lowered to at most 0.45 for identifiers and single words, and to 0.4 when a word
                        # of the query is in at most 3 passages and in no more than 1 % of them
--graph                 # Enrich results with AST and/or hierarchical document context
--kind <code|docs|all>  # Filter search results by content kind
--one-per-file          # Return at most one result per file
--filter '<f> <op> <v>' # Metadata filter, repeatable (also for `ask`). Operators: eq, ne, gt, gte, lt, lte,
                        # in, nin, contains, startswith, endswith, exists. The value is everything after the
                        # operator, verbatim, as a string ('version eq 1.10'); a number for gt/gte/lt/lte;
                        # a JSON array for in/nin; quote it to keep edge spaces ('title eq "a  b "').
                        # 'lang exists' keeps passages with the field, 'lang exists false' those without.
                        # A missing value, an empty --filter= or a bad operator exits 2.
--from <date>           # Only documents dated from this time on: 2026, 2026-11, 2026-11-03 or 2026-11-03T09:30
--to <date>             # Only documents dated up to this time; a year or a month includes all of it
--newest, --oldest      # (all four also for `ask`, which then does not let the model read the time out of the question)
                        # The documents that hold the words of the query, by their dates instead of the
                        # best first; without a query, the passages of the index by date. The date of a
                        # document is the one stated for it (a mail sent, an event, an invoice issued),
                        # else the one in its file name, else the one in the properties of the file (a PDF
                        # created, an Office file saved, a photo taken, a recording made), else when the
                        # file was last written. The words
                        # "latest" or "last month" in a query are not read: use these flags.
                        # An index built by v1.30.2 or older needs `gleann index rebuild <name>` first.
--explain               # Show why each result matched: most important segments
                        # (occlusion, 8 segments ≈ 70 ms/result) and BM25 term weights
--include-tests         # Include test files in search results
--ef-search <n>         # HNSW ef_search parameter
--expand                # HyDE query expansion (see below; also for `ask`)
--no-expand             # Do not expand, even when `expand` is saved
--expand-model <model>  # LLM for --expand (default: expand_model, else llm_model)
```

### Query expansion (HyDE)

Natural-language questions ("where are search results deduplicated?") share
few words with the code that answers them. With `--expand` the LLM first
writes a short hypothetical code snippet for the question, in the dominant
language of the index; gleann then embeds and BM25-matches the question
plus that snippet. Identifier-like queries (`LeannSearcher`, `parse_args`,
`func NewServer`) are searched as typed. Snippets are cached per query.

A question in another language than the index, for example a Turkish one about
English code, is translated instead (into Turkish for a Turkish index, else into
English), and the translation takes its place in the search and the reranker.
When the index knows the translation no better than the question, it is not used.
On code this took Turkish questions from MRR 0.12 to 0.43 with a 9B model, for
about 0.5 s per new question. The response of a search names the translation.

An index that holds both Turkish and English text, source code included, knows the
words of either question. There the question is searched as it is and once more in
the other language, and the results are ranked together: a Turkish question also
finds the English documents and the code, an English one also the Turkish
documents. The reranker still gets one pool of passages. gleann recognises such an
index by common words of each language in at least 3% of its passages.

`ask`, the chats, the OpenAI proxy, `gleann_ask` and A2A have a language model at
hand and translate such questions without `--expand`; the answer stays in the
language of the question. The model that answers translates, and the search does
not wait longer than 30 s for it. In pass-through mode this is one more short
request to the configured LLM server; a request that chooses another server with
`X-Gleann-Upstream` is searched untranslated. Pasted texts over 1,200 bytes are not
translated. `translate_questions: false` turns it off, for example on a machine
where the model is slow.

```bash
gleann search my-repo "how are results reranked" --expand
gleann ask my-repo "how does sync detect deleted files?" --expand --expand-model qwen3.5:9b
```

REST: `"expand": true` in `POST /api/indexes/{name}/search` and `.../ask`; MCP: `expand`
on `gleann_search`. Save `expand: true` / `expand_model` in the search
settings to turn it on by default.

Measured with `gleann bench` on 121 natural-language questions about the
gleann code base (hybrid retrieval with nomic-embed-text, top-10 chunks; the
LLM on a GPU):

| | R@1 | R@10 | MRR | added latency |
|---|---|---|---|---|
| hybrid | 0.34 | 0.71 | 0.49 | – |
| + expand, qwen3.5:9b | 0.49 | 0.81 | 0.63 | ~1.5–3 s |
| + expand + rerank (ms-marco-minilm-l6) | 0.47 | 0.81 | 0.61 | + ~0.4 s |
| + expand, llama3.2:3b | – | – | 0.52 | ~1 s |

The model matters: use a ~9B model for `expand_model` (the default chat
model, llama3.2:3b, gains little). On queries phrased like doc comments
("returns the …") expansion alone loses a little (MRR −0.05); with
`--rerank` no query set lost (391 tasks). Expansion costs one LLM call per
new query, so it suits `ask`, agents and "how/where" questions more than
interactive keyword lookups; on a CPU-only machine the LLM call usually
costs more than it is worth. Details: docs/retrieval-experiments.md.

### Reranking with a local cross-encoder

`--rerank` (or `rerank_enabled`) re-scores the top candidates with a
cross-encoder. Builds with the `eif` tag (the `gleann-full` and `gleann-eif`
releases) run the cross-encoder in process with bitllm.c, so no server is
needed:

```bash
gleann models download mmarco-mminilmv2-l12     # recommended: multilingual, ~0.4 s/query for 20 candidates on CPU
gleann models download bge-reranker-v2-m3       # most accurate, ~3 s/query on CPU (up to 13 s on long passages)
gleann models download ms-marco-minilm-l6       # English only, fastest
gleann search my-docs "query" --rerank          # uses rerank_model; mmarco when none is set
```

Measured on MTEB TurHistQuadRetrieval (Turkish) on an ARM CPU, hybrid
retrieval with multilingual-e5-small, 20 candidates: nDCG@10 0.436 → 0.493
with mmarco, MRR@10 0.57 → 0.72 (full report: the gleann-rag-test benchmark).
When most candidates are source code, the built-in engine blends the order of
the reranker with that of the first stage. On 1,500 questions about functions
in three code bases without comments this raised MRR from 0.36 to 0.40, where
ms-marco-minilm-l6 alone, the default for code up to v1.29.6, lowered it to
0.31. Identifier queries (`LeannSearcher`, `parse_args`, `func NewServer`)
are left in first-stage order, since passage rerankers demote exact symbol
hits. The published GGUF of ms-marco-MiniLM-L6 lacks the model's pooler
layer, which makes its scores nearly constant; `gleann models download`
adds it from the original checkpoint (~600 KB). See
docs/retrieval-experiments.md.

Pick the model and the engine in the settings (`gleann setup` → All Settings,
or System → Settings in the web UI); both list the recommended models first.

Ollama has no cross-encoder API, so `rerank_provider: ollama` returns an error
explaining this (earlier versions silently compared embeddings of the reranker
model, which scored worse than no reranking). A real cross-encoder server can
be used through llama.cpp, started in reranking mode (`rerank_provider:
llamacpp` with `rerank_url`, or `--rerank-url`; without a URL gleann uses
`http://localhost:8787`):

```bash
# bge-reranker-v2-m3 (GGUF). Add -ngl 99 for a GPU build; use -ngl 0 on CPU.
llama-server -m bge-reranker-v2-m3-f16.gguf --reranking --port 8791 \
  -np 1 -c 8192 -b 8192 -ub 8192 --host 127.0.0.1

gleann search my-docs "query" --top-k 10 --rerank --rerank-url http://127.0.0.1:8791
```

With `--rerank` gleann fetches `max(top-k * 4, 50)` candidates. The built-in
engine scores the best 20 of them, using the first 2000 characters of each
(500 when most candidates are source code, and for ms-marco-minilm-l6). A server reranker
scores all of them in full, cut only to what the server's context holds
(gleann asks the server for its context size and token counts and learns its
batch limit from a refusal, so a passage longer than a 512-token model's
context is shortened instead of failing the request). Change the count with `--rerank-pool <n>` (`rerank_pool` in REST
search) and the cut with `rerank_max_chars` / `--rerank-chars <n>` (`500` is
the faster, less accurate setting that versions up to v1.24.0 used). gleann then
returns the best `top-k`.

If a server refuses some candidates anyway, the others are still reranked, the
refused ones follow them in first-stage order, and gleann logs one line per
search with the count (`reranker warning: the reranker could not score 3 of 20
candidates ...`). REST and MCP searches carry the same text in their warnings.
The same happens when the reranker cannot run at all (a model file that is not
found, a server that is down): the results stay in first-stage order and the
warning is in the response of every such search. `gleann doctor` reports a
`rerank_model` the built-in engine cannot find.

Cut length against quality, built-in engine with mMiniLMv2 mMARCO, pool 20,
multilingual-e5-small hybrid first stage, first 300 questions of each set
(nDCG@10; hybrid without reranker: 0.957 / 0.980 / 0.523):

| characters | XQuAD-tr | XQuAD-en | TurHistQuad-tr |
|---|---|---|---|
| 500 (up to v1.24.0) | 0.935 | 0.952 | 0.483 |
| 1000 | 0.973 | 0.979 | 0.550 |
| 1500 | 0.976 | 0.982 | 0.565 |
| **2000 (default)** | 0.975 | 0.982 | 0.572 |
| no cut | 0.975 | 0.982 | 0.571 |

XQuAD passages are mostly shorter than 2000 characters, so there 2000 and no
cut are the same; TurHistQuad has longer ones. Latency: see
docs/retrieval-experiments.md.

Measured on a 25-PDF document corpus (109 questions, digital and scanned PDFs,
hybrid retrieval; answer found at rank N):

| | R@1 | R@5 | R@10 | rerank time / query |
|---|---|---|---|---|
| hybrid, no rerank | 45.9 | 65.1 | 73.4 | – |
| + bge-reranker-v2-m3 F16, RTX 4090 Laptop, 50 candidates | 65.1 | 86.2 | 89.0 | ~1.1 s |

On CPU (16 threads, idle machine) 20 candidates take about 5 s with F16 and
4.8 s with a Q8_0 quantisation (same quality; Q8_0 did not help on GPU). Cost
is roughly linear in the number of candidates (~0.25 s each), so on CPU use
`--rerank-pool 20` (about 5 s) or leave reranking off when latency matters.
Questions and gold answers were generated with an LLM, so treat the absolute
numbers as indicative.

On code (gleann's own Go source, 100 generated tasks per kind, file-level rank,
granite-30m embeddings) reranking is not a clear win: natural-language
descriptions R@1 68 -> 70, doc-comment queries 92 -> 100, but identifier-style
queries drop from 92 to 65, so prefer it for documents and for prose queries.

### Vector storage

HNSW indexes keep their vectors by default (`storage_mode: "store"`), so a search embeds only the query. `recompute` keeps just the graph and re-embeds the visited nodes on every search: the index is much smaller, a search is one to two orders of magnitude slower (about 6 s for 3k passages, about 10 s for 6k with a local Ollama). With the `flat` and `auto` [backends](#vector-backends) it re-embeds only about 50 passages, whatever the size of the index. DiskANN always stores vectors.

```bash
gleann index build docs --docs ./docs --storage recompute   # one build
gleann index storage                                        # table of all indexes: mode and size
gleann index storage docs --set store                       # convert in place (uses the embedding cache, rolls back on failure)
```

`storage_mode` in `~/.gleann/config.json` sets the default for new indexes (Settings → Vector storage in the TUI and the web UI). In the TUI Index Manager, `s` switches the highlighted index and `g` toggles the default; in the web UI the Indexes page shows each index's mode with a switch button (`POST /api/indexes/{name}/storage {"mode":"store"|"recompute"}`, runs as a background task).

### Chunk size and the embedding model

Some embedding models read 512 tokens or less (`multilingual-e5-*`, `bge-small/base/large`, `mxbai-embed-large`, `snowflake-arctic-embed`, `gte-small/base/large`; `all-minilm` 256). The default of 512 is in words, and a 512-word chunk can hold 700 to 1,300 tokens; vector search does not see the part beyond the limit. For these models gleann therefore limits document chunks to about 440 tokens (220 for `all-minilm`), heading and table header included. Code chunks are short already and do not change.

- A `--chunk-size` flag, or a `rag.ingestion.chunk_size` other than the default 500, is used as given.
- Models that read long texts (`bge-m3`, `embeddinggemma`, `nomic-embed-text`, OpenAI's) and models gleann does not know keep the default.
- The size is recorded in the index (`gleann index info <name>`), and `index sync` cuts changed files the same way. Indexes built by v1.29.1 or earlier stay as they are until they are rebuilt.

On 187 questions over 60 research papers with `multilingual-e5-small`, hybrid search found 34% of the evidence in the first 6,000 characters of results, against 30% with 512 words. Chunks are shorter, so the same `--top-k` returns about a quarter less text (45% of the evidence in the first ten results, against 47%): raise it to get as much as before.

### Build Options

```bash
--index-dir <dir>       # Index storage directory
--backend <backend>     # Vector backend: auto (default), hnsw, flat, diskann, faiss, faiss-hybrid
--chunk-size <n>        # Chunk size (default: 512): about words for documents, characters for code;
                        # without it, see "Chunk size and the embedding model"
--chunk-overlap <n>     # Overlap between chunks, in the same unit (default: 50)
--graph                 # Build AST code graph
--prune <fraction>      # HNSW: keep only this fraction (0-1) of the vectors in the index;
                        # searches re-embed the others (see Vector storage)
--storage <mode>        # Vector storage: store (default), recompute
--no-mmap               # Disable memory-mapped access
--progress <surface>    # Progress reporting surface: plain (default), json, none
--quiet                 # No status lines or progress (errors stay on stderr);
                        # an explicit --progress still reports progress.
                        # --dry-run estimates and decision-gate JSON are kept.

# DiskANN & Product Quantization (PQ) Options
--pq-dim <n>            # PQ sub-quantizers (default: dims/4)
--pq-centroids <k>      # Centroids per sub-vector (default: 256)
--search-l <n>          # Search list size for Vamana graph (default: 100)
--search-pq-rerank <n>  # PQ candidates reranked with exact distances (default: all search-l)
--diskann-r <n>         # Vamana max out-degree (default: 64)
--diskann-l <n>         # Vamana build search list size (default: 100)
--diskann-alpha <f>     # Vamana graph pruning parameter alpha (default: 1.2)
```

### Ask & Chat Options

```bash
--interactive           # Interactive multi-turn chat mode
--continue <id>         # Continue a previous conversation
--continue-last         # Continue the most recent conversation
--title <title>         # Set conversation title
--role <role>           # Use a named role (code, shell, explain, summarize, or custom)
--agent                 # Enable ReAct Agent mode (with access to the code graph and full documents)
--graph                 # Inject AST and structural document context into the LLM prompt
--format <fmt>          # Output format: json, markdown, raw
--raw                   # Output raw text (no formatting); auto-enabled when piped
--cite                  # After the answer, list the sources each sentence came from
                        # (embedding match of answer sentences to context passages,
                        # no prompt change; ~0.1 s). REST: {"cite": true} → "citations"
--quiet                 # Suppress status messages (for scripting)
--word-wrap <n>         # Wrap output at N columns (default: terminal width)
```

### Conversation Management

```bash
gleann chat --list                # List all saved conversations
gleann chat --show <id>           # Show a specific conversation
gleann chat --show-last           # Show the most recent conversation
gleann chat --delete <id>         # Delete a conversation (repeat --delete for more)
gleann chat --delete-older-than 30d  # Delete old conversations
```

## Vector Backends

Gleann supports these vector search backends, selectable via config (`backend` field) or `gleann setup`:

| Backend | Default | CGo Required | Description |
|---------|---------|-------------|-------------|
| `auto` | **Yes** (without FAISS) | No | `flat` up to 200,000 vectors, `hnsw` beyond. Chosen again whenever the vector file is written, so an index changes over as it grows. |
| `hnsw` | No | No | Pure-Go HNSW. Fast in-memory search at any size. The default up to v1.30.0; indexes built with it keep it. |
| `flat` | No | No | No graph: a search measures every vector on 4-bit codes and the best candidates exactly. Built in well under a second, finds practically all true neighbours, also with filters. Its search time grows with the index: 0.2 ms for 20,000 vectors, 2 ms for 180,000 on one core. |
| `diskann` | No | No | Pure-Go Vamana graph with PQ prefiltering. Disk-resident search designed to use less RAM than HNSW for large datasets (the ~2.7x figure is unmeasured). |
| `faiss` | In a build with FAISS | Yes | C FAISS via CGo. Adds the IVF_FLAT, IVF_PQ and IVF_SQ8 index types; its HNSW is about as fast as the pure-Go one. |
| `faiss-hybrid` | No | Build only | FAISS builds the index (requires CGo at build time), but search is pure Go. No CGo needed at query time. |

#### Which one to choose

- **`auto`** suits most indexes: those of a repository or a document folder are far below 200,000 passages.
- **`flat` or `auto` for `recompute` storage**: a search re-embeds about 50 passages, with `hnsw` thousands.
- **`hnsw`** for large indexes with many searches at the same time.

`flat` and `auto` use the distance metric, `vector_dtype` and storage settings of `hnsw_config`. An index with one of them cannot be opened by gleann v1.29.6 and older; set `"backend": "hnsw"` for indexes that an older gleann has to open.

#### When to choose DiskANN

Choose DiskANN (`--backend diskann`) for very large indexes where vectors should stay on disk rather than being kept in RAM. Note that this memory advantage has not been measured yet.

### DiskANN Configuration

DiskANN parameters can be tuned in the config file under `diskann_config`:

```json
{
  "backend": "diskann",
  "diskann_config": {
    "r": 64,
    "l": 100,
    "alpha": 1.2,
    "pq_dim": 0,
    "pq_centroids": 256,
    "search_l": 0,
    "search_pq_rerank": 0,
    "distance_metric": "l2"
  }
}
```

| Parameter | Default | Description |
|-----------|---------|-------------|
| `r` | `64` | Max out-degree of the Vamana graph |
| `l` | `100` | Candidate list size during build |
| `alpha` | `1.2` | Pruning parameter (>1.0 = denser graph, higher recall) |
| `pq_dim` | `0` (auto) | Number of PQ sub-quantizers for prefiltering (`0` = auto, `dims/4`) |
| `pq_centroids` | `256` | Centroids per sub-quantizer (≤256) |
| `search_l` | `0` (auto) | Candidate list size during search (`0` = auto: 100 up to 25K vectors, then 100 × sqrt(N / 25,000), capped at 512; a positive value is used as given) |
| `search_pq_rerank` | `0` (all) | Number of PQ candidates to rerank with full vectors (`0` = all `search_l` candidates) |
| `distance_metric` | `l2` | Distance metric: `l2` or `cosine` |
| `use_mmap` | `true` | Memory-map raw vectors. Deprecated: use the top-level `use_mmap` key instead |

### HNSW Configuration

HNSW parameters can be tuned in the config file under `hnsw_config`:

```json
{
  "backend": "hnsw",
  "hnsw_config": {
    "m": 32,
    "ef_construction": 200,
    "ef_search": 128,
    "vector_dtype": "f32"
  }
}
```

| Parameter | Default | Description |
|-----------|---------|-------------|
| `m` | `32` | Max connections per node at non-zero levels |
| `ef_construction` | `200` | Candidate list size during construction |
| `ef_search` | `128` | Candidate list size during search |
| `vector_dtype` | `f32` | Storage format of stored vectors: `f32` (float32, default) or `f16` (IEEE 754 half-precision float16). Halves index file size and resident memory with on-the-fly distance computation. Override with `GLEANN_HNSW_DTYPE` |

Further keys: `max_level` (`0` = auto), `distance_metric` (`l2`, `cosine`, `ip`; CLI `--metric`), `use_heuristic` (`true`), and `prune_embeddings` / `prune_keep_fraction` (CLI `--prune`; `storage_mode` wins over them).

### FAISS Configuration

`faiss_config` is read by the `faiss` backend:

| Parameter | Default | Description |
|-----------|---------|-------------|
| `index_type` | `hnsw` | `hnsw`, `hnsw_pq`, `hnsw_sq8`, `ivf_flat`, `ivf_pq` or `ivf_sq8` |
| `pq_sub_dim` | `0` (16) | PQ sub-vector size for the `_pq` types |
| `nlist` | `0` (square root of the vector count) | IVF partitions |
| `nprobe` | `0` (at most 10) | IVF partitions searched per query |

## Recommended Models

### Embeddings

| Model | Dimensions | Quality | Speed |
|-------|-----------|---------|-------|
| `bge-m3` | 1024 | Excellent | Fast |
| `nomic-embed-text` | 768 | Good | Very fast |
| `mxbai-embed-large` | 1024 | Excellent | Moderate |
| `embeddinggemma-2` (catalogue, `eif` only) | 768 | Excellent | Slow on CPU |

#### EmbeddingGemma 300m and engine consistency

`embeddinggemma-300m` runs on every provider (`eif`, `llamacpp`, `ollama`, `openai`), and since this release its `eif` vectors match llama.cpp's (cosine above 0.999 per text), including the Dense layers the GGUF carries after pooling. An index built by one engine can therefore be queried by another, and gleann does not warn about it. The index meta records the building engine (`embedding_engine`) and, for `eif` with this model, a numerics revision (`embedding_engine_rev`, `gemma-dense=1`).

Indexes built with `eif` by gleann v1.24.0 or older hold vectors without the Dense layers. They record no engine, as do indexes of any engine built before the field existed, so gleann cannot tell them apart: loading such an EmbeddingGemma-300m index under `eif`, or syncing new passages into it, logs a warning that says "if it was built with eif by v1.24.0 or older". If that is your case run `gleann index repair <name>` (re-embeds the stored passages with the current engine, no `--docs` needed, and records the engine) or `gleann index rebuild <name> --docs <dir>`; otherwise the repair is harmless and stops the warning. A sync that adds passages with an engine of another family than the one recorded (for example `eif` into an index built by llama.cpp) also warns, because engines agree on the verified models but not necessarily on every model.

#### EmbeddingGemma 2 (opt-in, `eif` provider only)

`gleann models download embeddinggemma-2` fetches the Q8_0 GGUF (310 MB, 768 dimensions, multilingual, code, 8k context). Use it with `"embedding_provider": "eif"` and `"embedding_model": "embeddinggemma-2"` in a build with `-tags eif` (the `gleann-full` and `gleann-eif` builds). The `llamacpp` provider refuses it with a clear error, because the bundled llama-server cannot load the gemma-embedding2 architecture, and the built-in engine reads only F32 and Q8_0 weights (not F16, BF16 or the K-quants). It is never a default.

Speed is the trade-off. On a CPU it embeds about 4 texts/s on one thread and about 18 texts/s with 12 workers, 15 to 40 times slower than multilingual-e5-small, and a 20,000-character passage takes about 27 s. On a 30-query Turkish and English set its MRR@10 is 0.944 (0.912 without prompts), about the same as multilingual-e5-small (0.957), so choose it for quality on long or code-heavy text, not for speed.

gleann adds the prompts the model was trained with, detected from a model id or file name containing `embeddinggemma` (any case): passages get `title: none | text: ` and queries `task: search result | query: `. They are used on every path (build, sync, watch sync, search, ask, REST, MCP), recorded in the index metadata like the E5 prefixes, and part of the embedded text, so the embedding cache never serves a vector computed without them. `build_prompt_template` and `query_prompt_template` override them (see [Prompt prefixes](#prompt-prefixes-build_prompt_template-and-query_prompt_template)). An index built with this model by an earlier gleann has no recorded prefixes and keeps working unprefixed (searches and syncs use what the index recorded); rebuild it (`gleann index rebuild <name>`, or delete and rebuild) to get the prefixes.

### Prompt prefixes (`build_prompt_template` and `query_prompt_template`)

Some embedding models are trained with a prefix or an instruction in front of the text. gleann adds the prefixes of the E5 family (`passage: ` and `query: `) and of EmbeddingGemma by itself, as well as the query instruction of Qwen3-Embedding and bilge-embedding, detected from the model name. For any other model, for example an instruction-trained one served over the `openai` provider, set them in `config.json`, `gleann config set` or the settings screens (group Embedding):

- The value is a plain prefix: the embedded text is `prefix + text`. There is no `{text}` placeholder.
- Setting either key replaces the automatic prefixes of both sides. An empty side then means no prefix on that side, so `query_prompt_template` alone leaves passages plain, which is what instruction models such as harrier-oss-v1 want. With neither key set the automatic prefixes apply. There is no way to switch the automatic prefixes of such a model off by configuration.
- The prefixes are read when an index is **built** and recorded in the index metadata (`passage_prefix`, `query_prefix`). Searches, `ask`, syncs and watch updates of that index use the recorded prefixes and ignore the keys, so one config can serve indexes built with different models and an incremental sync never changes them. Any rebuild applies the current keys, including `gleann index rebuild` and the automatic full rebuild a sync falls back to when it cannot update in place; to apply new prefixes rebuild the index (`gleann index rebuild <name>`). A build whose templates replace the automatic prompts of a model logs a one-line note. Indexes built before the keys worked record none and stay unprefixed.
- The prefix is part of the embedded text, so the embedding cache never serves a vector computed with another prefix.
- The settings screens show a prefix with surrounding spaces, line breaks or control characters in double quotes, as a Go string, and read a value wrapped in double quotes the same way (`"passage: "`, `"Instruct: ...\nQuery: "`), so confirming a field without a change keeps the prefix. `gleann config set` keeps its argument as typed (`gleann config set query_prompt_template "query: "` stores `query: ` with the space); an argument wrapped in double quotes is read as a Go string. In `config.json` the string holds the prefix as is.

```json
{
  "embedding_provider": "openai",
  "embedding_base_url": "http://localhost:8080/v1",
  "embedding_model": "harrier-oss-v1-0.6b",
  "query_prompt_template": "Instruct: Given a question, retrieve the passage that answers it\nQuery: "
}
```

```bash
gleann config set query_prompt_template '"Instruct: Given a question, retrieve the passage that answers it\nQuery: "'
```

On a Turkish question answering set (TurHistQuad) harrier-oss-v1-0.6b reached a hybrid nDCG@10 of 0.508 with its instruction against 0.397 without, and Qwen3-Embedding-0.6B a code Recall@10 of 54.4 against 44.4.

### LLM (for ask/chat)

| Model | VRAM | Quality | Notes |
|-------|------|---------|-------|
| `llama3.2:3b` | ~3GB | Good | Built-in default; small and fast |
| `nemotron-3-nano:4b` | 4GB | Good | Fast |
| `phi-4:14b` | 10GB | Excellent | Best balance |
| `qwen2.5:32b` | 20GB+ | Outstanding | If you have the VRAM |

## Server Mode Settings

When running `gleann serve`, the following features are configurable via environment variables:

### Rate Limiting

Per-IP token-bucket rate limiter. Requests exceeding the limit receive `429 Too Many Requests`.

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_RATE_LIMIT` | `60` | Sustained rate (requests/second per IP). Config key: `rate_limit` |
| `GLEANN_RATE_BURST` | `120` | Burst capacity per IP. Config key: `rate_burst` |
| `GLEANN_TRUSTED_PROXIES` | — | Reverse proxies whose `X-Forwarded-For` is believed (addresses or networks, comma separated). See [Rate Limiting](api.md#rate-limiting) |

The `/health` and `/metrics` endpoints and clients on the same machine (loopback) are exempt from rate limiting.

### Request Timeouts

Each request gets a context deadline based on its endpoint. Timed-out requests return `504 Gateway Timeout`. SSE streams bypass timeouts.

| Variable | Default | Applies to |
|----------|---------|-----------|
| `GLEANN_TIMEOUT_ASK_S` | `300` (5 min) | `/ask`, `/v1/chat/completions`, `/a2a/v1/message:send` |
| `GLEANN_TIMEOUT_SEARCH_S` | `30` | `/search` |
| `GLEANN_TIMEOUT_BUILD_S` | `600` (10 min) | `/build`, `/upload`, `/index-path`, `/update`, `/mcp`. An upload gets three plugin start timeouts (`plugin_start_timeout`) on top, for the wait for its document reader to start |
| `GLEANN_TIMEOUT_DEFAULT_S` | `60` | All other endpoints |

### Background Maintenance & Tasks

A background scheduler periodically promotes medium-term memory blocks to long-term, prunes expired entries, and cleans up completed/failed background tasks.

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_MAINTENANCE_ENABLED` | `true` | Set to `false` or `0` to disable maintenance |
| `GLEANN_MAINTENANCE_INTERVAL_H` | `24` | Hours between maintenance runs |
| `GLEANN_TASK_EVICTION_AGE_H` | `24` | Hours before finished background tasks are evicted from memory history |

Maintenance is controlled by these environment variables only — there are no `maintenance_enabled` / `maintenance_interval_h` config keys. Task eviction also reads the `task_eviction_age_hours` config key (0 or absent = default); the environment variable wins over it.

### Sleep-Time Compute (Letta-inspired)

When enabled, a background "sleep-time" agent periodically reflects on recent conversations, extracts key facts, and stores them as long-term memory blocks — without blocking the interactive flow.

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_SLEEPTIME_ENABLED` | `false` | Set to `true` or `1` to enable |
| `GLEANN_SLEEPTIME_INTERVAL` | `30m` | Go duration between reflection cycles |
| `GLEANN_SLEEPTIME_MAX_CONVS` | `5` | Max conversations per cycle (oldest unprocessed first) |

The engine uses the server's configured LLM (model/provider) to summarize conversations and extract memories tagged with `sleep_time` source. The conversation cursor persists across restarts in `memory_meta`, and changes can be previewed or reverted using `gleann memory reflect [--dry-run] [--revert <run-id>]`.

### Memory Block Limits & Scoping

Blocks can have a per-block character limit (`char_limit`) and a scope for isolation.

| Variable | Default | Description |
|----------|---------|-------------|
| `GLEANN_BLOCK_CHAR_LIMIT` | `0` (unlimited) | Default char limit applied to new blocks |
| `GLEANN_MEMORY_MAX_TOKENS` | `4000` | Cap on the memory injected into prompts and compiled context windows, in estimated tokens. `0` disables the cap |
| `GLEANN_MEMORY_SEARCH_FLOOR` | on | Retrieval floor of memory search (`gleann memory search`, REST `/api/blocks/search`, MCP `memory_search`, `Manager.Search`/`SearchScoped`). On, a block matches only if it contains the query verbatim or at least `min(2, ceil(0.35 * n))` of the `n` topic words of the query (a one-word query needs that word), and hits scoring below 25% of the best non-phrase hit are dropped, so unrelated queries return nothing instead of loose one-word matches. `off`, `0` or `false` restores the old any-word matching |
| `GLEANN_MEMORY_NEAR_DEDUP` | on | Near-duplicate merging when a memory is written (`Remember`, REST `POST /api/blocks`, MCP `memory_remember`). On, a new block whose words overlap an existing block of the same scope and tier (token Jaccard 1.0 up to 3 distinct words, 0.8 up to 6, 0.7 above; never across differing negations or numbers) reinforces that block (`Confirms`+1) and the existing block is returned. Memories that are the same up to case, whitespace and surrounding punctuation are always merged. `off`, `0` or `false` disables only the similarity step |

**Injection budget:** the manager setting `MaxContextTokens` (default `4000`, overridable with `GLEANN_MEMORY_MAX_TOKENS`) caps the `<memory_context>` window. Tokens are estimated with the same ~4 chars/token heuristic as search results. Over budget, whole blocks are dropped, never truncated: short-term blocks first, then medium-term, then long-term; within a tier the older block goes first, and at equal recency the less-accessed one. Conversation summaries (the last five) are kept as fixed overhead, so they are counted but not dropped. The outcome is reported per block (`injected`/`dropped` with token estimates) in `gleann memory context --json`, REST `GET /api/blocks/context`, MCP `memory_context` with `verbose`, and `gleann memory context --verbose` (a one-line summary on stderr). Nothing is written to the log, so the TUI screen stays intact.

**Scopes:** Blocks can be isolated to a specific context (e.g. conversation ID) by setting the `scope` field. When querying with `?scope=xxx`, only global blocks (scope="") and blocks matching the requested scope are returned. This enables conversation-level memory isolation similar to Letta's conversation model.

### Retry Logic

LLM and embedding API calls automatically retry on transient errors (503, 502, 429, connection refused, timeouts). Default: 3 attempts with exponential backoff (about 1 s, then 2 s). Non-retryable errors (400, 401, 404) fail immediately.

### A2A Protocol

Config file settings for the Agent-to-Agent protocol. These can also be set via environment variables.

| Config Key | Env Var | Default | Description |
|-----------|---------|---------|-------------|
| `a2a_enabled` | `GLEANN_A2A_ENABLED` | `true` | Enable A2A endpoints |
| `a2a_base_url` | `GLEANN_A2A_BASE_URL` | derived from the server address | Base URL advertised in the Agent Card; gleann appends `/a2a/v1`. Precedence: `GLEANN_A2A_BASE_URL` > this key > derived from the bound address. Restart `gleann serve` after a change. Also in the settings screen (Services) |

See [A2A Protocol](a2a.md) for full documentation.

### Multimodal Processing

| Config Key | Env Var | Default | Description |
|-----------|---------|---------|-------------|
| `multimodal_model` | `GLEANN_MULTIMODAL_MODEL` | — | Ollama model for media processing. The `--multimodal-model` flag wins, then this key, then the variable (used only when the key is empty). Builds and syncs do not pick a model by themselves; `gleann multimodal` does |

See [Multimodal Processing](multimodal.md) for supported models and media types.

### Index Governance & MCP Scoping

| Env Var | Default | Description |
|---------|---------|-------------|
| `GLEANN_TAGS` | — | Comma-separated list of tags to expose over MCP. When set, only indexes possessing one of these tags are accessible by AI agents; memory and conversations of the other indexes are hidden too. |
| `GLEANN_AUTO_INDEX_DIRS` | — | Comma-separated pairs `name:dir` to automatically watch and index in the background. |

