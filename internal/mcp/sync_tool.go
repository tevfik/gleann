package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/pkg/gleann"
)

// syncTask tracks a background indexing or synchronization task for an index.
type syncTask struct {
	indexName  string
	mode       string
	isNew      bool
	startTime  time.Time
	done       chan struct{}
	output     string
	err        error
	mu         sync.RWMutex
	phase      string
	pct        float64
	itemsDone  int
	totalItems int
	rate       float64
	etaSec     float64
	// docFiles are the converted-document files (PDF, office, audio, ...) the
	// call asked for, relative to the source dir; they get a result note.
	docFiles   []string
	sig        string
	finishedAt time.Time
}

// SyncOptions contains options for synchronizing or building an index via gleann_sync.
type SyncOptions struct {
	IndexName  string
	DocsDir    string
	Files      []string
	Mode       string // "code", "docs", "all"
	NoPlugins  bool
	IsNew      bool
	Tags       []string // of a new index
	OnProgress func(phase string, pct float64, done, total int, rate, etaSec float64)
}

type syncRunnerFunc func(ctx context.Context, opts SyncOptions) (string, error)

// --- Sync Tool ---

func (s *Server) buildSyncTool() mcp.Tool {
	return mcp.NewTool("gleann_sync",
		mcp.WithDescription("Synchronize, update, or initialize a Gleann index (vector search passages, AST code graph, and document outlines) with workspace files. Run this after editing code so gleann_search, gleann_def and the graph tools see the new state; it is incremental, so a repeated call with no changes is cheap. Defaults to fast 'code' mode. To make a PDF, scan, office file or recording readable (gleann_read, gleann_search), pass it in files: it is converted and indexed on its own, in the background if slow (OCR and speech-to-text can take minutes; call again later for the result). For large repositories, synchronization runs asynchronously in the background. If in_progress is returned, DO NOT sleep or block in a loop; immediately inform the user that background synchronization is in progress and continue."),
		mcp.WithString("index",
			mcp.Description("Name of the index to synchronize or create. If omitted, automatically inferred from the workspace directory name."),
		),
		mcp.WithString("docs_dir",
			mcp.Description("Root directory of the codebase/documents. Defaults to the current workspace directory or the source directory recorded when the index was built."),
		),
		mcp.WithString("mode",
			mcp.Description("Indexing mode: 'code' (fast: source code & AST code graph only, skips office documents and plugins; default and recommended for coding agents), 'docs' (office documents and markdown only), 'all' (both code and office documents)."),
			mcp.Enum("code", "docs", "all"),
		),
		mcp.WithBoolean("no_plugins",
			mcp.Description("Explicitly disable external document extraction plugins (e.g. gleann-plugin-docs). Defaults to true when mode is 'code'."),
		),
		mcp.WithArray("files",
			mcp.Description("Optional list of specific file paths to sync. If omitted, all modified, added, and deleted files in the workspace are automatically detected and synced."),
			mcp.Items(map[string]any{"type": "string"}),
		),
	)
}

func (s *Server) isSyncRunning(indexName string) bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	task, exists := s.syncTasks[indexName]
	if !exists {
		return false
	}
	select {
	case <-task.done:
		return false
	default:
		return true
	}
}

func (s *Server) indexBusyError(indexName string, err error) *mcp.CallToolResult {
	if err == nil {
		return nil
	}
	// The index's name and directory are not part of the reason: "clock" is
	// not locked.
	errMsg := strings.NewReplacer(filepath.ToSlash(filepath.Join(s.config.IndexDir, indexName)), "", strconv.Quote(indexName), "").
		Replace(filepath.ToSlash(err.Error()))
	isTimeoutOrLock := !errors.Is(err, gleann.ErrIndexNotFound) && (strings.Contains(errMsg, "timeout") ||
		strings.Contains(errMsg, "lock") ||
		strings.Contains(errMsg, "bbolt") ||
		strings.Contains(errMsg, "resource temporarily unavailable") ||
		strings.Contains(errMsg, "status 1"))

	if s.isSyncRunning(indexName) || isTimeoutOrLock {
		s.syncMu.Lock()
		t := s.syncTasks[indexName]
		s.syncMu.Unlock()
		progressInfo := ""
		if t != nil {
			t.mu.RLock()
			if t.totalItems > 0 {
				progressInfo = fmt.Sprintf(" (%.1f%% complete, %d/%d items, ETA: %.0fs)", t.pct, t.itemsDone, t.totalItems, t.etaSec)
			}
			t.mu.RUnlock()
		}
		return mcp.NewToolResultError(fmt.Sprintf("Index %q is currently being built or synced in the background%s. Please wait a moment and retry shortly.", indexName, progressInfo))
	}
	if errors.Is(err, gleann.ErrIndexNotFound) {
		return mcp.NewToolResultError(fmt.Sprintf("index %q not found (%s)", indexName, s.listIndexHint()))
	}
	return mcp.NewToolResultError(fmt.Sprintf("Error loading index %q: %v", indexName, err))
}

func (s *Server) handleSync(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var indexName string
	if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
		if idx, ok := args["index"].(string); ok {
			indexName = strings.TrimSpace(idx)
		}
	}
	named := indexName != ""

	cwd := s.workspaceDir()

	// Auto-resolve indexName if omitted (prefer workspace-matched existing index).
	if indexName == "" {
		if resolved := s.resolveIndexNameCtx(ctx); resolved != "" {
			indexName = resolved
		} else if envIdx := os.Getenv("GLEANN_INDEX"); envIdx != "" {
			indexName = envIdx
		} else if cwd != "" && cwd != "/" {
			indexName = sanitizeIndexName(strings.ToLower(filepath.Base(cwd)))
		}
	}
	if indexName == "" {
		return mcp.NewToolResultError("missing parameter: index (and could not auto-resolve from workspace directory)"), nil
	}
	// The name becomes a path under the index dir and a positional argument
	// of the build, so it must be a safe, non-flag name.
	if err := gleann.ValidateName(indexName); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	meta, metaErr := gleann.GetIndexMeta(s.config.IndexDir, indexName)
	isNew := (metaErr != nil)
	// Any sync of an existing index must respect MCP exposure, GLEANN_TAGS and
	// the client's pin, whatever its other arguments are.
	if !isNew {
		if err := docIndexAllowed(ctx, meta); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
	}
	var newTags []string
	if isNew {
		if err := s.authorizeIndexCreate(ctx, indexName); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := gleann.CheckNewIndexName(s.config.IndexDir, indexName); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		// A mistyped name must not index the workspace a second time: a new
		// index beside the one meant needs docs_dir.
		if named && request.GetString("docs_dir", "") == "" {
			if meant := s.indexMeantBy(ctx, indexName); meant != "" {
				return mcp.NewToolResultError(fmt.Sprintf("index %q does not exist; did you mean %q? To build a new index of that name, pass 'docs_dir' too", indexName, meant)), nil
			}
		}
		var err error
		if newTags, err = newIndexTags(indexName); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
	}

	docsDir := request.GetString("docs_dir", "")
	// A docs_dir the client names is held to the allowed roots (allowed_roots,
	// GLEANN_ALLOWED_ROOTS, else the home directory), the index's own source
	// directory and the working directory.
	if docsDir != "" && !s.docsDirAllowed(ctx, docsDir, meta) {
		return mcp.NewToolResultError(fmt.Sprintf("docs_dir %q is not inside the allowed roots (add its parent to allowed_roots in config.json or GLEANN_ALLOWED_ROOTS) or holds gleann's own data", docsDir)), nil
	}
	if docsDir == "" && meta != nil {
		docsDir = meta.SourceDir
	}
	// Fall back to current working directory if docs_dir is not provided
	if docsDir == "" && cwd != "" && cwd != "/" {
		// Desktop clients start their servers in the home directory: that is
		// not a workspace to index without being asked to.
		if home, err := os.UserHomeDir(); isNew && (filepath.Dir(cwd) == cwd || (err == nil && sameDir(cwd, home))) {
			return mcp.NewToolResultError(fmt.Sprintf("the working directory is %s, not a project: pass 'docs_dir' to build index %q", cwd, indexName)), nil
		}
		if clientRestricted(ctx) && !s.docsDirAllowed(ctx, cwd, meta) {
			return mcp.NewToolResultError("the server's working directory holds gleann's own data: pass 'docs_dir'"), nil
		}
		docsDir = cwd
	}
	if docsDir == "" {
		if isNew {
			return mcp.NewToolResultError(fmt.Sprintf("index %q does not exist; please provide 'docs_dir' to build it", indexName)), nil
		}
		return mcp.NewToolResultError(fmt.Sprintf("index %q does not have a recorded source_dir; please specify docs_dir", indexName)), nil
	}

	modeArg := strings.ToLower(strings.TrimSpace(request.GetString("mode", "")))
	mode := modeArg
	if mode == "" {
		mode = "code"
	}
	if mode != "code" && mode != "docs" && mode != "all" {
		return mcp.NewToolResultError(fmt.Sprintf("invalid mode %q: must be 'code', 'docs', or 'all'", mode)), nil
	}

	if !s.docIngestEnabled() && mode != "code" {
		return mcp.NewToolResultError(fmt.Sprintf("converting documents through MCP is switched off on this server (GLEANN_MCP_DOC_INGEST=off), so mode %q is refused: use mode \"code\", or ask the user to run `gleann index sync`", mode)), nil
	}

	noPlugins := (mode == "code")
	noPluginsSet := false
	if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
		if np, ok := args["no_plugins"].(bool); ok {
			noPlugins = np
			noPluginsSet = true
		}
	}

	var files []string
	if args, ok := request.Params.Arguments.(map[string]interface{}); ok && args != nil {
		if rawFiles, ok := args["files"].([]any); ok {
			for _, rf := range rawFiles {
				if str, ok := rf.(string); ok && strings.TrimSpace(str) != "" {
					files = append(files, strings.TrimSpace(str))
				}
			}
		} else if rawFiles, ok := args["files"].([]string); ok {
			for _, str := range rawFiles {
				if strings.TrimSpace(str) != "" {
					files = append(files, strings.TrimSpace(str))
				}
			}
		}
	}

	runner := s.syncRunner
	if runner == nil {
		runner = s.defaultSyncRunner
	}

	// Explicit files are indexed as given, so they must stay inside docsDir.
	for _, f := range files {
		cand := f
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(docsDir, cand)
		}
		if _, err := pathpolicy.Contain(cand, []string{docsDir}); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("file %q is not inside the index's source directory", f)), nil
		}
	}

	// Converting document files (PDF, scan, office file, recording) is an
	// explicit request for those files only. It can be switched off, is capped
	// in file size, and by default runs in "all" mode with the plugins on: the
	// "code" default skips documents and disables plugins, which would leave
	// the file unread.
	docFiles, docErr := s.checkDocumentFiles(docsDir, files)
	if docErr != "" {
		return mcp.NewToolResultError(docErr), nil
	}
	if len(docFiles) > 0 && isNew {
		return mcp.NewToolResultError(fmt.Sprintf("index %q does not exist, so there is nothing to add the document to (%s with files only extends an existing index; %s, or build the index first)", indexName, s.toolDisplayName("gleann_sync"), s.listIndexHint())), nil
	}
	// A sync that can convert documents (document files, a mode other than
	// code, or plugins on) extends an index MCP may see, in its own source
	// directory; it never re-roots the index.
	if !isNew && (len(docFiles) > 0 || mode != "code" || !noPlugins) {
		if arg := request.GetString("docs_dir", ""); arg != "" {
			if !sameDir(arg, meta.SourceDir) {
				return mcp.NewToolResultError(fmt.Sprintf("docs_dir %q is not the source directory of index %q (%s): converting documents only works inside the index's own source directory, so leave docs_dir out", arg, indexName, meta.SourceDir)), nil
			}
			// never store a symlink spelling as the index's source directory
			docsDir = meta.SourceDir
		}
	}
	if len(docFiles) > 0 {
		if modeArg == "" {
			mode = "all"
		}
		if !noPluginsSet {
			noPlugins = false
		}
	}

	opts := SyncOptions{
		IndexName: indexName,
		DocsDir:   docsDir,
		Files:     files,
		Mode:      mode,
		NoPlugins: noPlugins,
		IsNew:     isNew,
		Tags:      newTags,
	}

	sortedFiles := append([]string(nil), files...)
	sort.Strings(sortedFiles)
	reqSig := fmt.Sprintf("%s|%s|%t|%s", mode, docsDir, noPlugins, strings.Join(sortedFiles, "\x00"))

	s.syncMu.Lock()
	if existing, running := s.syncTasks[indexName]; running {
		select {
		case <-existing.done:
			// Only return the cached finished result if it matches the same
			// sync request and finished recently; otherwise run a fresh sync.
			sameReq := existing.sig == reqSig
			fresh := !existing.finishedAt.IsZero() && time.Since(existing.finishedAt) <= 30*time.Second
			if !sameReq || !fresh {
				delete(s.syncTasks, indexName)
				break
			}
			// Previous background task finished! Return its result
			taskErr := existing.err
			taskOut := existing.output
			taskWasNew := existing.isNew
			delete(s.syncTasks, indexName)
			s.syncMu.Unlock()

			action := "sync"
			if taskWasNew {
				action = "build"
			}
			if taskErr != nil {
				return mcp.NewToolResultError(fmt.Sprintf("%s failed for index %q: %v\nOutput: %s", action, indexName, taskErr, taskOut)), nil
			}

			actionMsg := "Index synchronized successfully"
			if taskWasNew {
				actionMsg = "Index built successfully"
			}

			res := map[string]any{
				"status":  "success",
				"index":   indexName,
				"mode":    existing.mode,
				"action":  actionMsg,
				"message": actionMsg,
				"details": strings.TrimSpace(taskOut),
			}
			s.addDocumentNote(res, indexName, existing.docFiles)
			resBytes, _ := json.MarshalIndent(res, "", "  ")
			return mcp.NewToolResultText(string(resBytes)), nil

		default:
			// Task is already actively running! Prevent duplicate process!
			s.syncMu.Unlock()
			elapsed := time.Since(existing.startTime).Round(time.Second)
			actionMsg := "Indexing"
			if !existing.isNew {
				actionMsg = "Sync"
			}

			existing.mu.RLock()
			phase := existing.phase
			pct := existing.pct
			itemsDone := existing.itemsDone
			totalItems := existing.totalItems
			rate := existing.rate
			etaSec := existing.etaSec
			existing.mu.RUnlock()

			progressDetail := ""
			if totalItems > 0 {
				progressDetail = fmt.Sprintf(": currently %.1f%% (%d/%d items, phase: %s, ETA: %.0fs)", pct, itemsDone, totalItems, phase, etaSec)
			}

			res := map[string]any{
				"status":                "in_progress",
				"index":                 indexName,
				"mode":                  existing.mode,
				"action":                "in_progress",
				"phase":                 phase,
				"pct":                   pct,
				"items_done":            itemsDone,
				"total_items":           totalItems,
				"rate":                  rate,
				"eta_seconds":           etaSec,
				"message":               fmt.Sprintf("%s for %q is actively running in the background%s (started %s ago). DO NOT sleep or block. The current index remains available for search. You must immediately inform the user that synchronization is actively progressing with this status and proceed with other tasks.", actionMsg, indexName, progressDetail, elapsed),
				"elapsed":               elapsed.String(),
				"instruction_for_agent": "CRITICAL: Do NOT execute sleep commands or poll repeatedly in a loop. Inform the user of current percentage and ETA, then continue.",
			}
			resBytes, _ := json.MarshalIndent(res, "", "  ")
			return mcp.NewToolResultText(string(resBytes)), nil
		}
	}

	// Create and register new background task
	s.evictIndex(indexName)
	task := &syncTask{
		indexName: indexName,
		mode:      mode,
		isNew:     isNew,
		startTime: time.Now(),
		done:      make(chan struct{}),
		docFiles:  docFiles,
		sig:       reqSig,
	}
	opts.OnProgress = func(phase string, pct float64, done, total int, rate, etaSec float64) {
		task.mu.Lock()
		task.phase = phase
		task.pct = pct
		task.itemsDone = done
		task.totalItems = total
		task.rate = rate
		task.etaSec = etaSec
		task.mu.Unlock()
	}
	s.syncTasks[indexName] = task
	s.syncMu.Unlock()

	go func() {
		defer close(task.done)
		// Detach from the request context so a client timeout does not sever
		// indexing; the server lifetime context still cancels it on Close.
		out, runErr := runner(s.lifetime(), opts)
		// Drop handles a concurrent tool call may have re-opened mid-build.
		s.evictIndex(indexName)
		if runErr == nil && len(opts.Files) > 0 {
			if mgr, err := s.blockMem.get(); err == nil {
				_, _ = mgr.MarkSuspect(opts.Files, nil)
			}
		}
		s.syncMu.Lock()
		task.output = out
		task.err = runErr
		task.finishedAt = time.Now()
		s.syncMu.Unlock()
	}()

	waitTimeout := s.syncWaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = 5 * time.Second
	}

	// Wait up to waitTimeout. If small repo or incremental sync, return immediately.
	// If large repo, return in_progress so MCP client NEVER hits request timeout.
	select {
	case <-task.done:
		s.syncMu.Lock()
		delete(s.syncTasks, indexName)
		taskErr := task.err
		taskOut := task.output
		s.syncMu.Unlock()

		action := "sync"
		if isNew {
			action = "build"
		}
		if taskErr != nil {
			return mcp.NewToolResultError(fmt.Sprintf("%s failed for index %q: %v\nOutput: %s", action, indexName, taskErr, taskOut)), nil
		}

		actionMsg := "Index synchronized successfully"
		if isNew {
			actionMsg = "Index built successfully"
		}

		if len(opts.Files) > 0 {
			if mgr, err := s.blockMem.get(); err == nil {
				_, _ = mgr.MarkSuspect(opts.Files, nil)
			}
		}

		res := map[string]any{
			"status":  "success",
			"index":   indexName,
			"mode":    mode,
			"action":  actionMsg,
			"message": actionMsg,
			"details": strings.TrimSpace(taskOut),
		}
		s.addDocumentNote(res, indexName, docFiles)
		resBytes, _ := json.MarshalIndent(res, "", "  ")
		return mcp.NewToolResultText(string(resBytes)), nil

	case <-time.After(waitTimeout):
		actionMsg := "Indexing started in background"
		if isNew {
			actionMsg = "Initial index build started in background"
		}
		elapsedStr := waitTimeout.String()

		task.mu.RLock()
		phase := task.phase
		pct := task.pct
		itemsDone := task.itemsDone
		totalItems := task.totalItems
		rate := task.rate
		etaSec := task.etaSec
		task.mu.RUnlock()

		progressDetail := ""
		if totalItems > 0 {
			progressDetail = fmt.Sprintf(": currently %.1f%% (%d/%d items, phase: %s, ETA: %.0fs)", pct, itemsDone, totalItems, phase, etaSec)
		}

		res := map[string]any{
			"status":                "in_progress",
			"index":                 indexName,
			"mode":                  mode,
			"action":                actionMsg,
			"phase":                 phase,
			"pct":                   pct,
			"items_done":            itemsDone,
			"total_items":           totalItems,
			"rate":                  rate,
			"eta_seconds":           etaSec,
			"message":               fmt.Sprintf("%s for %q%s. Because this is a large codebase, indexing is progressing asynchronously in the background. The current index remains available for search. DO NOT sleep or block.", actionMsg, indexName, progressDetail),
			"elapsed":               elapsedStr,
			"instruction_for_agent": "CRITICAL: Do NOT execute sleep commands or poll in a loop. Inform the user of current progress and continue.",
		}
		if len(docFiles) > 0 {
			res["documents_note"] = "Converting documents (OCR, speech-to-text) can take minutes. Do other work meanwhile; call gleann_sync again with the same arguments later for the result, after which gleann_read serves the text."
		}
		resBytes, _ := json.MarshalIndent(res, "", "  ")
		return mcp.NewToolResultText(string(resBytes)), nil
	}
}

// defaultSyncRunner builds (new index) or syncs (existing index) in-process
// via internal/indexing. The returned output is the human-readable build
// log plus the plain-surface progress lines, i.e. what the former
// separate `gleann index build|sync` process printed.
func (s *Server) defaultSyncRunner(ctx context.Context, opts SyncOptions) (string, error) {
	// The graph database admits one writer process; always release our pooled
	// handle even when delegating searchers to a host runtime.
	s.evictGraph(opts.IndexName)
	if s.runtime != nil {
		s.runtime.InvalidateIndex(opts.IndexName)
	}
	out := &syncWriter{}
	pacer := gleann.NewPacer(gleann.SurfacePlain, out)

	cfg := s.currentConfig()
	if s.buildConfig != nil && s.runtime == nil {
		cfg = *s.buildConfig
	}
	if idxDir := s.currentConfig().IndexDir; idxDir != "" {
		cfg.IndexDir = idxDir
	}

	mode := indexing.ParseMode(opts.Mode)

	common := indexing.Options{
		Config:    cfg,
		Mode:      mode,
		NoPlugins: opts.NoPlugins,
		Stdout:    out,
		Stderr:    out,
		Progress: func(p indexing.Progress) {
			pacer.Tick(p.Phase, p.ItemsDone, p.TotalItems, p.BytesDone, p.TotalBytes, p.Force)
			if opts.OnProgress != nil {
				opts.OnProgress(p.Phase, p.Pct, p.ItemsDone, p.TotalItems, p.Rate, p.ETASec)
			}
		},
	}

	var err error
	if opts.IsNew {
		var res *indexing.BuildResult
		buildOpts := indexing.BuildOptions{
			Options: common,
			Name:    opts.IndexName,
			DocsDir: opts.DocsDir,
			Graph:   true,
			Tags:    opts.Tags,
			// Checked again under the index lock: someone else may have
			// created the index meanwhile.
			Authorize: func(n string) error { return s.authorizeIndexCreate(ctx, n) },
		}
		// New builds honour the specialised per-mode models from config
		// (code_embedding_model / doc_embedding_model). The model chosen here
		// is written into the index meta, so later syncs must keep it
		// (indexing.Sync rejects a different model). Mode "all" is left
		// untouched: setting both models makes Build a dual build that writes
		// "<name>-code" and "<name>-docs" instead of the index the caller asked for.
		switch mode {
		case indexing.ModeCode:
			buildOpts.CodeModel = cfg.CodeEmbeddingModel
			buildOpts.CodeProvider = cfg.CodeEmbeddingProvider
		case indexing.ModeDocs:
			buildOpts.DocModel = cfg.DocEmbeddingModel
			buildOpts.DocProvider = cfg.DocEmbeddingProvider
		}
		res, err = indexing.Build(ctx, buildOpts)
		if err == nil && res.Estimate != nil {
			pacer.Done(true, 0, res.Estimate.FileCount, res.Estimate.TotalBytes)
		}
	} else {
		_, err = indexing.Sync(ctx, indexing.SyncOptions{
			Options: common,
			Name:    opts.IndexName,
			DocsDir: opts.DocsDir,
			Files:   opts.Files,
			Graph:   true,
			// The caller asked for these files: say why one failed.
			DamagedFatal: len(opts.Files) > 0,
		})
	}
	if err != nil {
		fmt.Fprintf(out, "error: %v\n", err)
	}
	return out.String(), err
}

// syncWriter is a goroutine-safe in-memory log sink for in-process builds.
type syncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// dedupStrings returns ss without repeats, in order.
func dedupStrings(ss []string) []string {
	seen := make(map[string]bool, len(ss))
	out := ss[:0:0]
	for _, v := range ss {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// docsDirAllowed reports whether a client-supplied docs_dir may be built or
// synced: it must lie inside the allowed roots, the index's recorded source
// directory or the working directory, and outside gleann's own data.
func (s *Server) docsDirAllowed(ctx context.Context, docsDir string, meta *gleann.IndexMeta) bool {
	var configured []string
	if env := strings.TrimSpace(os.Getenv("GLEANN_ALLOWED_ROOTS")); env != "" {
		configured = filepath.SplitList(env)
	} else if s.buildConfig != nil {
		configured = s.buildConfig.AllowedRoots
	}
	roots := pathpolicy.DefaultRoots(configured)
	if meta != nil && meta.SourceDir != "" {
		roots = append(roots, meta.SourceDir)
	}
	if s.runtime == nil {
		if cwd := s.workspaceDir(); cwd != "" && filepath.Dir(cwd) != cwd {
			roots = append(roots, cwd)
		}
	}
	_, err := pathpolicy.ContainOutside(docsDir, roots, indexadmin.PrivatePaths(s.config.IndexDir), clientRestricted(ctx))
	return err == nil
}
