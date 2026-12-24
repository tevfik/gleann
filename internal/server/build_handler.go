package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/eventbus"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

type buildRequest struct {
	Texts       []string       `json:"texts"`
	Items       []gleann.Item  `json:"items,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Description string         `json:"description,omitempty"`
	MCPExposed  *bool          `json:"mcp_exposed,omitempty"`
	Backend     string         `json:"backend,omitempty"`
}

func (s *Server) handleBuild(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	var req buildRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Tags = gleann.NormalizeTags(req.Tags)
	// Under GLEANN_TAGS a refused request is answered before any lock file is
	// created; the check is repeated under the lock below.
	if len(allowedTags()) > 0 {
		if err := s.checkIndexCreateAccess(r, name, req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	if err := gleann.CheckNewIndexName(s.cfg().IndexDir, name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	// One build per index at a time, in this process and across processes (the
	// same lock as the CLI's build and sync, <name>.lock). Two requests for one
	// name used to overlap and fail with "assigning slots"; a CLI build running
	// at the same time answers 409. The access and existence check of a create
	// and the create itself happen while holding it, so two creates cannot both
	// pass the check; the second one sees the first one's index.
	unlock, err := indexing.LockIndexRemovable(r.Context(), s.cfg().IndexDir, name)
	if err != nil {
		if errors.Is(err, indexing.ErrIndexLocked) {
			writeError(w, http.StatusConflict, fmt.Sprintf("index %q is being built or synced by another gleann process; retry when it finishes", name))
			return
		}
		writeError(w, http.StatusServiceUnavailable, "waiting for a concurrent build of this index: "+err.Error())
		return
	}
	// A failed create removes the partial index while holding the lock; the
	// lock file goes with it, removed under the lock (never after the release:
	// a process that locked the file meanwhile would then hold a file that is
	// no longer at the path).
	var removeLockFile bool
	defer func() { unlock(removeLockFile) }()
	// A build may create the index: under GLEANN_TAGS that needs an allowed tag
	// in the request (it is stored with the index).
	if err := s.checkIndexCreateAccess(r, name, req.Tags); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	// ...and may not move the index to another tenant.
	if len(req.Tags) > 0 {
		if err := checkRequestedTags(req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}

	if req.Backend != "" {
		if _, err := gleann.GetBackend(req.Backend); err != nil {
			writeError(w, http.StatusBadRequest, "unknown backend: "+req.Backend)
			return
		}
	}

	// Build items from texts or use provided items.
	var items []gleann.Item
	if len(req.Items) > 0 {
		items = req.Items
	} else if len(req.Texts) > 0 {
		items = make([]gleann.Item, len(req.Texts))
		for i, text := range req.Texts {
			items[i] = gleann.Item{Text: text, Metadata: req.Metadata}
		}
	} else {
		writeError(w, http.StatusBadRequest, "texts or items required")
		return
	}
	if !slices.ContainsFunc(items, func(it gleann.Item) bool { return strings.TrimSpace(it.Text) != "" }) {
		writeError(w, http.StatusBadRequest, "every text is empty")
		return
	}

	cfg, emb := s.cfgAndEmbedder()
	if req.Backend != "" {
		cfg.Backend = req.Backend
	}
	var indexEmb gleann.EmbeddingComputer = emb
	if meta, err := gleann.GetIndexMeta(cfg.IndexDir, name); err == nil {
		if indexEmb, err = embedderForIndex(r.Context(), &cfg, emb, meta); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	builder, err := gleann.NewBuilder(cfg, indexEmb)
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "create builder failed", err)
		return
	}

	// Governance fields travel with the build: the metadata write that creates
	// the index carries them, so there is no window (or failed second write)
	// that leaves an index without its tags.
	if len(req.Tags) > 0 || req.Description != "" || req.MCPExposed != nil {
		builder.SetMetaHook(func(meta *gleann.IndexMeta) {
			if len(req.Tags) > 0 {
				meta.Tags = req.Tags
			}
			if req.Description != "" {
				meta.Description = req.Description
			}
			if req.MCPExposed != nil {
				meta.MCPExposed = req.MCPExposed
			}
		})
	}

	// A restricted client's failed create must not leave a half-built index it
	// can neither see nor delete: remove what this request created.
	_, statErr := os.Lstat(filepath.Join(s.cfg().IndexDir, name))
	createdHere := len(allowedTags()) > 0 && indexMissing(statErr)

	start := time.Now()
	s.publish(eventbus.TopicIndexStarted, map[string]any{
		"index": name,
		"count": len(items),
	})
	if err := builder.Build(r.Context(), name, items); err != nil {
		if createdHere {
			removeLockFile = s.removePartialCreate(name, req.Tags)
		}
		serverMetrics.RecordBuild(time.Since(start), true)
		s.publish(eventbus.TopicIndexFailed, map[string]any{
			"index": name,
			"error": err.Error(),
		})
		writeInternalError(w, http.StatusInternalServerError, "build failed", err)
		return
	}
	buildDuration := time.Since(start)
	serverMetrics.RecordBuild(buildDuration, false)
	s.publish(eventbus.TopicIndexCompleted, map[string]any{
		"index":    name,
		"count":    len(items),
		"build_ms": buildDuration.Milliseconds(),
	})

	// Clear cached searcher (closed once in-flight requests release it).
	s.invalidateSearcher(name)

	// Notify webhooks.
	notifyWebhooks("build_complete", map[string]any{
		"index":   name,
		"count":   len(items),
		"buildMs": buildDuration.Milliseconds(),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"name":    name,
		"count":   len(items),
		"buildMs": buildDuration.Milliseconds(),
	})
}

// removePartialCreate removes the index a failed restricted create left
// behind, but only when it is still ours: its metadata is missing or carries
// exactly the tags this request wrote. An index that carries other tags was
// created by someone else in the meantime and is left alone. The caller holds
// <name>.lock, so that file is kept; the result tells it to remove the file
// after releasing the lock.
func (s *Server) removePartialCreate(name string, wrote []string) (removed bool) {
	meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, name)
	switch {
	case err == nil && !sameTags(meta.Tags, wrote):
		log.Printf("build %q failed; leaving the index: it carries other tags (%v), so it is not ours", name, meta.Tags)
		return false
	case err != nil && !indexMissing(err):
		log.Printf("build %q failed; leaving the index: its metadata is unreadable: %v", name, err)
		return false
	}
	s.invalidateSearcher(name)
	if rerr := gleann.RemoveIndexKeepingLock(s.cfg().IndexDir, name); rerr != nil {
		log.Printf("build %q failed; removing the partial index: %v", name, rerr)
	}
	return true
}

func sameTags(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if gleann.NormalizeTag(a[i]) != gleann.NormalizeTag(b[i]) {
			return false
		}
	}
	return true
}

// embedderForIndex returns the embedder that may write into the index of meta:
// emb, the general one, when the index was built with its model, else the
// embedder of the recorded model. The latter only for a model that is
// configured for a role (code_embedding_model, doc_embedding_model) and an
// engine of the family that built the index: for any other model nothing shows
// that the endpoint still serves it, and vectors of two models in one index
// make its results wrong. cfg is set to the model returned.
func embedderForIndex(ctx context.Context, cfg *gleann.Config, emb *embedding.Computer, meta *gleann.IndexMeta) (gleann.EmbeddingComputer, error) {
	model := meta.EmbeddingModel
	if model == "" || model == emb.ModelName() {
		return emb, nil
	}
	mismatch := fmt.Errorf("%w: index uses '%s', current is '%s'. please delete index first", ErrModelMismatch, model, emb.ModelName())
	if cfg.EmbedderResolver == nil || (model != cfg.CodeEmbeddingModel && model != cfg.DocEmbeddingModel) {
		return nil, mismatch
	}
	e, err := cfg.EmbedderResolver.ResolveEmbedder(ctx, model, meta.Dimensions)
	if err != nil || e == nil || e.ModelName() != model {
		return nil, mismatch
	}
	built, now := gleann.EngineFamily(meta.EmbeddingEngine), gleann.EngineFamily(gleann.EmbedderEngine(e))
	if built != "" && now != "" && built != now {
		return nil, fmt.Errorf("%w: index uses '%s' computed by %s, current engine is %s. please delete index first", ErrModelMismatch, model, meta.EmbeddingEngine, gleann.EmbedderEngine(e))
	}
	cfg.EmbeddingModel = model
	return e, nil
}

type updateIndexRequest struct {
	Sources  []string      `json:"sources"`
	DocsRoot string        `json:"docs_root,omitempty"`
	Items    []gleann.Item `json:"items,omitempty"`
}

func (s *Server) handleUpdateIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if s.denyIndexAccess(w, r, name) {
		return
	}

	var req updateIndexRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if len(req.Sources) == 0 && len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "sources or items required for update")
		return
	}

	items := req.Items

	// If no explicit items were provided, read sources from disk under DocsRoot
	if len(items) == 0 && req.DocsRoot != "" {
		docsRoot, ok := s.containClientPath(w, r, req.DocsRoot)
		if !ok {
			return
		}
		for _, src := range req.Sources {
			// Sources are relative to docs_root and must not escape it
			// (absolute paths and ".." are rejected).
			if filepath.IsAbs(src) || !filepath.IsLocal(src) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid source path %q: must be relative to docs_root and stay inside it", src))
				return
			}
			// A symlink below docs_root must not lead out of the allowed
			// roots. What is read is the path that was checked: a symlink
			// changed after the check no longer matters.
			fullPath, cerr := s.resolveClientPath(filepath.Join(docsRoot, src), false)
			if cerr != nil {
				writeError(w, http.StatusForbidden, fmt.Sprintf("source %q resolves outside the directories this server may read (allowed_roots)", src))
				return
			}
			content, err := readSourceFile(fullPath)
			if err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("read source file %s: %s", src, stripAbsPaths(err.Error())))
				return
			}
			meta := map[string]any{"source": src}
			items = append(items, gleann.Item{
				Text:     string(content),
				Metadata: meta,
			})
		}
	}

	cfg, emb := s.cfgAndEmbedder()
	meta, metaErr := gleann.GetIndexMeta(cfg.IndexDir, name)
	var indexEmb gleann.EmbeddingComputer = emb
	if metaErr == nil {
		var err error
		if indexEmb, err = embedderForIndex(r.Context(), &cfg, emb, meta); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else if errors.Is(metaErr, fs.ErrNotExist) {
		// Updating an index that was never built is a client error, not a
		// server fault: say so instead of a 500 from deep inside the builder.
		writeError(w, http.StatusNotFound, fmt.Sprintf("index %q not found; build it before updating", name))
		return
	}

	// Acquire the per-index lock and release any pooled graph handle so
	// concurrent /update, /build, /delete, or watch syncs cannot collide.
	unlock, lerr := indexing.LockIndex(r.Context(), cfg.IndexDir, name)
	if lerr != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("index %q is busy: %v", name, lerr))
		return
	}
	defer unlock()
	// The index may have been replaced by another tenant's while the request
	// waited for the lock.
	if s.denyIndexAccess(w, r, name) {
		return
	}
	if s.graphPool != nil {
		s.graphPool.close(name)
	}

	builder, err := gleann.NewBuilder(cfg, indexEmb)
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "create builder failed", err)
		return
	}

	start := time.Now()
	stats, err := builder.UpdateIndexWithStats(r.Context(), name, items, req.Sources)
	serverMetrics.RecordUpdate(stats, err != nil)
	if errors.Is(err, gleann.ErrDimensionMismatch) {
		// Found before anything was written; the message names models only.
		writeError(w, http.StatusBadRequest, "model mismatch: "+err.Error())
		return
	}
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "update index failed", err)
		return
	}

	// Invalidate searcher cache for this index (closed once in-flight
	// requests release it).
	s.invalidateSearcher(name)

	updated := req.Sources
	if updated == nil {
		updated = []string{} // [] in the answer, not null
	}
	resp := map[string]any{
		"status":          "ok",
		"index":           name,
		"updated_sources": updated,
		"items_count":     len(items),
		"duration_ms":     time.Since(start).Milliseconds(),
		// How the update was applied and what it cost: "compact" means the index
		// was rebuilt from its remaining passages (every one re-embedded).
		"mode":           string(stats.Mode),
		"passages":       stats.Passages,
		"removed":        stats.Removed,
		"embedded_texts": stats.Embedded,
	}
	// This endpoint updates passages and the lexical index only. An existing
	// code graph is not touched, so say so instead of silently drifting (N-02).
	if gleann.HasCodeGraph(cfg.IndexDir, name) {
		resp["graph_stale"] = true
		resp["warning"] = "the code graph was not updated; run `gleann index sync " + name + " --graph` or rebuild the graph"
	}
	writeJSON(w, http.StatusOK, resp)
}

// indexPathRequest is the body for POST /api/indexes/{name}/index-path
type indexPathRequest struct {
	Path        string   `json:"path"`
	Tags        []string `json:"tags,omitempty"`
	Description string   `json:"description,omitempty"`
	MCPExposed  *bool    `json:"mcp_exposed,omitempty"`
	CodeModel   string   `json:"code_model,omitempty"`
	DocModel    string   `json:"doc_model,omitempty"`
	AutoWatch   bool     `json:"auto_watch,omitempty"`
}

// handleIndexPath triggers indexing of a local directory or file path on the server.
func (s *Server) handleIndexPath(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	var req indexPathRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "path required")
		return
	}
	req.Tags = gleann.NormalizeTags(req.Tags)
	if len(req.Tags) > 0 {
		if err := checkRequestedTags(req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	opts := s.buildOptions(name, "")
	opts.Tags = req.Tags
	opts.Description = req.Description
	opts.MCPExposed = req.MCPExposed
	opts.CodeModel = req.CodeModel
	opts.DocModel = req.DocModel
	// Every index the build writes must be the client's: with both role models
	// that is "<name>-code" and "<name>-docs", not only the name in the path.
	for _, n := range append([]string{name}, opts.IndexNames()...) {
		if err := s.checkIndexCreateAccess(r, n, req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if err := gleann.CheckNewIndexName(s.cfg().IndexDir, n); err != nil {
			writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
			return
		}
	}
	// The build runs after this response: repeat the check under the index lock.
	opts.Authorize = func(n string) error { return s.checkIndexCreateTags(n, req.Tags) }

	// A client may only have the server index what is inside allowed_roots.
	docsDir, ok := s.containClientPath(w, r, req.Path)
	if !ok {
		return
	}

	opts.DocsDir = docsDir

	startWatch := func() {
		if !req.AutoWatch {
			return
		}
		s.aiMu.Lock()
		ai := s.autoIndexer
		if ai == nil {
			var err error
			ai, err = s.newAutoIndexer()
			if err != nil {
				s.aiMu.Unlock()
				log.Printf("index-path %q: failed to start auto-indexer: %v", name, err)
				return
			}
			s.autoIndexer = ai
			ai.Start(s.lifetime())
		}
		s.aiMu.Unlock()
		// The indexes the build wrote, which with both role models are not
		// called name.
		for _, n := range opts.IndexNames() {
			if err := ai.Watch(n, docsDir); err != nil {
				log.Printf("index-path %q: failed to watch %q: %v", n, docsDir, err)
				continue
			}
			if err := gleann.UpdateIndexMeta(s.cfg().IndexDir, n, func(meta *gleann.IndexMeta) {
				meta.AutoWatch = true
				meta.SourceDir = docsDir
			}); err != nil {
				log.Printf("index-path %q: failed to persist auto_watch metadata: %v", n, err)
			}
		}
	}

	// The build runs in-process and is bound to the server lifetime: Stop
	// cancels it instead of leaving it running behind.
	ctx := s.lifetime()
	if s.bgManager != nil {
		s.bgManager.SubmitFor(name, background.TaskTypeAutoIndex, func(progress func(pct float64, msg string)) error {
			progress(0.1, fmt.Sprintf("Building index '%s' from '%s'", name, req.Path))
			if err := s.runBuild(ctx, opts); err != nil {
				// The task result is shown to clients: no build log or paths.
				id := newErrorID()
				log.Printf("index-path build of %q failed (error %s): %v", name, id, err)
				return fmt.Errorf("indexing failed (error id %s): see the server log", id)
			}
			startWatch()
			progress(1.0, fmt.Sprintf("Index '%s' built successfully from '%s'", name, req.Path))
			return nil
		})
	} else {
		s.goBackground(func() {
			if err := s.runBuild(ctx, opts); err != nil {
				log.Printf("Background index build failed for %s: %v", req.Path, err)
				return
			}
			startWatch()
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "indexing_started",
		"path":   req.Path,
		"index":  name,
	})
}

// buildOptions returns in-process build options for an index using the
// server's current configuration.
func (s *Server) buildOptions(name, docsDir string) indexing.BuildOptions {
	return indexing.BuildOptions{
		Options: indexing.Options{Config: s.cfg()},
		Name:    name,
		DocsDir: docsDir,
	}
}

// runBuild builds an index in-process and, on success, drops any cached
// searcher(s) for it so the next query sees the new data. For dual-model
// builds both "<name>-code" and "<name>-docs" are invalidated.
func (s *Server) runBuild(ctx context.Context, opts indexing.BuildOptions) error {
	// The graph database admits one writer; release the pooled handles so the
	// build can write the graph (they reopen on the next query).
	if s.graphPool != nil {
		for _, n := range []string{opts.Name, opts.Name + "-code", opts.Name + "-docs"} {
			s.graphPool.close(n)
		}
	}
	var out bytes.Buffer
	opts.Stdout = &out
	opts.Stderr = &out
	res, err := indexing.Build(ctx, opts)
	if err != nil {
		if tail := strings.TrimSpace(lastLines(out.String(), 20)); tail != "" {
			return fmt.Errorf("%w: %s", err, tail)
		}
		return err
	}
	s.invalidateSearcher(opts.Name)
	for _, part := range res.Parts {
		s.invalidateSearcher(part.Name)
	}
	return nil
}

// lastLines returns at most n trailing lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
