# Plugin System

Gleann supports external plugins for file formats and content its built-in readers cannot handle or handle only partly (scanned PDFs, images, old Office formats, audio/video, etc.). The text of PDF, DOCX, XLSX, PPTX, CSV and HTML files is read without a plugin.

## How Plugins Work

Plugins are standalone executables that expose a local HTTP API. Gleann manages their lifecycle:

1. **Discovery**: Plugins are registered in `~/.gleann/plugins.json`
2. **Auto-start**: When Gleann encounters a file extension handled by a plugin, it runs the plugin's `command` and waits until its `url` answers `/health`
3. **Extraction**: The plugin processes the file and returns structured content (sections, metadata, graph nodes)
4. **Shutdown**: The plugins gleann started get SIGINT when Gleann finishes, and are killed after 10 seconds (`GLEANN_PLUGIN_STOP_GRACE`)

## Available Plugins

| Plugin | Formats | Backend | Description |
|--------|---------|---------|-------------|
| [gleann-plugin-docs](https://github.com/tevfik/gleann-plugin-docs) | PDF, DOCX, DOC, XLSX, XLS, PPTX, PPT, CSV, TXT, MD, PNG, JPG | Go + C (`bitllm.c` Docling BitNet 1.58b VLM) | Standalone native document extraction with OCR & OTSL table parsing |
| [gleann-plugin-sound](https://github.com/tevfik/gleann-plugin-sound) | MP3, WAV, FLAC, OGG, OPUS, M4A, AAC, WMA, WEBM, MP4, MKV, AVI | Go + `gleann-asr-helper` (TinyASR, Whisper and other GGUF models) or an OpenAI-compatible server | Audio/video transcription |

`gleann-plugin-marker` (Python, marker-pdf + Surya OCR) is archived and no longer
listed in the catalog; gleann-plugin-docs replaces it. `gleann plugin install marker`
still clones the read-only repository and prints a warning.

## Installation

### Via CLI

```bash
gleann plugin install gleann-plugin-docs    # also: list, info, models, update
```

### Via Setup Wizard

```bash
gleann setup
# Select "Manage Plugins" during setup
```

### Via TUI

```bash
gleann tui
# Choose Plugins
```

The screen lists the plugins of the catalog and the ones only `plugins.json` knows, with
their version and whether they run. `i` installs, `U` looks up the latest release and asks
before it updates, `u` asks before it uninstalls. It does not start or stop plugins: gleann
starts one when it needs it, and a plugin that runs during an update or an uninstall keeps
running until it is stopped.

The plugin manager downloads the correct binary for your platform and registers it automatically.

## Plugin API

### Authentication

Every request gleann makes to a plugin (except `GET /health`) carries
`Authorization: Bearer <token>`.

- **Plugins gleann launches** (a `command` is registered): gleann creates a random 256-bit
  token once per plugin, stores it in `<gleann home>/auth/plugins/<name>.token` (directory
  `0700`, file `0600`; the home is `~/.gleann` or `$GLEANN_CONFIG_DIR`), passes it to the
  process in the environment variable `GLEANN_PLUGIN_TOKEN` and sends it on every request.
  The file is shared by all gleann processes (`serve`, `mcp`, CLI), so a plugin started by
  one of them stays reachable from the others. It is reused on later launches; delete it to
  rotate (restart the plugin afterwards). If the plugin entry has a `token` field, that
  value wins over the file.
- **Plugins registered by URL** (started by you, or by a service manager): put the token
  the plugin was started with into `plugins.json`:

  ```json
  {"plugins": [{"name": "gleann-plugin-sound", "url": "http://127.0.0.1:8766",
                "capabilities": ["audio-transcription"], "token": "<secret>"}]}
  ```

  `plugins.json` should be readable only by you (`chmod 600`). If gleann has never launched the plugin and there is no
  `token` field, no `Authorization` header is sent.

A plugin that finds `GLEANN_PLUGIN_TOKEN` set must answer `401` to a request without the
right token (constant-time comparison), `403` to a request whose `Host` header is not a
loopback name when it is bound to loopback, and keep `/health` open. A plugin without a
token configured keeps accepting unauthenticated requests (and should log a warning), so
older gleann versions keep working with new plugins and the reverse.

Plugins must implement this HTTP API:

### `GET /health`
Returns `200 OK` when the plugin is ready, along with status metadata:
```json
{
  "status": "ok",
  "ready": true,
  "schema_version": 2,
  "version": "1.5.3",
  "timeout": 120
}
```

A plugin can be used when it answers `200` and does not say `"ready": false`; a body without
`ready`, or a plain `OK`, counts as ready. A plugin that answers `"ready": false` or another
status such as `503` runs but cannot convert yet, for example while it loads its models: gleann
waits for it and does not start a second one. The same holds for a plugin that accepts the
connection but is slow to answer. Answer `/health` at once, also during a conversion.

### `GET /info`
Returns plugin metadata:
```json
{
  "name": "gleann-plugin-docs",
  "version": "1.5.3",
  "schema_version": 2,
  "capabilities": ["document-extraction"],
  "extensions": [".pdf", ".docx", ".xlsx", ".pptx"]
}
```

### `POST /convert`
Extracts structured content from a file uploaded via `multipart/form-data`.

**Request:**
- `Content-Type: multipart/form-data`
- Header `X-Gleann-Page-Marks: 1`: the plugin may put a `--- Page N ---` line in front of each page's text, so that passages get their page number. An answer with these lines also has `"page_marks": true` at the top level. Without that field gleann takes such lines for page marks only in PDF files, because another document can contain them as text
- Form field `file`: Binary file upload with filename preserved. It is the name without its directory.

Answer the request yourself: gleann does not follow redirects, because that would send the document to another server.

**Response — `PluginResult` schema:**
```json
{
  "nodes": [
    {
      "id": "doc-1",
      "_type": "Document",
      "title": "Quarterly Report Q3 2025",
      "path": "/path/to/report.pdf",
      "page_count": 42,
      "content": "Full extracted text content..."
    },
    {
      "id": "sec-1",
      "_type": "Section",
      "heading": "Executive Summary",
      "level": 1,
      "summary": "One sentence about the section",
      "content": "Section text content..."
    },
    {
      "id": "sec-2",
      "_type": "Section",
      "heading": "Revenue",
      "level": 2,
      "content": "Section text content..."
    }
  ],
  "edges": [
    {
      "_type": "HAS_SECTION",
      "from": "doc-1",
      "to": "sec-1"
    },
    {
      "_type": "HAS_SUBSECTION",
      "from": "sec-1",
      "to": "sec-2"
    }
  ],
  "markdown": "# Quarterly Report Q3 2025\n\n## Executive Summary\n..."
}
```

**Node types (`_type`):**
| Type | Description |
|------|------------|
| `Document` | Top-level file node. Contains `title`, `path`, `content` |
| `Section` | A heading or logical section. Contains `heading`, `level`, `content`, `summary` (optional) |

There are no node types for tables and images: put a table into the `content` of its section as Markdown. Page numbers
come from page marks (see the request header), not from a field.

Section `id`s need to be unique only within one answer; gleann adds the path of the file. The order of the
sections is their order in `nodes`. When there are no sections, gleann splits `markdown` at its headings.
An answer needs `nodes` or `markdown`: `{}` or `null` is an error. For a file without text, answer
`200` with a `Document` node and no content.

All properties for nodes are stored flat on the node object alongside `_type`.

**Edge schema:**
| Field | Description |
|-------|------------|
| `_type` | Edge relationship type (`HAS_SECTION` from the document, `HAS_SUBSECTION` from the parent section) |
| `from` | Source node ID |
| `to` | Target node ID |

**HTTP Status Codes:**
| Code | Meaning |
|------|---------|
| `200` | Success — returns PluginResult JSON |
| `400` / `422` | Bad request (missing `file` field, unsupported extension, invalid multipart) |
| `500` | Internal extraction error |

**Error response format:**
```json
{
  "error": "conversion failed: reason"
}
```

`error` may also be an object with a `message`. An answer with an `error` is a failure, also with status `200`.

#### The date of a document

A plugin that knows the date of a document, or of one part of it, writes it as a line of
its own in the Markdown or in the `content` of a section:

```markdown
## Offer for the roof

<!-- date: 2026-12-15T10:00 -->
The offer is valid for thirty days.
```

The forms are `2026-12-15` and `2026-12-15T10:00`, in local time. The passages of that
section and of the sections below it get the date as `date` in their metadata with
`date_source: document`, and the line is taken out of their text; a search can then be
limited and ordered by it (`date_from`, `date_to`, `order` in the [REST API](api.md#search)).
A document without such a line gets the date in its file name, the one in the properties
of the file (when a PDF was created, an Office file last saved, a photo taken, a recording made) or the time the file was
last written. The same line works in a Markdown file of your own, and the built-in
readers write it for mails, mailboxes, calendar events and electronic invoices.

An event that lasts for days or repeats says so in the same line:

```markdown
<!-- date: 2026-08-01 ends: 2026-08-15 -->
<!-- date: 2026-01-05T10:00 repeats: every 2 weeks on Monday, Friday until 2026-06-30 except 2026-04-06 -->
```

`ends` is the last day. `repeats` is `daily`, `weekly`, `monthly` or `yearly`, or
`every 2 weeks`; then, when needed, the days (`on Monday, Friday`, or `on the 2nd
Tuesday` of a month), the last day (`until`) and the days it does not take place
(`except`, separated by commas). Weeks begin on Monday; `every 2 weeks from Sunday on
Tuesday, Sunday` has them begin on another day. A search by date finds such a passage at every time it
takes place. The values are in the metadata as `date_end` and `date_repeats`.

### `GET /settings` and `PUT /settings` (optional)

A plugin that wants to be configurable from the Web UI (**System → Plugins → Configure**)
describes its own settings form; gleann renders it without knowing anything about the
plugin. Advertise it in `/info` with `"settings": {"path": "/settings", "schema_version": 1}`.

```
GET /settings
→ {"schema_version":1,"title":"…","restart_note":"…","fields":[
    {"key":"language","label":"Language","type":"select","group":"Recognition",
     "help":"…","options":[{"value":"tr","label":"Türkçe"}],"value":"tr","default":""}]}

PUT /settings   Content-Type: application/json
{"values":{"language":"en"}}
→ 200 {"saved":["language"],"restart_required":true}
→ 422 {"error":"invalid settings; nothing was saved","errors":{"hotkey":"use keys joined by +"}}
```

Field `type` is `select` (value must be one of `options`), `text`, `path`
(free text; `options` are suggestions) or `number` (`min`/`max`). The Web UI sends only
the fields the user changed, and a request that fails validation must change nothing.
`PUT` must insist on `Content-Type: application/json` and, off loopback, an access token.

gleann exposes this as `GET|PUT /api/plugins/{name}/settings` and starts the plugin first
if it is registered but not running. A plugin without `/settings` answers `501`, and the
Web UI shows its terminal command (`settings_cmd`) instead. `gleann-plugin-sound` is the
reference implementation (`internal/httpserver/settings.go`).

## Creating a Plugin

A plugin can be written in any language. It must:

1. Listen on the port of the `url` it is registered with. gleann runs `command` exactly as registered and adds no flag, so put the port into the command
2. Implement the three endpoints above (`/health`, `/info`, `/convert`)
3. Return structured content following the `PluginResult` schema
4. Exit cleanly on SIGINT and SIGTERM. gleann stops the plugins it started when it ends, also when a signal ends it

Register it in `~/.gleann/plugins.json`:

```json
{"plugins": [{"name": "my-plugin", "url": "http://127.0.0.1:9200",
              "command": ["/path/to/my-plugin", "--port", "9200"],
              "capabilities": ["document-extraction"], "extensions": [".xyz"]}]}
```

`capabilities` are `document-extraction`, `audio-transcription` and `vision-extraction`; audio files
go to a plugin with `audio-transcription` only. Optional fields: `timeout` (seconds for one request,
default 120; a larger `timeout` in `/health` wins), `priority` (the higher one wins when two plugins
claim an extension), `version`, `schema_version` (at most 2) and `token`.

### Minimal Example (Python)

```python
from flask import Flask, request, jsonify
import sys

app = Flask(__name__)

@app.route("/health")
def health():
    return "OK"

@app.route("/info")
def info():
    return jsonify({
        "name": "my-plugin",
        "version": "0.1.0",
        "extensions": [".xyz"]
    })

@app.route("/convert", methods=["POST"])
def convert():
    if "file" not in request.files:
        return jsonify({"error": "missing 'file' field"}), 400
    file = request.files["file"]
    filename = file.filename
    # ... extract content from the file ...
    return jsonify({
        "nodes": [{"id": "doc-1", "_type": "Document", "title": filename, "path": filename, "content": "..."}],
        "edges": [],
        "markdown": "# Extracted content..."
    })

if __name__ == "__main__":
    port = int(sys.argv[sys.argv.index("--port") + 1]) if "--port" in sys.argv else 9200
    app.run(port=port)
```

### Debugging Your Plugin

```bash
# Start the plugin manually
./my-plugin --port 9200

# In another terminal, check health
curl http://localhost:9200/health

# Test extraction
curl -X POST http://localhost:9200/convert \
  -F "file=@/path/to/test-file.xyz"

# Build with the registered plugin, then read what it printed
gleann index build test --docs ./
cat ~/.gleann/logs/my-plugin.log
```

### Reference Implementations

- [gleann-plugin-docs](https://github.com/tevfik/gleann-plugin-docs) — PDF/DOCX/Office (Go + C: in-process Docling BitNet VLM + OTSL table parser, fast pdftotext hybrid)
- [gleann-plugin-marker](https://github.com/tevfik/gleann-plugin-marker) — archived; High-accuracy PDF/DOCX/images (Python: marker-pdf + Surya OCR)
- [gleann-plugin-sound](https://github.com/tevfik/gleann-plugin-sound) — Audio transcription (Go; the models run in a helper process: TinyASR, transcribe.cpp)
## Formats gleann Reads without a Plugin

The built-in readers know PDF with a text layer, DOCX, PPTX, XLSX (also with macros and as templates, such as `.xlsm`), UDF documents of UYAP, electronic invoices (UBL `.xml`), ODT, ODS, ODP, RTF, EPUB, HTML, CSV, Jupyter notebooks, saved e-mail (`.eml` and the `.msg` of Outlook), mailboxes (`.mbox`), calendars (`.ics`), contacts (`.vcf`) and web archives (`.mht`). Scans, images and the old `.doc`, `.xls` and `.ppt` need the docs plugin.

## Further Reading

- [Plugin Installation Guide](plugin-install-guide.md) — Step-by-step install instructions
- [Troubleshooting — Plugins](troubleshooting.md#plugin-issues) — Common plugin issues
