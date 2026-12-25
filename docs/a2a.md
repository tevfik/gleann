# A2A Protocol (Agent-to-Agent)

> **Status: experimental.** Tasks are single-turn (one message in, one result out) and there is no streaming. Multi-turn tasks (`input-required` and resume) are specified in [RFC 007](plans/007-a2a-multi-turn.md) and not implemented yet. The endpoints may change between minor versions.

Gleann implements [Google's A2A protocol](https://google.github.io/A2A/) for agent discovery and inter-agent communication. This allows other AI agents, orchestrators, and tools to discover gleann's capabilities and send it tasks via a standard HTTP+JSON interface.

## Overview

When `gleann serve` starts, three A2A endpoints become available:

| Endpoint | Description |
|----------|-------------|
| `GET /.well-known/agent-card.json` | Agent Card — describes gleann's skills and capabilities |
| `POST /a2a/v1/message:send` | Send a task to gleann (auto-routed to the best skill) |
| `GET /a2a/v1/tasks/{id}` | Check task status and retrieve results |

## Authentication and scopes

A2A endpoints use the same bearer tokens as the REST API (see [api.md](api.md#authentication)):
send `Authorization: Bearer <token>` on every `message:send` call (the agent card advertises
the `gleannBearer` scheme).

- A **query** token can use the read-only skills: semantic search, RAG ask, code graph
  analysis, communities, repo map and risk, memory recall/search, and multimodal analysis of *attached* files.
- An **admin** token is additionally required to **store memory blocks**
  (`memory-management` messages that start with `remember`, `hatırla`, `store` or `save`,
  such as `remember: <fact>` or `please remember that <fact>`) and to
  **analyze a server-local file path** with `multimodal-analyze` (the query is then a path
  on the server, held to `allowed_roots`) and to **choose the model** with `llm_model` or `llm_provider`
  (a value other than the configured one).

With a query token these privileged operations fail the task (`TASK_STATE_FAILED`) with a
message naming the admin scope; nothing is written and no local file is read. When the
server runs with `auth: off` (loopback only), all skills are available.

## Agent Card

The Agent Card at `/.well-known/agent-card.json` advertises eight built-in skills:

| Skill | Chosen by | Description |
|-------|-----------|-------------|
| `semantic-search` | keywords | Semantic search across indexed documents |
| `ask-rag` | keywords, fallback | RAG-based Q&A with source citations |
| `code-analysis` | keywords | AST graph queries (format-2 code graph, every build) |
| `memory-management` | keywords | Store and recall long-term memory blocks |
| `code-communities` | `metadata.skill` | Communities of the code graph |
| `repo-map` | `metadata.skill` | Compact map of the most important symbols |
| `risk-analysis` | `metadata.skill` | Change risk of symbols |
| `multimodal-analyze` | `metadata.skill` | Description of attached images, PDFs, audio and video (at most 8 files; message text next to them is not used) |

## Sending Messages

The examples use the default address of `gleann serve`, `127.0.0.1:8081`; change it if you serve elsewhere.

```bash
# Ask gleann a question (auto-routed to ask-rag skill)
curl -X POST http://127.0.0.1:8081/a2a/v1/message:send \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $GLEANN_API_TOKEN" \
  -d '{
    "message": {
      "role": "user",
      "parts": [{"text": "How does the authentication system work?"}]
    }
  }'

# Explicitly target a specific skill
curl -X POST http://127.0.0.1:8081/a2a/v1/message:send \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $GLEANN_API_TOKEN" \
  -d '{
    "message": {
      "role": "user",
      "parts": [{"text": "validateToken"}]
    },
    "metadata": {"skill": "code-analysis", "index": "my-code"}
  }'

# Store a memory (requires an admin token; a query token may only recall/search)
curl -X POST http://127.0.0.1:8081/a2a/v1/message:send \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $GLEANN_API_TOKEN" \
  -d '{
    "message": {
      "role": "user",
      "parts": [{"text": "remember: the deploy key is stored in vault"}]
    }
  }'
```

The optional top-level `metadata` object, next to `message`, takes `skill`, the index as `index`, `target` or
`project` (the `X-Gleann-Target` and `X-Gleann-Index` headers work too, and pin the request: a body that names another
index is refused), `symbol`, `llm_model` and `llm_provider`. Without an index,
`semantic-search` and
`ask-rag` search every accessible index together, and `code-analysis` uses the first accessible one.
A part is `{"text": "..."}` or `{"file": {"name", "mimeType", "bytes"}}` with base64 `bytes`.

The answer is `{"task": {...}}`; the text of the result is in `task.artifacts[0].parts[0].text`.
The stored task keeps the text of a message, not the bytes of attached files, and old tasks are dropped when the store is
full.

## Skill Routing

Messages are automatically routed to a skill by priority-ordered keyword matching. The first skill with a keyword
in the text wins. A keyword matches as a whole word (or with a plural `s`), in upper or lower case:

1. **code-analysis** — callers, callees, impact, dependency, graph, bağımlılık, who calls, call graph, depends on, references, symbol
2. **memory-management** — remember, forget, recall, hatırla, unut, bellek, store this, note this, save this, block
3. **semantic-search** — search, find, ara, bul, look for, grep, locate, where is, similar to
4. **ask-rag** — ask, explain, how, why, what, describe, sor, anlat, nasıl, neden, tell me, summarize, özetle

Without any keyword, words that begin like one decide, and `ask-rag` is the fallback. A `forget` message only searches
the memory: nothing is deleted over A2A.

You can bypass auto-routing by setting `metadata.skill` in the request (not inside `message`).

## Configuration

| Setting | Config Key | Env Var | Default |
|---------|-----------|---------|---------|
| Enable/disable A2A | `a2a_enabled` | `GLEANN_A2A_ENABLED` | `true` |
| Agent Card base URL | `a2a_base_url` | `GLEANN_A2A_BASE_URL` | derived from the server address |

```json
// ~/.gleann/config.json
{
  "a2a_enabled": true,
  "a2a_base_url": "https://my-gleann.example.com"
}
```

The Agent Card base URL is where other agents reach gleann, for example behind a reverse proxy:

- **Precedence:** `GLEANN_A2A_BASE_URL` > `a2a_base_url` in `config.json` > a URL derived from the address
  `gleann serve` is bound to. `127.0.0.1:8081` is advertised as `http://127.0.0.1:8081`; a bare `:8081` or a
  wildcard bind (`0.0.0.0`, `[::]`) as `http://localhost:8081`.
- **It is a base URL:** an `http://` or `https://` URL with a host and an optional path prefix, without a user or password (the card is public). gleann appends
  `/a2a/v1`, so `https://my-gleann.example.com/gleann` is advertised as
  `https://my-gleann.example.com/gleann/a2a/v1`. A trailing `/` or `/a2a/v1` is removed. An invalid value is
  ignored with a warning in the server log and the next source is used.
- **Restart required:** the card is built when `gleann serve` starts; restart it after a change.
- `a2a_base_url` is also in the settings screen (`gleann tui` settings and the web UI Settings, under Services),
  which refuses a value that is not an http(s) URL.

## Integration with AI Orchestrators

Any A2A-compatible orchestrator can discover and use gleann:

```python
# Python example — discover gleann
import os
import requests

card = requests.get("http://127.0.0.1:8081/.well-known/agent-card.json").json()
print(f"Agent: {card['name']} v{card['version']}")
for skill in card['skills']:
    print(f"  - {skill['id']}: {skill['description']}")

# Send a search query
resp = requests.post("http://127.0.0.1:8081/a2a/v1/message:send", json={
    "message": {
        "role": "user",
        "parts": [{"text": "find all authentication-related code"}]
    }
}, headers={"Authorization": f"Bearer {os.environ['GLEANN_API_TOKEN']}"})
task = resp.json()["task"]
if task["status"]["state"] == "TASK_STATE_COMPLETED":
    print(task["artifacts"][0]["parts"][0]["text"])  # The search results
else:
    print(task["status"]["message"])  # Why it failed
```

## Task Lifecycle

Tasks follow the A2A lifecycle: `TASK_STATE_SUBMITTED` → `TASK_STATE_WORKING` → `TASK_STATE_COMPLETED` (or `TASK_STATE_FAILED`). A failed skill still answers HTTP `200`: check the state.

All current skills execute synchronously (the response contains the final result immediately). The task ID can be used to retrieve results later via `GET /a2a/v1/tasks/{id}`. Tasks are kept in memory only: a restart loses them, and above 1000 tasks the oldest finished ones are dropped.
