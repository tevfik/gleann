// Package tui provides the interactive terminal user interface for gleann.
package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/gleann/internal/backend/llamacpp"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"

	// Register HNSW backend.
	_ "github.com/tevfik/gleann/pkg/backends"
)

// runProgram runs one screen to completion and returns its final model.
// Tests replace it to drive the screen sequence without a terminal.
var runProgram = func(m tea.Model) (tea.Model, error) {
	_, release := holdLog()
	defer release()
	return tea.NewProgram(m).Run()
}

// Run starts the interactive TUI application loop.
// It shows the home screen and routes to sub-screens.
func Run() error {
	for {
		// ── Home screen ──
		result, err := runProgram(NewHomeModel())
		if err != nil {
			return fmt.Errorf("home screen: %w", err)
		}
		h := result.(HomeModel)
		if h.Quitting() {
			return nil
		}

		switch h.Chosen() {
		case ScreenOnboard:
			if err := runOnboard(); err != nil {
				return err
			}
		case ScreenChat:
			if err := runChatFlow(); err != nil {
				return err
			}
		case ScreenIndexes:
			if err := runIndexManage(); err != nil {
				return err
			}
		case ScreenPlugins:
			if err := runPlugins(); err != nil {
				return err
			}
		case ScreenUpdate:
			runUpdate()
		}
	}
}

func runUpdate() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return
	}
	cmd := exec.Command(exe, "update")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	_ = cmd.Run()
	fmt.Println("\nPress enter to return to menu...")
	buf := make([]byte, 1)
	_, _ = os.Stdin.Read(buf)
}

// RunOnboardWithPlugins runs the onboarding wizard and also returns whether
// the user chose "Manage Plugins" from the settings menu.
func RunOnboardWithPlugins() (*OnboardResult, bool, error) {
	ob, err := runSetupScreens()
	if err != nil {
		return nil, false, err
	}
	if ob.Cancelled() {
		return nil, false, nil
	}
	r := ob.Result()
	return &r, ob.OpenPlugins(), nil
}

// runSetupScreens shows the wizard or, for an existing configuration, the
// settings menu, until it is left. "All Settings" opens the settings screen
// and comes back to the menu.
func runSetupScreens() (OnboardModel, error) {
	for {
		var m OnboardModel
		if cfg := LoadSavedConfig(); cfg != nil && cfg.Completed {
			m = NewOnboardModelWithConfig(cfg)
		} else {
			m = NewOnboardModel()
		}
		result, err := runProgram(m)
		if err != nil {
			return m, fmt.Errorf("onboard: %w", err)
		}
		ob := result.(OnboardModel)
		if ob.Cancelled() || !ob.OpenSettings() {
			return ob, nil
		}
		// "All Settings": the registry screen saves every change itself.
		if r := ob.Result(); r.Completed {
			if err := SaveSetup(r); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: could not save config: %v\n", err)
			}
		}
		if err := RunSettings(); err != nil {
			return ob, err
		}
	}
}

// RunPlugins launches the plugin management screen standalone.
func RunPlugins() error {
	return runPlugins()
}

// UseClassicUI switches RunChat back to the original chat interface
// (--classic, or GLEANN_CHAT_UI=classic). The agenttui interface is the default.
var UseClassicUI bool

// RunChat runs the chat TUI standalone for a given index.
func RunChat(chat *gleann.LeannChat, indexName, modelName string) error {
	if !UseClassicUI && os.Getenv("GLEANN_CHAT_UI") != "classic" {
		return RunAgentChat(chat, indexName, modelName)
	}
	cm := NewChatModel(chat, indexName, modelName)
	finalModel, err := runProgram(cm)
	if fm, ok := finalModel.(ChatModel); ok && fm.cancelScript != nil {
		fm.cancelScript() // quit during /script
	}
	if fm, ok := finalModel.(ChatModel); ok && fm.cancelAnswer != nil {
		fm.cancelAnswer() // quit during an answer
	}

	// End memory session (promote short-term → medium-term) on the model's own manager.
	if fm, ok := finalModel.(ChatModel); ok && fm.memoryMgr != nil {
		_ = fm.memoryMgr.EndSession()
		fm.memoryMgr.Close()
	} else if cm.memoryMgr != nil {
		_ = cm.memoryMgr.EndSession()
		cm.memoryMgr.Close()
	}

	cm.transcript.report() // shared by all value copies of the model
	return err
}

// --- internal multi-screen orchestration ---

func runOnboard() error {
	ob, err := runSetupScreens()
	if err != nil {
		return err
	}
	if ob.Cancelled() {
		return nil // go back to home
	}

	// If the user chose "Manage Plugins", launch the plugin screen, then come
	// back to the settings it was opened from.
	if ob.OpenPlugins() {
		r := ob.Result()
		if r.Completed {
			if err := SaveSetup(r); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: could not save config: %v\n", err)
			}
		}
		if err := runPlugins(); err != nil {
			return err
		}
		return runOnboard()
	}

	r := ob.Result()
	if r.Uninstall {
		RunInstall(&r)
		fmt.Println("\nPress Enter to return to main menu...")
		fmt.Scanln()
		return nil
	}

	if r.Completed {
		// Save config to ~/.gleann/config.json
		if err := SaveSetup(r); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save config: %v\n", err)
		}
		if p := SetupProblem(r); p != "" && !ob.menuMode {
			fmt.Printf("⚠ %s\n\nPress Enter to return to main menu...\n", strings.TrimSpace(p))
			fmt.Scanln()
		}
		// "(Download) …" choices: fetch them now, in the terminal.
		if downloadChosenModels(context.Background(), r, os.Stdout) && r.InstallPath == "" {
			fmt.Println("\nPress Enter to return to main menu...")
			fmt.Scanln()
		}
		if r.InstallPath != "" {
			RunInstall(&r)
			fmt.Println("\nPress Enter to return to main menu...")
			fmt.Scanln()
		}
	}
	return nil
}

// PickIndex shows the index picker. ok is false when the user left it; name is
// "" when the user chose to chat without an index.
func PickIndex(indexDir string) (name string, ok bool, err error) {
	result, err := runProgram(NewIndexListModel(indexDir))
	if err != nil {
		return "", false, fmt.Errorf("index list: %w", err)
	}
	il := result.(IndexListModel)
	return il.Selected(), !il.Quitting(), nil
}

func runIndexManage() error {
	cfg := loadConfig()
	_, err := runProgram(NewIndexManageModel(cfg.IndexDir))
	if err != nil {
		return fmt.Errorf("index manager: %w", err)
	}
	return nil
}

func runPlugins() error {
	_, err := runProgram(NewPluginModel())
	if err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	return nil
}

func runChatFlow() error {
	// Load config.
	cfg := loadConfig()

	// Pick an index.
	indexName, ok, err := PickIndex(cfg.IndexDir)
	if err != nil {
		return err
	}
	if !ok {
		return nil // esc/q → go back
	}

	// Set up LLM config (shared for both RAG and pure LLM mode).
	chatCfg := gleann.DefaultChatConfig()
	savedCfg := LoadSavedConfig()
	if savedCfg != nil {
		if savedCfg.LLMProvider != "" {
			chatCfg.Provider = gleann.LLMProvider(savedCfg.LLMProvider)
		}
		if savedCfg.LLMModel != "" {
			chatCfg.Model = savedCfg.LLMModel
		}
		if savedCfg.RepeatPenalty > 0 {
			chatCfg.RepeatPenalty = savedCfg.RepeatPenalty
		}
	}
	// Endpoint and key follow the provider: openai gets openai_base_url and
	// the OpenAI key (empty fails on the first message, never OpenAI's cloud
	// by default), ollama the Ollama host and key, anthropic its own key.
	// The Ollama host used to be applied to every provider, so an openai
	// chat went to Ollama with the OpenAI key.
	cfg.ApplyChatEndpoint(&chatCfg)
	if savedCfg != nil {
		if chatCfg.Provider == gleann.LLMAnthropic {
			chatCfg.APIKey = savedCfg.AnthropicKey
		}

		if savedCfg.LLMProvider == "llamacpp" {
			fmt.Printf("🚀 Starting embedded llama.cpp server for chat model %s\n", chatCfg.Model)
			llmRunner := llamacpp.NewRunner(chatCfg.Model)
			if err := llmRunner.Start(context.Background()); err != nil {
				return fmt.Errorf("failed to start embedded llama-server for chat: %w", err)
			}
			defer llmRunner.Stop()

			chatCfg.Provider = gleann.LLMOpenAI
			chatCfg.BaseURL = llmRunner.BaseURL()
			chatCfg.APIKey = "gleann-embedded"
			fmt.Printf("✅ Embedded chat llama-server is ready at %s\n", chatCfg.BaseURL)
		} else if savedCfg.LLMProvider == "eif" {
			chatCfg.Provider = gleann.LLMEIF
		}
	}

	// Pure LLM mode — no index selected.
	if indexName == "" {
		searcher := gleann.NullSearcher{}
		chat := gleann.NewChat(searcher, chatCfg)
		return RunChat(chat, "(no index)", chatCfg.Model)
	}

	// RAG mode — load the selected index.

	if cfg.EmbeddingProvider == "llamacpp" {
		fmt.Printf("🚀 Starting embedded llama.cpp server for embedding model %s\n", cfg.EmbeddingModel)
		embedRunner := llamacpp.NewRunner(cfg.EmbeddingModel)
		if err := embedRunner.Start(context.Background()); err != nil {
			return fmt.Errorf("failed to start embedded llama-server: %w", err)
		}
		defer embedRunner.Stop()

		cfg.UseEmbeddedEmbeddingServer(embedRunner.BaseURL())
		fmt.Printf("✅ Embedded llama-server is ready at %s\n", cfg.OpenAIBaseURL)
	}

	// Same rule as the chat endpoint: the openai provider gets
	// openai_base_url, never the Ollama host (which the embedding package
	// used to rewrite to api.openai.com).
	embedder := embedding.NewComputer(embedding.OptionsFromConfig(cfg, cfg.EmbeddingModel))
	SearcherLoader = NewSearcherLoader(cfg, embedder)
	searcher := gleann.NewSearcher(cfg, embedder)
	ctx := context.Background()
	if err := searcher.Load(ctx, indexName); err != nil {
		return fmt.Errorf("load index %q: %w", indexName, err)
	}
	defer searcher.Close()

	chat := gleann.NewChat(searcher, chatCfg)
	return RunChat(chat, indexName, chatCfg.Model)
}

// loadConfig returns a gleann.Config from saved config, env overrides, or defaults.
func loadConfig() gleann.Config {
	cfg := gleann.DefaultConfig()

	saved := LoadSavedConfig()
	if saved != nil {
		if saved.EmbeddingProvider != "" {
			cfg.EmbeddingProvider = saved.EmbeddingProvider
		}
		if saved.EmbeddingModel != "" {
			cfg.EmbeddingModel = saved.EmbeddingModel
		}
		if saved.Backend != "" {
			cfg.Backend = saved.Backend
		}
		saved.ApplyEngineTo(&cfg, nil)
		if saved.StorageMode != "" {
			cfg.StorageMode = saved.StorageMode
		}
		if saved.OpenAIKey != "" {
			cfg.OpenAIAPIKey = saved.OpenAIKey
		}
		if saved.OpenAIBaseURL != "" {
			cfg.OpenAIBaseURL = saved.OpenAIBaseURL
		}
		if saved.TopK > 0 {
			cfg.SearchConfig.TopK = saved.TopK
		}
		if saved.RerankEnabled {
			cfg.SearchConfig.UseReranker = true
		}
		cfg.TranslateQuestions = saved.TranslateQuestions
		if saved.QueryExpand {
			cfg.SearchConfig.Expand = true
		}
		if saved.ExpandModel != "" {
			cfg.SearchConfig.ExpandModel = saved.ExpandModel
		}
		if saved.RAG != nil {
			saved.RAG.ApplyTo(&cfg)
		}
		saved.ApplyRerankerTo(&cfg)
		saved.ApplyEmbeddingTo(&cfg)
	}
	// Host and key are overridden together: a key from the environment must not
	// go to a saved host while OLLAMA_HOST names another one.
	savedHost, savedKey := "", ""
	if saved != nil {
		savedHost, savedKey = saved.OllamaHost, saved.OllamaAPIKey
	}
	cfg.OllamaHost = gleann.ResolveOllamaHost("", savedHost)
	cfg.OllamaAPIKey = gleann.ResolveOllamaAPIKeyFrom("", savedKey)
	cfg.IndexDir = EffectiveIndexDir(saved)
	return cfg
}

// RunSettings runs the full settings screen (the fields of Settings(), the
// same the web UI's System → Settings form shows).
func RunSettings() error {
	_, err := runProgram(NewSettingsModel())
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	return nil
}
