package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/pkg/gleann"
)

func printMultimodalUsage() {
	fmt.Println(`Usage: gleann multimodal analyze <file|dir> [options]

Analyze images, audio, video and PDF files with a multimodal model.

Options:
  --model <model>         Multimodal model (default: saved config, else auto-detect)
  --host <url>            Ollama server address (default: saved config / http://localhost:11434)
  --ollama-api-key <key>  Optional Ollama API key (env: OLLAMA_API_KEY)
  -h, --help              Show this help message`)
}

func cmdMultimodal(args []string) {
	if len(args) < 1 {
		printMultimodalUsage()
		exitFunc(1)
	}

	sub := args[0]
	switch sub {
	case "analyze":
		cmdMultimodalAnalyze(args[1:])
	case "help", "--help", "-h":
		printMultimodalUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown multimodal sub-command: %s\n", sub)
		printMultimodalUsage()
		exitFunc(1)
	}
}

func cmdMultimodalAnalyze(args []string) {
	rejectUnknownFlags("multimodal analyze", args, configFlags)
	if wantsHelpIn(args, configFlags) {
		printMultimodalUsage()
		return
	}
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: gleann multimodal analyze <file|dir> [--model <model>] [--host <url>] [--ollama-api-key <key>]")
		exitFunc(1)
	}

	config := getConfig(args)
	// The saved config (and OLLAMA_HOST) supply the host and model, as the
	// usage text says; without this they were ignored.
	applySavedConfig(&config, args)

	target := args[0]
	model := getFlag(args, "--model")
	host := getFlag(args, "--host")

	if host == "" {
		host = config.OllamaHost
	}
	host = gleann.ResolveOllamaHost(host, "")
	if model == "" {
		model = config.MultimodalModel
	}
	ollamaKey := resolveOllamaAPIKey(config)
	if model == "" {
		model = multimodal.AutoDetectModel(host, ollamaKey)
	}
	if model == "" {
		fmt.Fprintln(os.Stderr, "error: no multimodal model found. Install one: ollama pull gemma4")
		exitFunc(1)
	}

	proc := multimodal.NewProcessor(host, model)
	if ollamaKey != "" {
		proc.APIKey = ollamaKey
	}
	proc.AudioLanguage = gleann.ResolveAudioLanguage(config.AudioLanguage, func(f string, a ...any) { fmt.Fprintf(os.Stderr, f, a...) })

	info, err := os.Stat(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitFunc(1)
	}

	if info.IsDir() {
		fmt.Printf("🔍 Scanning directory: %s (model: %s)\n\n", target, model)
		items, err := proc.ProcessDirectory(target, nil, func(current, total int, path string) {
			fmt.Printf("  [%d/%d] %s\n", current, total, filepath.Base(path))
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		fmt.Printf("\n✅ Processed %d multimodal files\n", len(items))
		for _, item := range items {
			desc := item.Description
			if len(desc) > 200 {
				desc = desc[:200] + "..."
			}
			fmt.Printf("  📄 %s: %s\n", item.Source, desc)
		}
	} else {
		ext := strings.ToLower(filepath.Ext(target))
		fmt.Printf("🔍 Analyzing: %s (model: %s)\n\n", target, model)

		switch ext {
		case ".pdf":
			analysis, err := proc.AnalyzePDF(target, multimodal.DefaultPDFConfig())
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				exitFunc(1)
			}
			fmt.Printf("📄 PDF: %s (%d pages)\n\n", target, analysis.TotalPages)
			for _, page := range analysis.Pages {
				if page.Error != nil {
					fmt.Printf("  Page %d: error — %v\n", page.PageNum, page.Error)
					continue
				}
				desc := page.Description
				if page.MarkerText != "" {
					desc = page.MarkerText
				}
				if len(desc) > 300 {
					desc = desc[:300] + "..."
				}
				fmt.Printf("  Page %d: %s\n", page.PageNum, desc)
			}

		default:
			result := proc.ProcessFile(target)
			if result.Error != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", result.Error)
				exitFunc(1)
			}
			fmt.Printf("[%v] %s\n\n%s\n", result.MediaType, target, result.Description)
		}
	}
}
