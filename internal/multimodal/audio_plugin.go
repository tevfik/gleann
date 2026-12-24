// Package multimodal — audio plugin client (Bug #1).
//
// Routes audio files to an external transcription service that exposes
// the standard Gleann plugin contract:
//
//	POST /convert (multipart file=<audio>) → { "markdown": "<transcript>" }
//
// This matches the gleann-plugin-sound API so installing the whisper.cpp
// plugin transparently enables high-quality multilingual transcription
// without code changes.
package multimodal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// minTranscriptionTimeout is how long one recording may take at least;
// transcription is CPU-bound and takes minutes for a long one.
const minTranscriptionTimeout = 10 * time.Minute

// transcriptionTimeout returns how long to wait for one transcript: what the
// plugin declares in /health (plus a margin, so that the plugin's own error
// arrives instead of a dropped call) when that is more than the minimum.
func transcriptionTimeout(pluginURL string) time.Duration {
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(strings.TrimRight(pluginURL, "/") + "/health")
	if err != nil {
		return minTranscriptionTimeout
	}
	defer resp.Body.Close()
	var h struct {
		Timeout int `json:"timeout"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&h) != nil || h.Timeout <= 0 || h.Timeout > 24*3600 {
		return minTranscriptionTimeout
	}
	return max(minTranscriptionTimeout, time.Duration(h.Timeout)*time.Second+30*time.Second)
}

// transcribeViaPlugin uploads an audio file to a plugin's /convert
// endpoint and returns the transcript. A failure of the plugin is a
// *gleann.PluginStatusError, so a caller can tell a refused file from a plugin
// that does not work.
func transcribeViaPlugin(pluginURL, path, language string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open audio: %w", err)
	}
	defer f.Close()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", filepath.Base(path))
	if err != nil {
		return "", fmt.Errorf("create form file: %w", err)
	}
	if _, err := io.Copy(part, f); err != nil {
		return "", fmt.Errorf("copy audio: %w", err)
	}
	if language != "" {
		// Optional: a plugin that does not know the field ignores it.
		if err := writer.WriteField("language", language); err != nil {
			return "", fmt.Errorf("write language field: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("close writer: %w", err)
	}

	url := strings.TrimRight(pluginURL, "/") + "/convert"
	req, err := http.NewRequest(http.MethodPost, url, body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if tok := os.Getenv("GLEANN_AUDIO_PLUGIN_TOKEN"); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	client := &http.Client{Timeout: transcriptionTimeout(pluginURL), CheckRedirect: gleann.NoPluginRedirect}
	resp, err := client.Do(req)
	if err != nil {
		if gleann.IsTransportError(err) {
			// The plugin is down, died or took too long: a caller can retry.
			return "", fmt.Errorf("plugin call: %w", gleann.NewPluginUnavailableError("audio", "did not answer: "+gleann.TransportReason(err), err))
		}
		return "", fmt.Errorf("plugin call: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		// Not a transcript: a plugin that died while answering.
		return "", fmt.Errorf("read plugin response: %w", gleann.NewPluginUnavailableError("audio", "dropped the connection: "+gleann.TransportReason(err), err))
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadRequest && language != "" {
			// A plugin that does not know a language answers 400: name the
			// setting that was sent, the plugin's own message says which code.
			return "", fmt.Errorf("plugin rejected audio_language %q (400): %s", language, strings.TrimSpace(string(respBody)))
		}
		return "", gleann.NewPluginStatusError("audio", resp.StatusCode, string(respBody))
	}

	var parsed struct {
		SchemaVersion int    `json:"schema_version"`
		Markdown      string `json:"markdown"`
		Text          string `json:"text"`
		Transcript    string `json:"transcript"` // alternate field name
		Language      string `json:"language"`
		Segments      []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Text  string  `json:"text"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		// Some plugins return plain text — accept that gracefully.
		return strings.TrimSpace(string(respBody)), nil
	}
	// Prefer markdown (preserves timestamps) → text → transcript → empty.
	if parsed.Markdown != "" {
		return parsed.Markdown, nil
	}
	if parsed.Text != "" {
		return parsed.Text, nil
	}
	if parsed.Transcript != "" {
		return parsed.Transcript, nil
	}
	return strings.TrimSpace(string(respBody)), nil
}
