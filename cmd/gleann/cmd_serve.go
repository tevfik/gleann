package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tevfik/gleann/internal/autosetup"
	"github.com/tevfik/gleann/internal/server"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

func cmdServe(args []string) {
	rejectUnknownFlags("serve", args, serveFlags)
	if wantsHelpIn(args, serveFlags) {
		fmt.Println(`Usage: gleann serve [options]

Start the Gleann REST API server, Swagger UI, OpenAI-compatible proxy, and A2A service.

Options:
  --addr <host:port>    Listen address (default: 127.0.0.1:8081; use 0.0.0.0:<port> to expose it)
  --port, -p <port>     Port number (shorthand for --addr 127.0.0.1:<port>, loopback only)
  --host <url>          Ollama host URL
  --quiet               Suppress model bootstrap output
  --check               Ask the server at that address for its health and exit (0 = it answers)
  --ollama-api-key <k>  API key for Ollama / proxy authentication
  --mcp-tools <profile> Enable Streamable HTTP MCP at /mcp (core, full, or comma-separated tools)
  -h, --help            Show this help message

` + configFlagsHelp)
		return
	}

	if hasFlag(args, "--check") {
		if err := checkServer(serveAddr(args)); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitFunc(1)
		}
		fmt.Println("ok")
		return
	}

	// Auto-bootstrap: if no config exists, detect Ollama and create one.
	ollamaHost := getFlag(args, "--host")
	quiet := hasFlag(args, "--quiet")
	autosetup.SetOllamaAPIKey(getFlag(args, "--ollama-api-key"))
	bootstrapped, err := autosetup.EnsureConfig(ollamaHost, quiet)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: auto-setup failed: %v\n", err)
	}

	config := getConfig(args)
	applySavedChatConfig(&config, args)

	// Ensure required models are available in Ollama (skip for llamacpp/openai etc).
	if !quiet {
		var modelsToEnsure []string
		if config.EmbeddingProvider == "ollama" && config.EmbeddingModel != "" {
			modelsToEnsure = append(modelsToEnsure, config.EmbeddingModel)
		}
		if config.LLMProvider == "ollama" && config.LLMModel != "" {
			modelsToEnsure = append(modelsToEnsure, config.LLMModel)
		}
		if len(modelsToEnsure) > 0 {
			autosetup.SetOllamaAPIKey(config.OllamaAPIKey)
			// T1: starting the server never downloads. When Ollama is
			// reachable, name the models it lacks; pulling is explicit
			// ('ollama pull', 'gleann models download', 'setup --auto').
			if autosetup.DetectOllama(config.OllamaHost).OllamaFound {
				host := gleann.ResolveOllamaHost(config.OllamaHost, "") // config.OllamaHost already holds flag > env > config
				if note := autosetup.MissingModelsNotice(host, autosetup.MissingModels(host, modelsToEnsure...)); note != "" {
					fmt.Println(note)
				}
			} else if !bootstrapped {
				// A first-run EnsureConfig just printed this guidance; show it
				// again only on later starts.
				fmt.Println(autosetup.NoOllamaNotice(config.OllamaHost))
			}
		}
	}

	addr := serveAddr(args)

	// Validate port number.
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: invalid address %q: %v\n", addr, err)
		exitFunc(1)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		fmt.Fprintf(os.Stderr, "error: invalid port number %q\n", portStr)
		exitFunc(1)
	}
	if port < 1024 {
		fmt.Fprintf(os.Stderr, "warning: port %d requires root privileges (did you mean :%d?)\n", port, port+8000)
	}

	configAsLoaded := config
	if err := initLlamaCPPQuiet(context.Background(), &config, quiet); err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  warning: failed to start embedded llamacpp: %v\n", err)
		fmt.Fprintf(os.Stderr, "   Falling back to Ollama provider for missing models...\n")
		if config.EmbeddingProvider == "llamacpp" {
			config.EmbeddingProvider = "ollama"
			if !strings.HasSuffix(config.EmbeddingModel, ".gguf") {
				// E.g. nomic-embed-text:latest
			} else {
				config.EmbeddingModel = "nomic-embed-text"
			}
		}
		if config.LLMProvider == "llamacpp" {
			config.LLMProvider = "ollama"
			if !strings.HasSuffix(config.LLMModel, ".gguf") {
				// Keep it
			} else {
				config.LLMModel = "nemotron-3-nano:4b" // arbitrary fallback
			}
		}
	}

	if config.LLMProvider == string(gleann.LLMLlamaCPP) {
		fmt.Fprintln(os.Stderr, "warning: llm_provider llamacpp works in gleann ask and gleann chat, not in the server: "+
			"questions to the API and the web UI will fail. Use ollama, openai, anthropic or eif.")
	}

	config.EmbedderResolver = defaultEmbedderResolver(config)
	srv := server.NewServer(config, addr, version)
	if tools := getFlag(args, "--mcp-tools"); tools != "" {
		srv.SetMCPTools(tools)
	}
	// Remember what start-up changed in memory so a UI Save cannot persist it.
	overrides := gleann.ChangedKeys(configAsLoaded, config)
	srv.SetRuntimeOverrides(overrides)
	mountSettings(srv, args, configAsLoaded, overrides)
	// POST /api/indexes/{name}/storage: the same in-place conversion as
	// `gleann index storage <name> --set` and the TUI Index Manager.
	srv.SetStorageSwitcher(func(cfg gleann.Config, name, target string) error {
		return setStorageMode(cfg, name, target, "none")
	})

	// Graceful shutdown.
	stop := make(chan os.Signal, 1)
	serveNotify(stop)
	releaseLlamaSignals()

	stopped := make(chan struct{})
	go func() {
		<-stop
		fmt.Println("\nShutting down...")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Stop(ctx)
		close(stopped)
	}()

	// releaseServer closes what NewServer and Start opened (the memory
	// database, the searcher cache, the event bus) before an error exit, so
	// nothing is left open when serve runs in-process (tests; on Windows an
	// open file cannot be deleted).
	releaseServer := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Stop(ctx)
	}

	adminToken, err := srv.PrepareAuth()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		releaseServer()
		cleanupLlamaCPP()
		exitFunc(1)
	}
	if !bindIsLoopbackAddr(addr) {
		fmt.Fprintf(os.Stderr, "⚠️  server listens on %s (not loopback): reachable from the network; every request needs a token\n", addr)
	}

	fmt.Printf("🚀 gleann server starting on %s\n", addr)
	if adminToken != "" {
		fmt.Printf("   Auth:      bearer token required (admin token: %s)\n", authTokenPath())
		// The token itself is never printed (logs, journald, screen shares);
		// `gleann token show` prints it on demand.
		// The UI has no sign-in form; the browser bootstraps with ?token=.
		fmt.Printf("   Web UI:    http://%s/?token=<run: gleann token show>\n", uiHost(addr))
		fmt.Println("   New token: gleann token create <name> [--scope query|admin]")
	} else {
		fmt.Println("   Auth:      DISABLED (loopback only)")
	}
	fmt.Printf("   Index dir: %s\n", config.IndexDir)
	fmt.Printf("   Model:     %s (%s)\n", config.EmbeddingModel, config.EmbeddingProvider)
	if config.OllamaHost != "" {
		fmt.Printf("   Host:      %s\n", config.OllamaHost)
	}
	fmt.Println()
	fmt.Println("Endpoints:")
	fmt.Println("   GET  /health                    Health check")
	fmt.Println("   GET  /api/indexes               List indexes")
	fmt.Println("   GET  /api/indexes/{name}        Index info")
	fmt.Println("   POST /api/indexes/{name}/search Search")
	fmt.Println("   POST /api/indexes/{name}/ask    Ask (RAG Q&A)")
	fmt.Println("   POST /api/indexes/{name}/build  Build index")
	fmt.Println("   DELETE /api/indexes/{name}      Delete index")
	fmt.Println()
	fmt.Println("   GET  /api/conversations         List conversations")
	fmt.Println("   GET  /api/conversations/{id}    Get conversation")
	fmt.Println("   DELETE /api/conversations/{id}  Delete conversation")
	fmt.Println()
	fmt.Println("   GET  /api/graph/{name}          Graph stats")
	fmt.Println("   POST /api/graph/{name}/query    Graph query (callees, callers, symbols_in_file)")
	fmt.Println("   POST /api/graph/{name}/index    Trigger AST graph indexing")
	fmt.Println()
	fmt.Println("   OpenAI-Compatible Proxy:")
	fmt.Println("   GET  /v1/models                 List indexes as OpenAI models")
	fmt.Printf("   POST /v1/chat/completions       RAG proxy  (model: \"gleann/<index>\")\n")
	fmt.Println()
	fmt.Println("   Memory Blocks:")
	fmt.Println("   GET    /api/blocks              List memory blocks (?tier=short|medium|long)")
	fmt.Println("   POST   /api/blocks              Store a memory block")
	fmt.Println("   DELETE /api/blocks               Clear blocks (?tier=)")
	fmt.Println("   DELETE /api/blocks/{id}          Delete specific block")
	fmt.Println("   GET    /api/blocks/search?q=     Search memories")
	fmt.Println("   GET    /api/blocks/context       Compiled LLM memory context")
	fmt.Println("   GET    /api/blocks/stats         Storage statistics")
	fmt.Println()
	fmt.Println("   GET  /metrics                   Prometheus metrics")
	fmt.Println("   GET  /api/docs                  Swagger UI")
	fmt.Println("   GET  /api/openapi.json          OpenAPI 3.0 spec")
	fmt.Println()
	fmt.Println("   A2A Protocol (Agent-to-Agent):")
	fmt.Println("   GET  /.well-known/agent-card.json  Agent discovery card")
	fmt.Println("   POST /a2a/v1/message:send          Send message to agent")
	fmt.Println("   GET  /a2a/v1/tasks/{id}            Get task status")
	fmt.Println()

	err = srv.Start()
	if errors.Is(err, http.ErrServerClosed) {
		// Graceful stop requested by a signal: wait for srv.Stop to finish,
		// stop the embedded llama-server and exit 0.
		<-stopped
		cleanupLlamaCPP()
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		releaseServer()
		cleanupLlamaCPP()
		exitFunc(1)
	}
}

// serveNotify routes the shutdown signals to stop. Tests replace it to keep
// the channel and stop the server without sending a process signal.
var serveNotify = func(stop chan<- os.Signal) {
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
}

func bindIsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// uiHost turns a listen address into something a browser can open.
func uiHost(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}

// serveAddr is the address `gleann serve` listens on: --addr, --port, the saved
// server_addr or the default.
func serveAddr(args []string) string {
	addr := getFlag(args, "--addr")
	if addr == "" {
		portFlag := getFlag(args, "--port")
		if portFlag == "" {
			portFlag = getFlag(args, "-p")
		}
		if portFlag != "" {
			// A bare port binds loopback only; use --addr :PORT to expose.
			if !strings.HasPrefix(portFlag, ":") {
				addr = "127.0.0.1:" + portFlag
			} else {
				addr = "127.0.0.1" + portFlag
			}
		} else if savedCfg := tui.LoadSavedConfig(); savedCfg != nil && savedCfg.ServerAddr != "" {
			addr = savedCfg.ServerAddr
		} else {
			addr = gleann.DefaultServerAddr
		}
	} else if !strings.Contains(addr, ":") {
		addr = ":" + addr
	}
	return addr
}

// checkServer asks the server that listens on addr for /health.
func checkServer(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	// A proxy from the environment must not answer for the server.
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/health")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s/health answered %s", net.JoinHostPort(host, port), resp.Status)
	}
	return nil
}
