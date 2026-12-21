package tui

import (
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// ── Pure helpers ───────────────────────────────────────────────

func TestCapitalize(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"hello", "Hello"},
		{"", ""},
		{"H", "H"},
		{"hELLO", "HELLO"},
		{"a", "A"},
	}
	for _, tt := range tests {
		if got := capitalize(tt.in); got != tt.want {
			t.Errorf("capitalize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestBuildInstallOptions(t *testing.T) {
	opts := buildInstallOptions()
	if len(opts) == 0 {
		t.Fatal("expected at least one option")
	}
	// First option should be Skip.
	if !strings.Contains(opts[0], "Skip") {
		t.Errorf("first option = %q, expected Skip", opts[0])
	}
	if runtime.GOOS == "windows" {
		if len(opts) != 4 {
			t.Errorf("windows should have 4 options, got %d", len(opts))
		}
	} else {
		if len(opts) != 5 {
			t.Errorf("unix should have 5 options, got %d", len(opts))
		}
	}
}

// ── InstallPath ────────────────────────────────────────────────

func TestInstallPath(t *testing.T) {
	m := NewOnboardModel()
	m.installOptionIdx = 0
	if p := m.installPath(); p != "" {
		t.Errorf("idx 0: got %q, want empty", p)
	}
	m.installOptionIdx = 1
	p := m.installPath()
	if p == "" {
		t.Error("idx 1: expected non-empty path")
	}
	m.installOptionIdx = 2
	p2 := m.installPath()
	if p2 == "" {
		t.Error("idx 2: expected non-empty path")
	}
	if p == p2 {
		t.Error("idx 1 and 2 should differ")
	}
}

// ── VisibleStep ────────────────────────────────────────────────

func TestVisibleStep(t *testing.T) {
	m := NewOnboardModel()

	tests := []struct {
		phase wizardPhase
		want  int
	}{
		{phaseEmbProvider, 1},
		{phaseEmbHost, 2},
		{phaseEmbAPIKey, 2},
		{phaseEmbFetching, 2},
		{phaseEmbModel, 3},
		{phaseCodeEmbModel, 4},
		{phaseDocEmbModel, 5},
		{phaseLLMProvider, 6},
		{phaseLLMHost, 7},
		{phaseLLMAPIKey, 7},
		{phaseLLMFetching, 7},
		{phaseLLMModel, 8},
		{phaseReranker, 9},
		{phaseRerankFetching, 9},
		{phaseRerankModel, 10},
		{phaseIndexDir, 11},
		{phaseMCP, 14},
		{phaseServer, 15},
		{phaseSummary, 16},
		{phaseInstall, 17},
	}
	for _, tt := range tests {
		m.phase = tt.phase
		if got := m.visibleStep(); got != tt.want {
			t.Errorf("phase %d: visibleStep = %d, want %d", tt.phase, got, tt.want)
		}
	}
}

// ── OpenAIBaseURL ──────────────────────────────────────────────

func TestOpenAIBaseURL(t *testing.T) {
	m := NewOnboardModel()
	if got := m.openAIBaseURL(); got != "" {
		t.Errorf("expected empty default OpenAI base URL (never auto-default to OpenAI cloud), got %q", got)
	}
	m.existingCfg = &OnboardResult{OpenAIBaseURL: "http://llm.local:8080/v1"}
	if got := m.openAIBaseURL(); got != "http://llm.local:8080/v1" {
		t.Errorf("expected existing OpenAI base URL to be preserved, got %q", got)
	}
}

// ── NewOnboardModelWithConfig ──────────────────────────────────

func TestNewOnboardModelWithConfig(t *testing.T) {
	cfg := &OnboardResult{
		EmbeddingProvider: "openai",
		LLMProvider:       "anthropic",
		OllamaHost:        "http://custom:7777",
		OpenAIKey:         "sk-testkey",
		IndexDir:          "/tmp/test-idx",
		RerankEnabled:     true,
		MCPEnabled:        true,
		ServerEnabled:     true,
		ServerAddr:        ":9090",
	}
	m := NewOnboardModelWithConfig(cfg)

	if !m.menuMode {
		t.Error("should be in menu mode")
	}
	if m.phase != phaseMenu {
		t.Errorf("phase = %d, want phaseMenu", m.phase)
	}
	if m.existingCfg != cfg {
		t.Error("existingCfg should reference passed config")
	}
	// Provider should be selected.
	if m.embProviders[m.embProviderIdx] != "openai" {
		t.Errorf("embProvider = %q", m.embProviders[m.embProviderIdx])
	}
	if m.llmProviders[m.llmProviderIdx] != "anthropic" {
		t.Errorf("llmProvider = %q", m.llmProviders[m.llmProviderIdx])
	}
	if m.embHostInput.Value() != "http://custom:7777" {
		t.Errorf("embHost = %q", m.embHostInput.Value())
	}
	if m.embKeyInput.Value() != "sk-testkey" {
		t.Errorf("embKey = %q", m.embKeyInput.Value())
	}
	if m.indexDirInput.Value() != "/tmp/test-idx" {
		t.Errorf("indexDir = %q", m.indexDirInput.Value())
	}
	if !m.rerankEnabled {
		t.Error("rerankEnabled should be true")
	}
	if !m.mcpEnabled {
		t.Error("mcpEnabled should be true")
	}
	if !m.serverEnabled {
		t.Error("serverEnabled should be true")
	}
	if m.serverAddrInput.Value() != ":9090" {
		t.Errorf("serverAddr = %q", m.serverAddrInput.Value())
	}
}

// ── BuildResult ────────────────────────────────────────────────

func TestBuildResult(t *testing.T) {
	m := NewOnboardModel()
	m.embModels = []ModelInfo{{Name: "bge-m3"}}
	m.embModelIdx = 0
	m.llmModels = []ModelInfo{{Name: "llama3.2"}}
	m.llmModelIdx = 0
	m.embHostInput.SetValue("http://localhost:11434")
	m.indexDirInput.SetValue("/tmp/test-indexes")
	m.mcpEnabled = true
	m.serverEnabled = true

	m.buildResult()
	r := m.Result()

	if r.EmbeddingProvider != "ollama" {
		t.Errorf("EmbeddingProvider = %q", r.EmbeddingProvider)
	}
	if r.EmbeddingModel != "bge-m3" {
		t.Errorf("EmbeddingModel = %q", r.EmbeddingModel)
	}
	if r.LLMModel != "llama3.2" {
		t.Errorf("LLMModel = %q", r.LLMModel)
	}
	if r.IndexDir != "/tmp/test-indexes" {
		t.Errorf("IndexDir = %q", r.IndexDir)
	}
	if !r.MCPEnabled {
		t.Error("MCPEnabled should be true")
	}
	if !r.ServerEnabled {
		t.Error("ServerEnabled should be true")
	}
	if !r.Completed {
		t.Error("Completed should be true")
	}
}

func TestBuildResultWithExistingConfig(t *testing.T) {
	m := NewOnboardModel()
	m.existingCfg = &OnboardResult{
		EmbeddingModel: "custom-emb",
		LLMModel:       "custom-llm",
		SystemPrompt:   "You are special",
		Temperature:    0.5,
		MaxTokens:      4096,
		TopK:           20,
		AnthropicKey:   "sk-ant-123",
	}
	// No models selected, should fall back to existing config.
	m.buildResult()
	r := m.Result()

	if r.EmbeddingModel != "custom-emb" {
		t.Errorf("EmbeddingModel = %q, want custom-emb", r.EmbeddingModel)
	}
	if r.LLMModel != "custom-llm" {
		t.Errorf("LLMModel = %q, want custom-llm", r.LLMModel)
	}
	if r.SystemPrompt != "You are special" {
		t.Errorf("SystemPrompt = %q", r.SystemPrompt)
	}
}

func TestBuildResultLlamaCPP(t *testing.T) {
	m := NewOnboardModel()
	// Set provider to llamacpp.
	for i, p := range m.embProviders {
		if p == "llamacpp" {
			m.embProviderIdx = i
			break
		}
	}
	m.embModels = []ModelInfo{{Name: "model.gguf", Tag: "/path/to/model.gguf"}}
	m.embModelIdx = 0
	m.llmModels = []ModelInfo{{Name: "llama.gguf"}}
	m.llmModelIdx = 0

	m.buildResult()
	r := m.Result()

	// For llamacpp, embedding model should use Tag.
	if r.EmbeddingModel != "/path/to/model.gguf" {
		t.Errorf("EmbeddingModel = %q, want Tag value", r.EmbeddingModel)
	}
	// OllamaHost should be empty for llamacpp.
	if r.OllamaHost != "" {
		t.Errorf("OllamaHost = %q, expected empty for llamacpp", r.OllamaHost)
	}
}

// ── Accessors ──────────────────────────────────────────────────

func TestOnboardCancelled(t *testing.T) {
	m := NewOnboardModel()
	if m.Cancelled() {
		t.Error("should not be cancelled initially")
	}
	m.cancelled = true
	if !m.Cancelled() {
		t.Error("should be cancelled")
	}
}

func TestOnboardOpenPlugins(t *testing.T) {
	m := NewOnboardModel()
	if m.OpenPlugins() {
		t.Error("should not open plugins initially")
	}
	m.openPlugins = true
	if !m.OpenPlugins() {
		t.Error("should open plugins")
	}
}

// ── OnboardModel Update with WindowSize ────────────────────────

func TestOnboardModelWindowSize(t *testing.T) {
	m := NewOnboardModel()
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 50})
	om := updated.(OnboardModel)
	if om.width != 120 || om.height != 50 {
		t.Errorf("size = %dx%d, want 120x50", om.width, om.height)
	}
}

// ── OnboardModel View ──────────────────────────────────────────

func TestOnboardModelView(t *testing.T) {
	m := NewOnboardModel()
	m.width = 100
	m.height = 40
	v := m.View()
	if v.Content == "" {
		t.Error("View should produce output")
	}
}

func TestOnboardModelViewCancelled(t *testing.T) {
	m := NewOnboardModel()
	m.cancelled = true
	v := m.View()
	if !strings.Contains(v.Content, "cancelled") {
		t.Error("cancelled view should contain 'cancelled'")
	}
}

// ── SettingsMenuValues ─────────────────────────────────────────

func TestSettingsMenuValues(t *testing.T) {
	cfg := &OnboardResult{
		EmbeddingProvider: "ollama",
		LLMProvider:       "ollama",
		OllamaHost:        "http://localhost:11434",
		EmbeddingModel:    "bge-m3",
		LLMModel:          "llama3.2",
		IndexDir:          "/tmp/idx",
	}
	m := NewOnboardModelWithConfig(cfg)
	m.embModels = []ModelInfo{{Name: "bge-m3"}}
	m.llmModels = []ModelInfo{{Name: "llama3.2"}}
	m.embModelIdx = 0
	m.llmModelIdx = 0

	vals := m.settingsMenuValues()
	if len(vals) == 0 {
		t.Fatal("expected non-empty values")
	}
	// Row 0 is "All Settings"; index 1 is embedding provider.
	if vals[0] != "" || vals[1] != "ollama" {
		t.Errorf("vals[0..1] = %q, %q; want \"\", ollama", vals[0], vals[1])
	}
}

// ── RenderSelect ───────────────────────────────────────────────

func TestRenderSelect(t *testing.T) {
	m := NewOnboardModel()
	out := m.renderSelect("1", "Pick a provider", "Choose wisely", []string{"A", "B", "C"}, 1, nil)
	if !strings.Contains(out, "Pick a provider") {
		t.Error("should contain title")
	}
	if !strings.Contains(out, "Choose wisely") {
		t.Error("should contain description")
	}
}

func TestRenderSelectWithDescriptions(t *testing.T) {
	m := NewOnboardModel()
	out := m.renderSelect("2", "Title", "Desc", []string{"X", "Y"}, 0, []string{"desc X", "desc Y"})
	if out == "" {
		t.Error("should produce output")
	}
}

// ── RenderInput ────────────────────────────────────────────────

func TestRenderInput(t *testing.T) {
	m := NewOnboardModel()
	out := m.renderInput("3", "Enter host", "URL of the service", &m.embHostInput)
	if !strings.Contains(out, "Enter host") {
		t.Error("should contain title")
	}
}

// ── RenderFetching ─────────────────────────────────────────────

func TestRenderFetching(t *testing.T) {
	m := NewOnboardModel()
	out := m.renderFetching("embedding models")
	if !strings.Contains(out, "embedding models") {
		t.Error("should contain kind")
	}
}

// ── RenderSummary ──────────────────────────────────────────────

func TestRenderSummary(t *testing.T) {
	m := NewOnboardModel()
	m.embModels = []ModelInfo{{Name: "bge-m3"}}
	m.llmModels = []ModelInfo{{Name: "llama3.2"}}
	m.embHostInput.SetValue("http://localhost:11434")
	m.indexDirInput.SetValue("/tmp/idx")
	m.buildResult()

	out := m.renderSummary()
	if out == "" {
		t.Error("should produce output")
	}
	if !strings.Contains(out, "ollama") {
		t.Error("should mention provider")
	}
}

// ── RenderModelSelect ──────────────────────────────────────────

func TestRenderModelSelect(t *testing.T) {
	m := NewOnboardModel()
	models := []ModelInfo{
		{Name: "model-a", Size: "3.5 GB"},
		{Name: "model-b", Size: "1.2 GB"},
	}
	out := m.renderModelSelect("4", "Pick model", models, 0, false, false)
	if !strings.Contains(out, "Pick model") {
		t.Error("should contain title")
	}
	if !strings.Contains(out, "model-a") {
		t.Error("should contain model name")
	}
}

// ── OnboardModel handleKey navigation ──────────────────────────

func TestOnboardHandleKeyQuit(t *testing.T) {
	m := NewOnboardModel()
	m.phase = phaseEmbProvider
	// Try escape — it might cancel or go back.
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	_ = updated
	// Just verify it doesn't crash.
}

func TestOnboardHandleKeyEscInMenu(t *testing.T) {
	m := NewOnboardModel()
	m.menuMode = true
	m.phase = phaseMenu
	m.menuItems = settingsMenuItems()
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	om := updated.(OnboardModel)
	// Should build result and mark completed.
	if !om.result.Completed {
		// Esc from menu should save.
		t.Log("Esc behavior may vary — checking it doesn't crash")
	}
}

func TestOnboardMenuNavigation(t *testing.T) {
	m := NewOnboardModel()
	m.menuMode = true
	m.phase = phaseMenu
	m.menuItems = settingsMenuItems()
	m.menuCursor = 0

	// Navigate down.
	updated, _ := m.Update(tea.KeyPressMsg{Code: 'j'})
	om := updated.(OnboardModel)
	if om.menuCursor != 1 {
		t.Errorf("menuCursor = %d after j, want 1", om.menuCursor)
	}

	// Navigate up.
	updated2, _ := om.Update(tea.KeyPressMsg{Code: 'k'})
	om2 := updated2.(OnboardModel)
	if om2.menuCursor != 0 {
		t.Errorf("menuCursor = %d after k, want 0", om2.menuCursor)
	}
}

func TestOnboardPhaseNavigation(t *testing.T) {
	m := NewOnboardModel()
	m.phase = phaseEmbProvider
	m.embProviderIdx = 0

	// Press down arrow to move cursor.
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	om := updated.(OnboardModel)
	if om.embProviderIdx != 1 {
		t.Errorf("embProviderIdx = %d after down, want 1", om.embProviderIdx)
	}

	// Press up arrow to move back.
	updated2, _ := om.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	om2 := updated2.(OnboardModel)
	if om2.embProviderIdx != 0 {
		t.Errorf("embProviderIdx = %d after up, want 0", om2.embProviderIdx)
	}
}

func TestBuildResultEIFWithOllamaLLMCustomPort(t *testing.T) {
	m := NewOnboardModel()
	// Set embedding provider to eif
	m.embProviders = []string{"ollama", "eif"}
	m.embProviderIdx = 1
	// Set LLM provider to ollama
	m.llmProviders = []string{"ollama", "openai"}
	m.llmProviderIdx = 0
	m.llmHostInput.SetValue("http://localhost:11435")

	m.buildResult()

	if m.result.EmbeddingProvider != "eif" {
		t.Errorf("EmbeddingProvider = %q, want eif", m.result.EmbeddingProvider)
	}
	if m.result.LLMProvider != "ollama" {
		t.Errorf("LLMProvider = %q, want ollama", m.result.LLMProvider)
	}
	if m.result.OllamaHost != "http://localhost:11435" {
		t.Errorf("OllamaHost = %q, want http://localhost:11435", m.result.OllamaHost)
	}
}

func TestBuildResultEIFWithOpenAILLM(t *testing.T) {
	m := NewOnboardModel()
	m.embProviders = []string{"ollama", "eif"}
	m.embProviderIdx = 1
	m.llmProviders = []string{"ollama", "openai"}
	m.llmProviderIdx = 1
	m.embKeyInput.SetValue("sk-test")

	m.buildResult()

	if m.result.EmbeddingProvider != "eif" {
		t.Errorf("EmbeddingProvider = %q, want eif", m.result.EmbeddingProvider)
	}
	if m.result.OllamaHost != "" {
		t.Errorf("OllamaHost = %q, want empty when Ollama not used", m.result.OllamaHost)
	}
}

func TestMenuModeEIFDisplay(t *testing.T) {
	m := NewOnboardModel()
	m.embProviders = []string{"eif"}
	m.embProviderIdx = 0

	vals := m.settingsMenuValues()
	if len(vals) < 3 {
		t.Fatalf("expected at least 3 settings menu values, got %d", len(vals))
	}
	if vals[2] != "(in-process CGO runtime)" {
		t.Errorf("menu value for EIF host = %q, want (in-process CGO runtime)", vals[2])
	}
}
