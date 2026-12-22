package tui

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/multimodal"
)

// ── Slash Command Handlers ─────────────────────────────────────

// handleImageCommand loads an image file and queues it for multimodal LLM input.
func (m *ChatModel) handleImageCommand(path string) string {
	if path == "" {
		return "**Usage:** `/image <filepath>`\n\n" +
			"Queues an image for your **next** message. Supports: PNG, JPG, JPEG, GIF, WEBP\n\n" +
			"**Example:**\n```\n/image docs/diagram.png\nExplain this architecture diagram\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Image not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not an image file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	validExts := map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}
	if !validExts[ext] {
		return fmt.Sprintf("⚠ Unsupported format `%s`. Use PNG, JPG, GIF, or WEBP.", ext)
	}

	// Check file size (max 20MB).
	if info.Size() > 20*1024*1024 {
		return "⚠ Image too large (max 20 MB)."
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Read error: %s", err)
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("📷 Queued `%s` (%s, %d KB). Send your next message to analyze it.",
		filepath.Base(absPath), ext[1:], info.Size()/1024)
}

// handleScreenshotCommand captures a screenshot from screen or clipboard,
// saves it to ~/.gleann/screenshots/screenshot_<timestamp>.png, and queues it for the next message.
func (m *ChatModel) handleScreenshotCommand(path string) string {
	if path != "" {
		return m.handleImageCommand(path)
	}

	shotsDir := filepath.Join(gleannConfigDir(), "screenshots")
	_ = os.MkdirAll(shotsDir, 0o755)
	target := filepath.Join(shotsDir, fmt.Sprintf("screenshot_%s.png", time.Now().Format("20060102_150405")))

	captured := false
	if runtime.GOOS == "linux" {
		// 1. Try clipboard image via wl-paste (Wayland)
		if data, err := exec.Command("wl-paste", "-t", "image/png").Output(); err == nil && len(data) > 0 {
			if err := os.WriteFile(target, data, 0o644); err == nil {
				captured = true
			}
		}
		// 2. Try clipboard image via xclip (X11)
		if !captured {
			if data, err := exec.Command("xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(data) > 0 {
				if err := os.WriteFile(target, data, 0o644); err == nil {
					captured = true
				}
			}
		}
		// 3. Try interactive / screen capture tools: scrot, maim, gnome-screenshot
		if !captured {
			if err := exec.Command("scrot", "-s", target).Run(); err == nil {
				captured = true
			}
		}
		if !captured {
			if err := exec.Command("maim", "-s", target).Run(); err == nil {
				captured = true
			}
		}
		if !captured {
			if err := exec.Command("gnome-screenshot", "-f", target).Run(); err == nil {
				captured = true
			}
		}
		// 4. Fallback: Python PIL ImageGrab (zero external Linux binary dependencies)
		if !captured {
			pyCmd := fmt.Sprintf("from PIL import ImageGrab; im = ImageGrab.grab(); im.save(%q)", target)
			if err := exec.Command("python3", "-c", pyCmd).Run(); err == nil {
				if info, err := os.Stat(target); err == nil && info.Size() > 0 {
					captured = true
				}
			}
		}
	} else if runtime.GOOS == "darwin" {
		// macOS: pngpaste or screencapture
		if err := exec.Command("pngpaste", target).Run(); err == nil {
			captured = true
		}
		if !captured {
			if err := exec.Command("screencapture", "-i", target).Run(); err == nil {
				captured = true
			}
		}
	} else if runtime.GOOS == "windows" {
		// Windows PowerShell clipboard
		psCmd := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; $img = [System.Windows.Forms.Clipboard]::GetImage(); if ($img) { $img.Save(%q, [System.Drawing.Imaging.ImageFormat]::Png) }`, target)
		if err := exec.Command("powershell", "-NoProfile", "-Command", psCmd).Run(); err == nil {
			if info, err := os.Stat(target); err == nil && info.Size() > 0 {
				captured = true
			}
		}
	}

	if !captured {
		return "⚠ Could not capture screenshot or clipboard image automatically.\n\n" +
			"💡 **Tip:** Take a screenshot and queue the image file using:\n" +
			"  `/image <filepath>` (e.g. `/image screenshot.png`)\n\n" +
			"To enable automatic capture on Linux, install `xclip` (`sudo apt install xclip`) or `wl-clipboard`."
	}

	return m.handleImageCommand(target)
}

// handleAudioCommand loads an audio file and queues it for multimodal LLM input.
// Ollama uses the same "images" field for both images and audio (native multimodal).
func (m *ChatModel) handleAudioCommand(path string) string {
	if path == "" {
		return "**Usage:** `/audio <filepath>`\n\n" +
			"Queues an audio file for your **next** message. Supports: MP3, WAV, FLAC, OGG, M4A, AAC, OPUS\n\n" +
			"**Requires** a multimodal model with audio support (e.g., Gemma4).\n\n" +
			"**Example:**\n```\n/audio recordings/meeting.mp3\nSummarize this meeting\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Audio file not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not an audio file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	validExts := map[string]bool{
		".mp3": true, ".wav": true, ".flac": true, ".ogg": true,
		".m4a": true, ".aac": true, ".opus": true, ".wma": true,
	}
	if !validExts[ext] {
		return fmt.Sprintf("⚠ Unsupported audio format `%s`. Use MP3, WAV, FLAC, OGG, M4A, AAC, or OPUS.", ext)
	}

	// Check file size (max 50MB for audio).
	if info.Size() > 50*1024*1024 {
		return "⚠ Audio file too large (max 50 MB)."
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Read error: %s", err)
	}

	// Ollama uses the same "images" field for audio (native multimodal format).
	encoded := base64.StdEncoding.EncodeToString(data)
	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("🎵 Queued `%s` (%s, %d KB). Send your next message to analyze it.\n⚠ Requires Gemma4 or another audio-capable model.",
		filepath.Base(absPath), ext[1:], info.Size()/1024)
}

// handleVideoCommand loads a video file and queues it for multimodal LLM input.
// For models that support video natively (e.g., Gemma4), the file is sent as-is.
// The video is base64 encoded and sent via the same images field Ollama uses.
func (m *ChatModel) handleVideoCommand(path string) string {
	if path == "" {
		return "**Usage:** `/video <filepath>`\n\n" +
			"Queues a video file for your **next** message.\n" +
			"Supports: MP4, AVI, MKV, MOV, WEBM\n\n" +
			"**Requires** a multimodal model with video support.\n\n" +
			"**Example:**\n```\n/video demo.mp4\nWhat happens in this video?\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Video file not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not a video file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	validExts := map[string]bool{
		".mp4": true, ".avi": true, ".mkv": true,
		".mov": true, ".webm": true, ".flv": true, ".wmv": true,
	}
	if !validExts[ext] {
		return fmt.Sprintf("⚠ Unsupported video format `%s`. Use MP4, AVI, MKV, MOV, or WEBM.", ext)
	}

	// Check file size (max 100MB for video).
	if info.Size() > 100*1024*1024 {
		return "⚠ Video file too large (max 100 MB)."
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Read error: %s", err)
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("🎬 Queued `%s` (%s, %d MB). Send your next message to analyze it.\n"+
		"⚠ Requires Gemma4 or another video-capable model.",
		filepath.Base(absPath), ext[1:], info.Size()/(1024*1024))
}

// handlePDFCommand queues the first page of a PDF for vision-based analysis on the next message.
func (m *ChatModel) handlePDFCommand(path string) string {
	if path == "" {
		return "**Usage:** `/pdf <filepath>`\n\n" +
			"Queues the **first page** of a PDF, rendered as an image, for your **next** message.\n" +
			"To ask about a whole document, add it to an index.\n\n" +
			"**Requires** a vision-capable model (e.g. Gemma4).\n\n" +
			"**Example:**\n```\n/pdf docs/architecture.pdf\nSummarize this page\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ PDF not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not a PDF file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	if ext != ".pdf" {
		return fmt.Sprintf("⚠ Not a PDF file: `%s`. Use /pdf with .pdf files only.", ext)
	}

	// Check file size (max 50MB for PDF).
	if info.Size() > 50*1024*1024 {
		return "⚠ PDF too large (max 50 MB)."
	}

	encoded, err := multimodal.RenderPDFPageToBase64(absPath, 1, 150)
	if err != nil {
		return fmt.Sprintf("⚠ PDF render error: %s", err)
	}

	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("📄 Queued `%s` (Page 1) (%d KB). Send your next message to analyze it.\n"+
		"⚠ Requires a vision-capable model (e.g. Gemma4).",
		filepath.Base(absPath), len(encoded)/1024)
}
