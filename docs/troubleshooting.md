# Troubleshooting

Common issues and their solutions. Run `gleann doctor` for automated diagnostics.

## Ollama Connection Issues

### "Cannot connect to Ollama"

**Symptoms:** Embedding or ask commands fail with connection errors.

**Quick fix:**
```bash
# Check if Ollama is running
curl http://localhost:11434/api/tags

# Start Ollama
ollama serve

# Or via Docker
docker run -d -p 11434:11434 ollama/ollama
```

**If Ollama is on a different host:**
```bash
# Set in config
gleann config edit
# Change "ollama_host" to "http://your-server:11434"

# Or via environment variable
export OLLAMA_HOST=http://your-server:11434
```

**If the remote Ollama requires authentication (HTTP 401/403):**
```bash
gleann config set ollama_api_key <key>   # or: export OLLAMA_API_KEY=<key>
gleann doctor                            # shows "API key configured" / "no API key"
```

### "Model not found"

**Symptoms:** `Error: model "bge-m3" not found`

**Fix:** Pull the required models:
```bash
# Embedding model (required)
ollama pull bge-m3

# Chat/ask model
ollama pull nemotron-3-nano:4b
# or any other Ollama model

# List available models
ollama list
```

## Performance Issues

### "First embedding is very slow"

**Why:** The first embedding call triggers model loading into GPU/RAM. This is normal — subsequent calls are much faster.

| Model | First call | Subsequent calls |
|-------|-----------|-----------------|
| bge-m3 | 5-15s | ~100ms per batch |
| nomic-embed | 3-10s | ~80ms per batch |

**Tips:**
- Ollama already gets batches of 256 texts, 2 at a time. With little VRAM lower them: `--batch-size 64 --concurrency 1`
- With plenty of VRAM raise `--concurrency`

### "GPU not detected / Running on CPU"

**Check GPU status:**
```bash
# NVIDIA
nvidia-smi

# Check Ollama GPU usage
curl http://localhost:11434/api/tags | python3 -m json.tool
```

**Ollama GPU troubleshooting:**
- Ensure NVIDIA drivers are installed: `nvidia-smi` should show your GPU
- Ollama auto-detects NVIDIA GPUs — no config needed
- For AMD GPUs, install ROCm: see [Ollama GPU docs](https://github.com/ollama/ollama/blob/main/docs/gpu.md)
- Apple Silicon (M1/M2/M3): Ollama uses Metal automatically

### "Index build takes too long"

For large codebases (>10,000 files):

```bash
# Use .gleannignore to exclude irrelevant files
echo "vendor/" >> .gleannignore
echo "node_modules/" >> .gleannignore
echo "*.min.js" >> .gleannignore
echo ".git/" >> .gleannignore

# Rebuild index to apply new ignore rules
gleann index rebuild my-code --docs ./src
```

Hidden files, `node_modules`, `vendor`, build directories, minified files, dependency locks (`package-lock.json`, `go.sum`, ...), key files (`*.pem`, `*.key`, `id_rsa`, ...) and temporary files (`~$report.docx` of an open Office document, `notes.txt~`, `desktop.ini`) are left out without an entry. A line that starts with `!`, such as `!go.sum`, takes such a file back in.

## Search Quality Issues

### "Search results are not relevant"

1. **Enable reranking** for better precision:
   ```bash
   gleann search my-docs "query" --rerank
   ```

2. **Tune hybrid search weighting** (vector + keyword balance):
   ```bash
   gleann search my-docs "query" --hybrid-alpha 0.5
   ```

3. **Increase result count** and review:
   ```bash
   gleann search my-docs "query" --top-k 20
   ```

4. **Rebuild with smaller chunks** for more precise matching:
   ```bash
   gleann index rebuild my-docs --docs ./docs --chunk-size 256 --chunk-overlap 25
   ```

### "Search results are lexical only" (embedding server down)

When the embedding server (`embedding_base_url`, Ollama, ...) is down, a search
falls back to BM25 only. A refused connection, an unreachable host or a name
that does not resolve fails at once (on Windows the refusal can take a second
or two), a server that does not answer is cut off after 10 seconds (the first
query of a process only falls back: the model may still be loading; raise the
limit with `embedding_query_timeout` or `GLEANN_EMBEDDING_QUERY_TIMEOUT` for a
big model or a slow server), and an error
status gets one quick retry. In a long-running process (`gleann serve`, MCP,
the TUI) the embedder is then skipped for 20 seconds and one query probes it
again; the log has one `Embedder error (...); using pure BM25 retrieval` line
per cool-down, and the REST and MCP responses carry the `warnings` entry
`results are lexical (BM25) only`. A single `gleann search` run starts with a
fresh breaker, so each run pays the fast failure once and prints
`note: results are lexical ...` on stderr. Start the embedding server and the
next probe restores hybrid search. Index builds are different: they keep their
retries and fail with a clear error when the server is down.

### "Search returns the wrong text, or far fewer results than it should"

Indexes that were updated in place by gleann **before v1.8.6** (`gleann index
sync`, the watcher, `POST /api/indexes/{name}/update`, deleting a memory entity)
may be damaged. Removing a changed, deleted or renamed file's passages left
permanent gaps in the passage IDs, while the vector index addresses a vector by
its position. Vectors ended up attached to the wrong passages, so a search could
return the wrong text or far fewer hits than a freshly built index, without any
error. Newer versions never edit vectors in place that way (they rebuild the
index from the remaining passages), but an index that is already damaged stays
that way until it is repaired.

Since v1.8.6 a search against such an index tells you: gleann logs a warning
that names the index and the fix, the search API returns it in a `warnings`
field, and the MCP search tool prints it above the results.

1. **Check** every index (nothing is changed):
   ```bash
   gleann doctor                      # lists damaged indexes under "Indexes"
   gleann index repair --all --check  # exits with status 1 if any needs repair
   ```
2. **Repair** them. The vector index is rebuilt from the passages the index
   already stores, so the source files are not needed:
   ```bash
   gleann index repair my-docs        # one index
   gleann index repair --all          # every index
   ```
   Embeddings come from the embedding cache where the texts are unchanged, so a
   repair is usually fast (it reports the cache hit rate). With a cold cache every
   passage is embedded again, which takes as long as the original embedding pass.
3. If the **passage store itself is missing or unreadable**, the index cannot be
   repaired from itself: rebuild it from its sources with
   `gleann index rebuild <name> --docs <dir>`.

Limits of the check: it finds gaps in the passage IDs, a stale passage count and
a vector file that is missing or cannot be read at all - wrong permissions, or
something that is not a file (a leftover directory in its place) is reported the
same way, because the searcher cannot open it either. A damaged vector file that
opens but whose passage IDs happen to be contiguous cannot be told apart from a
healthy one. If you suspect one, rebuild it regardless of what the check says:

```bash
gleann index repair my-docs --force
```

### "AST graph queries return no results"

- Ensure the index was built with `--graph`:
  ```bash
  gleann index build my-code --docs ./src --graph
  ```
- Every build has the code graph. Without tree-sitter only Go files get call
  edges; Python, TypeScript, Rust and the other languages contribute their
  declarations only. For their calls use a build with tree-sitter:
  ```bash
  task full   # CGo build with tree-sitter support
  ```

### "index X has no code graph yet"

Every build (pure Go included) serves the code graph of an index from its
SQLite database. The graph is missing when the index was built without `--graph`
(build it with `gleann index build X --docs <dir> --graph`). An index built by
gleann v1.9 or earlier uses the old store format: every command except
`gleann index migrate` stops with `index X uses the old store format; run:
gleann index migrate X`. Migrating rebuilds the code graph when the old index
had one (`X_graph`). The REST API answers 404 for an index without a graph and
409 for `POST /api/graph/X/index` on an old-format index. The old `X_graph`
directory is not read; `gleann index migrate X --cleanup` or
`gleann index remove X` deletes it.

## Plugin Issues

### "PDF files not indexed"

Gleann reads the text of PDF, DOCX, XLSX, PPTX, CSV and HTML files by itself. Scanned
PDFs, images and older Office formats need the docs plugin, which also keeps tables and
structure better:

```bash
gleann plugin install gleann-plugin-docs
# or: gleann tui → Plugins
# See: docs/plugin-install-guide.md
```

### "Plugin fails to start"

```bash
# Check plugin health
curl http://localhost:<port>/health

# Registered plugins and their live status
gleann plugin list

# Output of the plugin process
cat ~/.gleann/logs/<plugin-name>.log
```

After a failed start gleann waits 60 seconds before it starts the plugin again. A plugin
that needs longer than 30 seconds to become ready needs a higher `plugin_start_timeout`
(see [configuration](configuration.md)).

### "file(s) skipped because their content cannot be converted"

`gleann index sync` leaves out a document or recording that no reader can convert: a
damaged file, or a recording without speech. The warning above that line gives the reason
for each file. Everything else is indexed, what the index already held for the file stays,
and every sync tries it again. Repair or remove the file, or add it to `.gleannignore`.

## Configuration Issues

### "Config changes not taking effect"

**Precedence** (highest to lowest):
1. CLI flags (`--model`, `--host`, etc.)
2. Environment variables (`OLLAMA_HOST`, etc.)
3. Config file (`~/.gleann/config.json`)
4. Built-in defaults

```bash
# Verify current config
gleann config show

# Validate config file
gleann config validate

# Check effective settings
gleann doctor
```

### "Reset to default config"

```bash
# Remove config and reconfigure
rm ~/.gleann/config.json
gleann setup --bootstrap
```

## Docker Issues

### "Ollama not reachable from container"

In Docker, use the service name instead of `localhost`:

```yaml
# docker-compose.yml
environment:
  OLLAMA_HOST: http://ollama:11434  # NOT localhost
```

### "Out of memory in container"

Add resource limits to `docker-compose.yml`:

```yaml
services:
  gleann:
    deploy:
      resources:
        limits:
          memory: 2G
```

## Getting More Help

```bash
# Automated diagnostics
gleann doctor

# Show version
gleann version

# Check system status
gleann setup --check
```

If the issue persists, please [open an issue](https://github.com/tevfik/gleann/issues) with the output of `gleann doctor`.

## Rate Limiting (429 Errors)

### "429 Too Many Requests"

**Symptoms:** API calls return HTTP 429 with a `Retry-After` header.

**Why:** The server applies per-IP token-bucket rate limiting (default: 60 req/s sustained, 120 burst). Clients on the same machine (loopback) are not limited.

**Fixes:**
```bash
# Increase the rate limit
export GLEANN_RATE_LIMIT=200
export GLEANN_RATE_BURST=400
gleann serve

# Or save rate_limit / rate_burst with `gleann config set`.
# Or in docker-compose.yml:
environment:
  GLEANN_RATE_LIMIT: "200"
  GLEANN_RATE_BURST: "400"
```

The `/health` and `/metrics` endpoints bypass rate limiting and can always be reached.

## Request Timeouts (504 Errors)

### "504 Gateway Timeout"

**Symptoms:** Long-running `/ask` or `/build` requests return 504.

**Why:** Each endpoint has a context deadline to prevent hung requests.

| Endpoint | Default | Env var |
|----------|---------|---------|
| `/ask`, `/v1/chat/completions`, `/a2a/v1/message:send` | 5 min | `GLEANN_TIMEOUT_ASK_S` |
| `/search` | 30 sec | `GLEANN_TIMEOUT_SEARCH_S` |
| `/build`, `/upload`, `/index-path`, `/update`, `/mcp` | 10 min | `GLEANN_TIMEOUT_BUILD_S` |
| All others | 60 sec | `GLEANN_TIMEOUT_DEFAULT_S` |

**Fixes:**
```bash
# Increase ask timeout to 15 minutes
export GLEANN_TIMEOUT_ASK_S=900
gleann serve
```

SSE streaming endpoints (`?stream=true`) bypass the timeout middleware — they use client disconnect detection instead.

## LLM Connection Failures & Retry

### "Intermittent 503 / connection refused from Ollama"

**Symptoms:** LLM or embedding calls fail sporadically, especially under load.

**Why:** GPU memory pressure or Ollama restarts can cause transient 503/502 errors.

**How gleann handles it:** All LLM and embedding calls use automatic exponential-backoff retry:
- 3 attempts with delays of about 1s and 2s (LLM calls and the embedding batches of a build)
- One quick retry for the embedding of a search query
- Non-retryable errors (400, 401, 404) fail immediately

If you see persistent failures, check Ollama's health:
```bash
curl http://localhost:11434/api/tags
ollama ps  # check running models
```
