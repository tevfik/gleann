package multimodal

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDetectCapabilities_KnownModels(t *testing.T) {
	// Without an actual Ollama server, test the heuristic detection.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"modelfile": "",
			"details": map[string]interface{}{
				"families":       []string{"gemma"},
				"parameter_size": "4B",
			},
		})
	}))
	defer srv.Close()

	caps := DetectCapabilities(srv.URL, "gemma4:e4b")
	if !caps.Vision {
		t.Error("expected gemma4 to have vision")
	}
	if !caps.Audio {
		t.Error("expected gemma4 to have audio")
	}
	if !caps.Multimodal {
		t.Error("expected gemma4 to be multimodal")
	}
}

func TestDetectCapabilities_NonMultimodal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"modelfile": "",
			"details": map[string]interface{}{
				"families":       []string{"llama"},
				"parameter_size": "3B",
			},
		})
	}))
	defer srv.Close()

	caps := DetectCapabilities(srv.URL, "llama3.2:3b")
	if caps.Multimodal {
		t.Error("llama3.2 should NOT be multimodal")
	}
}

func TestDetectCapabilities_Unreachable(t *testing.T) {
	caps := DetectCapabilities("http://localhost:19999", "gemma4:e4b")
	// Should still detect via heuristic.
	if !caps.Multimodal {
		t.Error("expected gemma4 heuristic to set multimodal even when offline")
	}
}

func TestDescriptionPrompt(t *testing.T) {
	p := descriptionPrompt(MediaTypeImage, "chart.png")
	if p == "" {
		t.Error("expected non-empty prompt for image")
	}
	p = descriptionPrompt(MediaTypeAudio, "meeting.mp3")
	if p == "" {
		t.Error("expected non-empty prompt for audio")
	}
}

func TestNewProcessor(t *testing.T) {
	p := NewProcessor("http://localhost:11434", "gemma4:e4b")
	if p.Model != "gemma4:e4b" {
		t.Errorf("expected model gemma4:e4b, got %s", p.Model)
	}
	if p.OllamaHost != "http://localhost:11434" {
		t.Errorf("unexpected host: %s", p.OllamaHost)
	}
}

func TestNewProcessor_EnvVar(t *testing.T) {
	t.Setenv("GLEANN_MULTIMODAL_MODEL", "qwen3-vl:latest")
	p := NewProcessor("", "")
	if p.Model != "qwen3-vl:latest" {
		t.Errorf("expected GLEANN_MULTIMODAL_MODEL, got %s", p.Model)
	}
}

func TestCanProcess(t *testing.T) {
	p := NewProcessor("", "gemma4:e4b")
	if !p.CanProcess("photo.png") {
		t.Error("expected CanProcess=true for png with model set")
	}
	if p.CanProcess("readme.md") {
		t.Error("expected CanProcess=false for md")
	}

	pNoModel := NewProcessor("", "")
	if pNoModel.CanProcess("photo.png") {
		t.Error("expected CanProcess=false when no model set")
	}
}

func TestAutoDetectModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"models": []map[string]string{
				{"name": "llama3:8b"},
				{"name": "bge-m3:latest"},
				{"name": "gemma4:e4b"},
			},
		})
	}))
	defer srv.Close()

	model := AutoDetectModel(srv.URL)
	if model != "gemma4:e4b" {
		t.Errorf("expected gemma4:e4b, got %s", model)
	}
}

func TestAutoDetectModel_NoMultimodal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"models": []map[string]string{
				{"name": "llama3:8b"},
				{"name": "bge-m3:latest"},
			},
		})
	}))
	defer srv.Close()

	model := AutoDetectModel(srv.URL)
	if model != "" {
		t.Errorf("expected empty string when no multimodal model, got %s", model)
	}
}

func TestAutoDetectModel_Unreachable(t *testing.T) {
	model := AutoDetectModel("http://localhost:19999")
	if model != "" {
		t.Errorf("expected empty string, got %s", model)
	}
}

func TestProcessFile_NoModel(t *testing.T) {
	p := NewProcessor("", "")
	result := p.ProcessFile("photo.png")
	if result.Error == nil {
		t.Error("expected error when no model configured")
	}
}

// descriptionPrompt is the English prompt of Processor.descriptionPrompt.
func descriptionPrompt(mt MediaType, filename string) string {
	return (&Processor{Lang: "en"}).descriptionPrompt(mt, filename)
}

// ── DetectMediaType deeper branches ───────────────────────────

func TestDetectMediaType(t *testing.T) {
	tests := []struct {
		path string
		want MediaType
	}{
		{"photo.png", MediaTypeImage},
		{"photo.jpg", MediaTypeImage},
		{"photo.jpeg", MediaTypeImage},
		{"photo.gif", MediaTypeImage},
		{"photo.webp", MediaTypeImage},
		{"photo.bmp", MediaTypeImage},
		{"photo.tiff", MediaTypeImage},
		{"photo.svg", MediaTypeImage},
		{"song.mp3", MediaTypeAudio},
		{"song.wav", MediaTypeAudio},
		{"song.flac", MediaTypeAudio},
		{"song.ogg", MediaTypeAudio},
		{"song.m4a", MediaTypeAudio},
		{"song.aac", MediaTypeAudio},
		{"song.wma", MediaTypeAudio},
		{"song.opus", MediaTypeAudio},
		{"clip.mp4", MediaTypeVideo},
		{"clip.avi", MediaTypeVideo},
		{"clip.mkv", MediaTypeVideo},
		{"clip.mov", MediaTypeVideo},
		{"clip.webm", MediaTypeVideo},
		{"clip.flv", MediaTypeVideo},
		{"clip.wmv", MediaTypeVideo},
		{"doc.pdf", MediaTypeUnknown},
		{"readme.md", MediaTypeUnknown},
		{"noext", MediaTypeUnknown},
		{"photo.JPG", MediaTypeImage},
		{"song.WAV", MediaTypeAudio},
		{"video.MKV", MediaTypeVideo},
		{"", MediaTypeUnknown},
	}
	for _, tt := range tests {
		got := DetectMediaType(tt.path)
		if got != tt.want {
			t.Errorf("DetectMediaType(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

// ── IsMultimodal deeper branches ──────────────────────────────

func TestIsMultimodal(t *testing.T) {
	if !IsMultimodal("test.png") {
		t.Fatal("image should be multimodal")
	}
	if !IsMultimodal("test.mp3") {
		t.Fatal("audio should be multimodal")
	}
	if !IsMultimodal("test.mp4") {
		t.Fatal("video should be multimodal")
	}
	if IsMultimodal("test.txt") {
		t.Fatal("text should not be multimodal")
	}
}

// ── MediaType constants ───────────────────────────────────────

func TestMediaTypeStrings(t *testing.T) {
	if MediaTypeUnknown != 0 {
		t.Fatal("unexpected")
	}
	if MediaTypeImage != 1 {
		t.Fatal("unexpected")
	}
	if MediaTypeAudio != 2 {
		t.Fatal("unexpected")
	}
	if MediaTypeVideo != 3 {
		t.Fatal("unexpected")
	}
}

// ── applyModelHeuristics ──────────────────────────────────────

func TestApplyModelHeuristics_Llava(t *testing.T) {
	caps := &ModelCapabilities{Name: "llava:latest"}
	applyModelHeuristics(caps)
	if !caps.Vision {
		t.Error("expected Vision=true for llava")
	}
	if !caps.Multimodal {
		t.Error("expected Multimodal=true for llava")
	}
}

func TestApplyModelHeuristics_Gemma4(t *testing.T) {
	caps := &ModelCapabilities{Name: "gemma4:27b"}
	applyModelHeuristics(caps)
	if !caps.Vision {
		t.Error("expected Vision=true for gemma4")
	}
	if !caps.Audio {
		t.Error("expected Audio=true for gemma4")
	}
	if !caps.Multimodal {
		t.Error("expected Multimodal=true for gemma4")
	}
}

func TestApplyModelHeuristics_QwenVL(t *testing.T) {
	caps := &ModelCapabilities{Name: "qwen2.5-vl:7b"}
	applyModelHeuristics(caps)
	if !caps.Vision {
		t.Error("expected Vision=true for qwen2.5-vl")
	}
	if !caps.Multimodal {
		t.Error("expected Multimodal=true for qwen2.5-vl")
	}
}

func TestApplyModelHeuristics_Qwen3VL(t *testing.T) {
	caps := &ModelCapabilities{Name: "qwen3-vl:4b"}
	applyModelHeuristics(caps)
	if !caps.Vision {
		t.Error("expected Vision=true for qwen3-vl")
	}
}

func TestApplyModelHeuristics_MiniCPMV(t *testing.T) {
	caps := &ModelCapabilities{Name: "minicpm-v:latest"}
	applyModelHeuristics(caps)
	if !caps.Vision {
		t.Error("expected Vision=true for minicpm-v")
	}
}

func TestApplyModelHeuristics_Moondream(t *testing.T) {
	caps := &ModelCapabilities{Name: "moondream:1.8b"}
	applyModelHeuristics(caps)
	if !caps.Vision {
		t.Error("expected Vision=true for moondream")
	}
}

func TestApplyModelHeuristics_Bakllava(t *testing.T) {
	caps := &ModelCapabilities{Name: "bakllava:7b"}
	applyModelHeuristics(caps)
	if !caps.Vision {
		t.Error("expected Vision=true for bakllava")
	}
}

func TestApplyModelHeuristics_NonMultimodal(t *testing.T) {
	caps := &ModelCapabilities{Name: "llama3:8b"}
	applyModelHeuristics(caps)
	if caps.Vision {
		t.Error("expected Vision=false for llama3")
	}
	if caps.Audio {
		t.Error("expected Audio=false for llama3")
	}
	if caps.Multimodal {
		t.Error("expected Multimodal=false for llama3")
	}
}

func TestApplyModelHeuristics_AlreadyHasVision(t *testing.T) {
	caps := &ModelCapabilities{Name: "custom-model", Vision: true}
	applyModelHeuristics(caps)
	if !caps.Multimodal {
		t.Error("expected Multimodal=true when Vision is already true")
	}
}

// ── CanProcess ────────────────────────────────────────────────

func TestCanProcess_NoModel(t *testing.T) {
	p := &Processor{Model: ""}
	if p.CanProcess("photo.jpg") {
		t.Error("expected false when model is empty")
	}
}

func TestCanProcess_NonMultimodal(t *testing.T) {
	p := &Processor{Model: "llava"}
	if p.CanProcess("readme.txt") {
		t.Error("expected false for non-multimodal file")
	}
}

func TestCanProcess_Valid(t *testing.T) {
	p := &Processor{Model: "llava"}
	if !p.CanProcess("photo.jpg") {
		t.Error("expected true for image file with model set")
	}
}

func TestCanProcess_AudioValid(t *testing.T) {
	p := &Processor{Model: "gemma4"}
	if !p.CanProcess("speech.mp3") {
		t.Error("expected true for audio file with model set")
	}
}
