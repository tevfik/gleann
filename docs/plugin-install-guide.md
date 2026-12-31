# Plugin Installation Guide

Step-by-step instructions for installing gleann plugins.

## Available Plugins

| Plugin | Formats | What It Does |
|--------|---------|-------------|
| **[gleann-plugin-docs](https://github.com/tevfik/gleann-plugin-docs)** | PDF, DOCX, DOC, XLSX, XLS, PPTX, PPT, CSV, TXT, MD, PNG, JPG | Extracts text, tables and structure from documents, scans and images |
| **[gleann-plugin-sound](https://github.com/tevfik/gleann-plugin-sound)** | MP3, WAV, FLAC, OGG, OPUS, M4A, AAC, WMA, WEBM, MP4, MKV, AVI | Transcribes audio/video files on your machine (TinyASR, Whisper and others) |

## Method 1: Via TUI (Recommended)

The easiest way — the TUI auto-downloads the correct binary for your platform:

```bash
gleann tui
# Plugins → select the plugin → i (install)
#   U  look for an update and install it, after a question
#   u  uninstall, after a question; settings and models stay
```

## Method 2: Via Setup Wizard

The setup ends by offering the plugins that are not installed yet:

```bash
gleann setup
# 🔌 Index PDF, Office and scanned documents too? … [y/N]
# 🔌 Index audio and video recordings too? … [y/N]
```

`gleann setup --auto` does not ask; it prints the install commands. Later, `gleann setup` → **Manage Plugins** opens the plugin screen.

## Method 3: Via CLI

```bash
gleann plugin install gleann-plugin-docs
gleann plugin install gleann-plugin-sound

gleann plugin list                      # registered plugins and their live status
gleann plugin models gleann-plugin-docs # local models of a plugin
gleann plugin update                    # update from the latest release
gleann plugin remove docs                # uninstall; its settings and models stay
```

This is what the TUI does, too: it puts the plugin into `~/.gleann/plugins/<name>/`, downloads the release binary for your platform and lets the plugin register itself in `~/.gleann/plugins.json`. `gleann-plugin-docs` has release binaries for Linux (amd64, arm64) and macOS (arm64), `gleann-plugin-sound` also for Windows (amd64); on other platforms gleann builds the plugin from source, which needs Go and a C compiler. The macOS files can be added to a release some hours after the others.

A downloaded binary is installed only when its SHA-256 checksum is in the release and matches, and an update replaces the old binary only after the new one has started. `gleann plugin update` exits with status 1 when a plugin could not be checked or updated. To install a file of a release without a checksum, set `GLEANN_SKIP_CHECKSUM=1`; a checksum that does not match is refused even then.

`gleann-plugin-sound` comes in two builds. gleann installs its server build, which transcribes files and streams and needs neither a sound system nor a display, so it also starts on a server. The desktop build adds live dictation and the microphone commands: `gleann-plugin-sound update --flavor desktop` switches to it, `--flavor server` back. `gleann plugin update` keeps the build that is installed; a plugin binary from before there were two builds counts as a desktop build. A release of the plugin that has no server build yet is installed as before.

The installation also downloads what the plugin needs to work: ONNX Runtime and the OCR models for `gleann-plugin-docs`, the speech recognition and voice detection models for `gleann-plugin-sound`. The sound plugin picks the model for your language: `audio_language` in the gleann configuration, or else the language of the system.

### Programs from your system

Plugins use a few programs that your package manager installs:

| Plugin | Program | Without it |
|--------|---------|------------|
| `gleann-plugin-sound` | `ffmpeg` | no file can be transcribed (live dictation in the desktop build works) |
| `gleann-plugin-docs` | poppler (`pdftotext`, `pdftoppm`) | no PDF can be read |
| `gleann-plugin-docs` | LibreOffice (optional) | `.doc` and `.ppt` are read by the built-in converter instead |

After installing a plugin, gleann names the missing ones with the command for your system and, on a terminal, runs it if you answer `y` (press `d` in the plugin screen). `gleann doctor` checks them again at any time.

## Method 4: Manual Installation

Put the binary wherever you like and register it yourself. Do not place it at `~/.gleann/plugins/<name>`: that path is the plugin's directory for the other methods.

```bash
# Linux (amd64); other platforms: see the release page
mkdir -p ~/.local/bin
curl -sSfL https://github.com/tevfik/gleann-plugin-docs/releases/latest/download/gleann-plugin-docs-linux-amd64 \
  -o ~/.local/bin/gleann-plugin-docs
chmod +x ~/.local/bin/gleann-plugin-docs
```

The assets of `gleann-plugin-sound` are archives with the version in their name (`gleann-sound-server-…` is the server build, `gleann-plugin-sound-…` the desktop build); take the one for your platform from its [release page](https://github.com/tevfik/gleann-plugin-sound/releases/latest) and unpack it to the same place.

**Register the plugins** in `~/.gleann/plugins.json` (create it if missing):
```json
{
  "plugins": [
    {
      "name": "gleann-plugin-docs",
      "url": "http://127.0.0.1:8765",
      "command": ["/home/user/.local/bin/gleann-plugin-docs", "--serve", "--port", "8765"],
      "capabilities": ["document-extraction"],
      "extensions": [".pdf", ".docx", ".xlsx", ".pptx", ".png", ".jpg", ".jpeg"]
    }
  ]
}
```

`url` is required: gleann runs `command` as it is written and then talks to `url`, so both must name the same port. For `gleann-plugin-sound`, `gleann-plugin-sound install` writes the entry (capability `audio-transcription`). All fields are described in the [Plugin API documentation](plugins.md#creating-a-plugin).

**Verify the installation:**
```bash
gleann plugin list

# Or start the plugin yourself
~/.local/bin/gleann-plugin-docs --serve --port 8765 &
curl http://localhost:8765/health
curl http://localhost:8765/info
kill %1
```

## Using Plugins

Once installed, plugins are automatically started when gleann encounters matching file extensions during index builds:

```bash
# Index a folder containing PDFs
gleann index build reports --docs ./reports/

# Index audio recordings
gleann index build meetings --docs ./recordings/
```

## Plugin Lifecycle

1. **Discovery**: Gleann reads `~/.gleann/plugins.json` on startup
2. **Auto-start**: When a matching file extension is found, gleann runs the plugin's registered `command` and waits until its `url` answers `/health` (30 seconds, `plugin_start_timeout`)
3. **Extraction**: Files are sent to the plugin's `/convert` endpoint
4. **Shutdown**: The plugins gleann started are stopped when it finishes the operation

You don't need to manually start or stop plugins — gleann handles everything automatically.

## Troubleshooting

### "Plugin not found"

```bash
# Registered plugins and their live status
gleann plugin list

# Verify that the binary in "command" exists and is executable
cat ~/.gleann/plugins.json
```

### "Plugin fails to extract"

```bash
# What the plugin printed when gleann ran it
cat ~/.gleann/logs/gleann-plugin-docs.log

# Test the plugin directly (with the "command" from plugins.json)
<path>/gleann-plugin-docs --serve --port 8765 &
curl -X POST http://localhost:8765/convert \
  -F "file=@/absolute/path/to/test.pdf"
kill %1
```

### "A file is missing from the index"

Without a plugin gleann reads the text of PDF, DOCX, XLSX, PPTX, CSV and HTML files, but not scanned pages, images, old Office formats or audio. Install `gleann-plugin-docs` or `gleann-plugin-sound` for those and rebuild the index.

## Creating Custom Plugins

Any HTTP server can be a gleann plugin. See the [Plugin API documentation](plugins.md) for the specification.
