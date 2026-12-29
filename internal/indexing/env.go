package indexing

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tevfik/gleann/internal/backend/llamacpp"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/internal/vault"
	"github.com/tevfik/gleann/pkg/gleann"
)

// NewEmbedder initializes an embedding.Computer from cfg, routing the base
// URL and API key based on the configured provider.
func NewEmbedder(cfg gleann.Config) *embedding.Computer {
	return embedding.NewComputer(embedding.OptionsFromConfig(cfg, cfg.EmbeddingModel))
}

// llamaRunner is the part of *llamacpp.Runner startLlamaCPP uses.
type llamaRunner interface {
	SetEmbedding(bool)
	Start(context.Context) error
	Stop() error
	BaseURL() string
}

// newLlamaRunner creates the embedded runner; a seam for tests.
var newLlamaRunner = func(model string) llamaRunner { return llamacpp.NewRunner(model) }

// startLlamaCPP starts an embedded llama-server when cfg uses the
// "llamacpp" embedding provider and rewrites cfg to talk to it through the
// OpenAI-compatible API. The returned stop function must always be called.
// The server process is bound to ctx.
func startLlamaCPP(ctx context.Context, cfg *gleann.Config, p *printer) (stop func(), err error) {
	if cfg.EmbeddingProvider != "llamacpp" {
		return func() {}, nil
	}
	// The same resolver as the CLI start path: a catalogue id (or the
	// first-run default "bge-m3") maps to its installed file, and with
	// llamacpp_config.auto_download a missing one is downloaded here, in the
	// foreground (an MCP sync blocks until it is done; opt-in only).
	modelPath, err := llamacpp.ResolveModel(ctx, cfg.EmbeddingModel, llamacpp.ModelOptions{
		AutoDownload: cfg.LlamaCPPConfig.AutoDownload,
		Progress:     p.err,
	})
	if err != nil {
		return func() {}, err
	}
	p.Printf("🚀 Starting embedded llama.cpp server for model %s\n", modelPath)
	runner := newLlamaRunner(modelPath)
	runner.SetEmbedding(true)
	if err := runner.Start(ctx); err != nil {
		return func() {}, fmt.Errorf("failed to start embedded llama-server: %w", err)
	}
	cfg.UseEmbeddedEmbeddingServer(runner.BaseURL())
	cfg.OllamaHost = runner.BaseURL()
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 32
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 2
	}
	p.Printf("✅ Embedded llama-server is ready at %s\n", cfg.OpenAIBaseURL)
	return func() { _ = runner.Stop() }, nil
}

// resolveEmbedder returns the embedder to use for a vector build, wrapped
// in an embedding cache, plus a cleanup func. cfg may be rewritten (llamacpp).
func resolveEmbedder(ctx context.Context, opts *Options, cfg *gleann.Config, p *printer) (*embedding.CachedComputer, func(), error) {
	base := opts.Embedder
	cleanup := func() {}
	if base == nil {
		stop, err := startLlamaCPP(ctx, cfg, p)
		if err != nil {
			stop()
			return nil, func() {}, err
		}
		cleanup = stop
		base = NewEmbedder(*cfg)
	}
	return embedding.NewCachedComputer(base, embedding.CacheOptions{MemoryOnly: opts.NoEmbeddingDiskCache}), cleanup, nil
}

// newMultimodalProcessorFor is NewMultimodalProcessor for a build, sync or
// upload with config cfg: it also carries the audio language (the
// audio_language config key or GLEANN_AUDIO_LANGUAGE) that the transcription
// plugin is told to use. Every read path (build, sync, watch, upload) gets its
// processor through here.
func newMultimodalProcessorFor(cfg gleann.Config, opts *Options, out func(format string, a ...any)) *multimodal.Processor {
	p := NewMultimodalProcessor(cfg.OllamaHost, cfg.APIKeyForProvider("ollama"), opts.multimodalModel(), out)
	if p != nil {
		p.AudioLanguage = gleann.ResolveAudioLanguage(cfg.AudioLanguage, out)
	}
	return p
}

// NewMultimodalProcessor creates a multimodal processor only when a model
// is explicitly requested via model or the GLEANN_MULTIMODAL_MODEL env var.
// Auto-detect is disabled to avoid unintentional HTTP calls for every media
// file in large projects. "none", "off" and "disable" explicitly disable it.
// ollamaAPIKey is an optional Bearer token for authenticated Ollama endpoints.
// A one-line capability summary is written to out (may be nil).
func NewMultimodalProcessor(ollamaHost, ollamaAPIKey, model string, out func(format string, a ...any)) *multimodal.Processor {
	if model == "" {
		model = os.Getenv("GLEANN_MULTIMODAL_MODEL")
	}
	if strings.EqualFold(model, "none") || strings.EqualFold(model, "off") || strings.EqualFold(model, "disable") {
		return nil
	}
	if model == "" {
		// No model, but a registered audio transcription plugin can still
		// index audio files on its own.
		// The plugin registry may not have been consulted yet (readers do it
		// later), so resolve the URL here when the env var is unset.
		if os.Getenv("GLEANN_AUDIO_PLUGIN_URL") == "" {
			if pm, _ := gleann.NewPluginManager(); pm != nil {
				pm.ResolveMultimodalPluginEnv()
			}
		}
		url := os.Getenv("GLEANN_AUDIO_PLUGIN_URL")
		if url == "" || strings.EqualFold(url, "off") || strings.EqualFold(url, "none") {
			return nil
		}
		if out != nil {
			out("🎨 Audio indexing via transcription plugin (%s)\n", url)
		}
		return multimodal.NewPluginProcessor()
	}
	p := multimodal.NewProcessor(ollamaHost, model)
	if ollamaAPIKey != "" {
		p.APIKey = ollamaAPIKey
	}
	caps := multimodal.DetectCapabilities(ollamaHost, model, p.APIKey)
	var features []string
	if caps.Vision {
		features = append(features, "vision")
	}
	if caps.Audio {
		features = append(features, "audio")
	}
	if len(features) > 0 && out != nil {
		out("🎨 Multimodal indexing: %s (%s)\n", model, strings.Join(features, "+"))
	}
	return p
}

// ── Process-wide shared vault tracker ─────────────────────────────────

// The default tracker is a bbolt file guarded by an exclusive flock, so
// two concurrent opens inside one process (e.g. two server builds) would
// block each other for the open timeout. In-process builds share a single
// refcounted handle instead; bbolt itself is goroutine-safe.
var sharedTracker struct {
	mu   sync.Mutex
	t    *vault.Tracker
	refs int
}

// openDefaultTracker returns the shared default tracker and a release func.
var openDefaultTracker = func() (*vault.Tracker, func(), error) {
	sharedTracker.mu.Lock()
	defer sharedTracker.mu.Unlock()
	if sharedTracker.t == nil {
		t, err := vault.NewOnDemandTracker(vault.DefaultDBPath())
		if err != nil {
			return nil, func() {}, err
		}
		sharedTracker.t = t
	}
	sharedTracker.refs++
	var once sync.Once
	return sharedTracker.t, func() {
		once.Do(func() {
			sharedTracker.mu.Lock()
			defer sharedTracker.mu.Unlock()
			sharedTracker.refs--
			if sharedTracker.refs == 0 && sharedTracker.t != nil {
				sharedTracker.t.Close()
				sharedTracker.t = nil
			}
		})
	}, nil
}

// PruneTrackedPaths removes the records of the default vault whose path starts
// with prefix and returns how many path entries it removed.
func PruneTrackedPaths(ctx context.Context, prefix string) (int, error) {
	t, release, err := openDefaultTracker()
	if err != nil {
		return 0, fmt.Errorf("opening the vault: %w", err)
	}
	defer release()
	return t.RemovePathsWithPrefix(ctx, prefix)
}

// acquireTracker resolves the tracker for opts. It returns nil (with a
// warning written via p when warn is non-empty) if the tracker cannot be
// opened; tracking is best-effort.
func acquireTracker(opts *Options, p *printer, warnFormat string) (*vault.Tracker, func()) {
	if opts.Tracker != nil {
		return opts.Tracker, func() {}
	}
	if opts.NoTracker {
		return nil, func() {}
	}
	t, release, err := openDefaultTracker()
	if err != nil {
		if warnFormat != "" {
			p.Warnf(warnFormat, err)
		}
		return nil, func() {}
	}
	return t, release
}

// ── Per-index serialisation ───────────────────────────────────────────

var indexLocks sync.Map // key: cleaned index dir + name → chan struct{} (cap 1)

// ErrIndexLocked reports that another gleann process holds the index's
// exclusive build/sync lock (<IndexDir>/<name>.lock, RFC 003 section 3.6).
// Watch loops use it to skip a change batch and retry later instead of
// treating the contention as a fatal error.
var ErrIndexLocked = errors.New("index is locked by another gleann process")

// lockIndex serialises builds/syncs of the same index within this process
// (the channel semaphore) AND across processes (the exclusive OS lock on
// <IndexDir>/<name>.lock, the same file migrate/rollback/cleanup take). The
// in-process lock alone cannot stop a CLI `index sync` and the server's
// watcher from rewriting one index concurrently: format-1 bbolt's own flock
// on passages.db used to cover that, but format 2 (SQLite WAL) has no such
// guard. Waiting for the in-process lock honours ctx; the OS lock fails fast.
//
// The returned release func frees the OS lock first, then the semaphore, so
// the next in-process waiter never races a still-held OS lock. No caller may
// invoke lockIndex again while holding it (flock is per open file description,
// so a second acquisition in the same process would fail).
func lockIndex(ctx context.Context, indexDir, name string) (func(), error) {
	return LockIndex(ctx, indexDir, name)
}

// LockIndex is the index build/sync lock for callers outside this package (the
// server's build route): same semantics as lockIndex. A clash with another
// process wraps ErrIndexLocked.
func LockIndex(ctx context.Context, indexDir, name string) (func(), error) {
	unlock, err := acquireIndexLock(ctx, indexDir, name)
	if err != nil {
		return nil, err
	}
	return func() { unlock(false) }, nil
}

// LockIndexRemovable is LockIndex whose release func can also delete the lock
// file (see acquireIndexLock): for the server's routes that remove an index.
func LockIndexRemovable(ctx context.Context, indexDir, name string) (func(removeFile bool), error) {
	return acquireIndexLock(ctx, indexDir, name)
}

// acquireIndexLock is LockIndex whose release func can also delete the lock
// file (removeFile true): for the holder of a first build that failed and
// removed its index, so that nothing of the index stays behind. The file is
// removed under the lock, before the in-process semaphore is released, and a
// removal that cannot be done (Windows, file open elsewhere) is ignored.
func acquireIndexLock(ctx context.Context, indexDir, name string) (func(removeFile bool), error) {
	// An empty directory would put <name>.lock in the working directory.
	if indexDir == "" || name == "" {
		return nil, errors.New("index lock needs an index directory and a name")
	}
	key := filepath.Join(filepath.Clean(indexDir), name)
	v, _ := indexLocks.LoadOrStore(key, make(chan struct{}, 1))
	sem := v.(chan struct{})
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	lock, err := store.AcquireLock(filepath.Join(indexDir, name+".lock"))
	if err != nil {
		<-sem
		if !errors.Is(err, store.ErrLockHeld) {
			return nil, err // an unwritable directory, a full disk: waiting does not help
		}
		return nil, fmt.Errorf("%w: %v", ErrIndexLocked, err)
	}
	return func(removeFile bool) {
		if removeFile {
			_ = lock.ReleaseAndRemove()
		} else {
			_ = lock.Release()
		}
		<-sem
	}, nil
}

// updateMetaLogged is gleann.UpdateIndexMeta for bookkeeping writes that must
// not fail the operation, but whose failure (a metadata lock held by another
// process for too long, an unwritable directory) is reported, not dropped.
func updateMetaLogged(indexDir, name string, update func(*gleann.IndexMeta)) {
	if err := gleann.UpdateIndexMeta(indexDir, name, update); err != nil {
		log.Printf("index %q: metadata not updated: %v", name, err)
	}
}
