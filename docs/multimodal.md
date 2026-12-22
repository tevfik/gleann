# Multimodal Processing

> **Status: experimental.** Multimodal processing depends on an external multimodal model or plugin, and its results are not part of gleann's retrieval quality gates. Options and output may change between minor versions.

Gleann can detect and use multimodal Ollama models to process images, audio, and video files. When a multimodal model is configured, gleann can describe, analyze, and extract information from media files.

## Supported Media Types

| Type | Extensions |
|------|-----------|
| Image | `.jpg`, `.jpeg`, `.png`, `.gif`, `.webp`, `.bmp`, `.svg`, `.tiff` |
| Audio | `.mp3`, `.wav`, `.ogg`, `.flac`, `.m4a`, `.aac`, `.wma`, `.opus` |
| Video | `.mp4`, `.avi`, `.mov`, `.mkv`, `.webm`, `.flv`, `.wmv` |

## Supported Models

Gleann auto-detects multimodal capabilities from these model families:

| Model Family | Vision | Audio | Recognized Patterns |
|-------------|:------:|:-----:|---------------------|
| Gemma 4 | ✅ | ✅ | `gemma4*` |
| Qwen VL | ✅ | ❌ | `qwen3-vl*`, `qwen2.5-vl*` |
| LLaVA | ✅ | ❌ | `llava*` |
| BakLLaVA | ✅ | ❌ | `bakllava*` |
| MiniCPM-V | ✅ | ❌ | `minicpm-v*` |
| Moondream | ✅ | ❌ | `moondream*` |

## How It Works

1. **Model Detection**: Gleann queries Ollama's `/api/show` endpoint to check model capabilities, supplemented by heuristic name matching for known model families
2. **Auto-Selection**: `gleann multimodal analyze <file|dir>` picks an installed Ollama model when none is configured (`AutoDetectModel()`); index builds never do
3. **Processing**: Files (up to 50 MB) are base64-encoded and sent to the model via Ollama's `/api/chat` endpoint with a media-type-specific prompt

## Configuration

| Setting | Config Key | Env Var | Default |
|---------|-----------|---------|---------|
| Multimodal model | `multimodal_model` | `GLEANN_MULTIMODAL_MODEL` | — |

```json
// ~/.gleann/config.json
{
  "multimodal_model": "gemma4"
}
```

Or via environment variable (used when the config key is empty):

```bash
export GLEANN_MULTIMODAL_MODEL=gemma4
```

## API Usage

The multimodal package is currently available as an internal Go API:

```go
import "github.com/tevfik/gleann/internal/multimodal"

// Detect media type
mediaType := multimodal.DetectMediaType("photo.jpg") // => Image

// Check if a model supports multimodal
caps := multimodal.DetectCapabilities("http://localhost:11434", "gemma4")
// caps.Vision == true, caps.Audio == true

// Process a file
proc := multimodal.NewProcessor("http://localhost:11434", "gemma4")
result := proc.ProcessFile("screenshot.png")
// result.Error, result.Description: "The image shows a terminal window with..."
```

## Video Frame Extraction

gleann can extract keyframes from video files and analyze each frame with a multimodal model. Requires `ffmpeg` and `ffprobe`.

```go
import "github.com/tevfik/gleann/internal/multimodal"

cfg := multimodal.DefaultFrameConfig()
cfg.MaxFrames = 8    // Sample up to 8 frames
cfg.Quality = 85     // JPEG quality

proc := multimodal.NewProcessor("http://localhost:11434", "gemma4")
analysis, err := proc.AnalyzeVideo("demo.mp4", cfg)
// analysis.Duration   → video length in seconds
// analysis.Frames     → extracted frame paths + timestamps
// analysis.Descriptions → per-frame VLM descriptions
// analysis.Summary    → combined narrative summary
```

The pipeline:
1. Probes video duration via `ffprobe`
2. Extracts up to `MaxFrames` JPEG frames at scene changes via `ffmpeg` (`SceneThreshold`, default 0.4)
3. Without scene changes, or with `SceneThreshold = 0`, samples evenly instead (at most 1 fps)
4. Sends each frame to the multimodal model for description
5. Combines per-frame descriptions into a timestamped summary

## PDF Vision Pipeline

Hybrid PDF processing: marker plugin for text → page rendering → VLM for tables/charts.

```go
cfg := multimodal.DefaultPDFConfig()
cfg.DPI = 150       // Render resolution
cfg.MaxPages = 0    // 0 = all pages
cfg.UseMarker = true // Try a marker-compatible plugin first (GLEANN_MARKER_PLUGIN_URL, default :8766)

proc := multimodal.NewProcessor("http://localhost:11434", "gemma4")
analysis, err := proc.AnalyzePDF("report.pdf", cfg)
// analysis.TotalPages → number of pages
// analysis.Pages[i].Description → VLM description
// analysis.Pages[i].HasTable   → table detected
// analysis.Pages[i].HasChart   → chart/figure detected
// analysis.Pages[i].MarkerText → text from marker plugin
```

**Rendering backends** (at least one required):
- `pdftoppm` (poppler-utils) — preferred
- `mutool` (mupdf-tools) — fallback

The pipeline:
1. If `UseMarker` is true and a marker-compatible plugin answers on `GLEANN_MARKER_PLUGIN_URL`
   (default `http://localhost:8766`; gleann-plugin-marker is archived), use its text
2. Render each page to JPEG (`mutool`: PNG) at configured DPI
3. Send page images to VLM with a structured prompt
4. Detect tables and charts from VLM response
5. Combine marker text + VLM analysis per page

## Audio Input

Audio files can be processed in two ways:

1. **Plugin-based transcription**: `gleann-plugin-sound` uses whisper.cpp for speech-to-text
2. **Model-native**: Multimodal models with audio support (e.g., Gemma 4) process audio directly

Whisper detects the spoken language itself, which can go wrong for short clips (Turkish heard as Hungarian). If your audio is in one language, set it: `gleann config set audio_language tr` (or `GLEANN_AUDIO_LANGUAGE=tr`; needs gleann-plugin-sound 1.3.5 or newer, a running `gleann index watch` keeps its start-up config). gleann then sends the language to the transcription plugin with every file of a build, sync, watch update and upload. For a corpus in a few known languages, set a list (`gleann config set audio_language tr,en`): the plugin detects among those languages only, then transcribes with the most probable one. A single code on a mixed corpus makes the other clips come out wrong (or be refused as having no speech). Already indexed audio is not read again by `index sync`; rebuild the index. See `audio_language` in [configuration](configuration.md).

In the TUI, use `/audio` to attach audio files (50 MB limit).

## Image Indexing

`ProcessDirectory` scans a directory for multimodal files and generates text descriptions for vector indexing:

```go
proc := multimodal.NewProcessor("http://localhost:11434", "gemma4")
items, err := proc.ProcessDirectory("./assets", nil, func(cur, total int, path string) {
    fmt.Printf("[%d/%d] %s\n", cur, total, path)
})
// items[i].Source      → original file path
// items[i].Text        → "[Image: photo.jpg]\n\nA screenshot showing..."
// items[i].MediaType   → Image, Audio, or Video
```

This enables `gleann index build` with `--multimodal-model` to include media descriptions in the vector index alongside text documents.

## Model Selection

For index builds, syncs and uploads, in this order:

1. The `--multimodal-model` flag
2. The `multimodal_model` config key
3. The `GLEANN_MULTIMODAL_MODEL` env var

If none names a model, gleann does not look for one: images and videos are skipped, and audio is indexed only when a transcription plugin is registered. `none`, `off` or `disable` as the model switches media processing off.

`gleann multimodal analyze <file|dir>` takes `--model`, then the config key, and otherwise the first installed model of these families: `gemma4`, `qwen3-vl`, `qwen2.5-vl`, `llava`, `minicpm-v`, `moondream`.
