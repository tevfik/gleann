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
	"strings"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

// getAutoIndexer returns the auto-indexer (may be nil).
func (s *Server) getAutoIndexer() *background.AutoIndexer {
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	return s.autoIndexer
}

// startAutoIndexer initializes the background auto-indexer.
// It reads GLEANN_AUTO_INDEX_DIRS (format: "name1:dir1,name2:dir2") to
// determine which indexes to watch for file changes.
func (s *Server) startAutoIndexer() {
	ai, err := s.newAutoIndexer()
	if err != nil {
		log.Printf("auto-indexer: init failed: %v", err)
		return
	}

	dirsEnv := os.Getenv("GLEANN_AUTO_INDEX_DIRS")
	if dirsEnv != "" {
		for _, pair := range strings.Split(dirsEnv, ",") {
			parts := strings.SplitN(strings.TrimSpace(pair), ":", 2)
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				continue
			}
			if err := ai.Watch(parts[0], parts[1]); err != nil {
				log.Printf("auto-indexer: watch env %q→%q failed: %v", parts[0], parts[1], err)
			} else {
				log.Printf("auto-indexer: watching env %q → %s", parts[0], parts[1])
				if _, err := gleann.GetIndexMeta(s.cfg().IndexDir, parts[0]); err == nil {
					ai.Resync(parts[0])
				}
			}
		}
	}

	// Also watch indexes that have AutoWatch = true in their metadata
	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err == nil {
		for _, idx := range indexes {
			if idx.AutoWatch && idx.SourceDir != "" {
				dir, err := s.recordedDir(idx.SourceDir)
				if err == nil {
					err = ai.Watch(idx.Name, dir)
				}
				if err != nil {
					log.Printf("auto-indexer: persistent watch %q→%q failed: %v", idx.Name, idx.SourceDir, err)
				} else {
					log.Printf("auto-indexer: watching persistent %q → %s", idx.Name, dir)
					// What changed while the server was not running.
					ai.Resync(idx.Name)
				}
			}
		}
	}

	// Start even with no watches yet: handleWatch adds watches to this same
	// indexer later, and its loops must already be running. The lifetime
	// context makes Stop cancel any sync the watcher started.
	ai.Start(s.lifetime())
	// Keep the autoIndexer around (even with no watches) so we can add
	// watches dynamically later.
	s.aiMu.Lock()
	s.autoIndexer = ai
	s.aiMu.Unlock()
}

// recordedDir is the directory to watch for a recorded source directory. An
// absolute one is used as it is. A relative one (recorded by a command line
// build, or by a watch of an older version) means a directory under the
// server's working directory, whatever that is now, so it is resolved and held
// to allowed_roots.
func (s *Server) recordedDir(dir string) (string, error) {
	if filepath.IsAbs(dir) {
		return dir, nil
	}
	resolved, err := pathpolicy.Contain(dir, s.allowedRoots())
	if err != nil {
		return "", fmt.Errorf("the recorded directory is relative and does not resolve inside allowed_roots: %w", err)
	}
	return resolved, nil
}

// newAutoIndexer creates the server's auto-indexer with the real sync
// callback wired (watch changes are synced into the index, not just counted).
func (s *Server) newAutoIndexer() (*background.AutoIndexer, error) {
	return background.NewAutoIndexer(s.bgManager, background.AutoIndexConfig{
		IndexDir:    s.cfg().IndexDir,
		ExcludeDirs: gleannDataDirs(),
		OnChange:    s.autoSyncOnChange,
		IsBusy: func(err error) bool {
			return errors.Is(err, indexing.ErrIndexLocked) || errors.Is(err, store.ErrLockTimeout)
		},
	})
}

// gleannDataDirs lists the directories gleann itself writes to besides the
// index directory (config and models, memory, conversations, caches, packs).
// A watched source tree that contains one of them must not sync on gleann's
// own writes.
func gleannDataDirs() []string {
	var dirs []string
	if d, err := configpath.GetConfigDir(); err == nil {
		dirs = append(dirs, d)
	}
	dirs = append(dirs, filepath.Dir(memory.DefaultStorePath()))
	for _, k := range []string{"GLEANN_CONVERSATIONS_DIR", "GLEANN_MULTIMODAL_CACHE_DIR", "GLEANN_PACKS_DIR"} {
		if v := os.Getenv(k); v != "" {
			dirs = append(dirs, v)
		}
	}
	return dirs
}

// autoSyncOnChange is the AutoIndexer's OnChange: autoSyncIndex, or the test
// hook that replaces it.
func (s *Server) autoSyncOnChange(ctx context.Context, indexName string, files []string) error {
	if s.autoSyncHook != nil {
		return s.autoSyncHook(ctx, indexName, files)
	}
	return s.autoSyncIndex(ctx, indexName, files)
}

// autoSyncIndex applies one batch of watched file changes to an existing
// index (the AutoIndexer's OnChange). It runs the same incremental sync as
// `gleann index sync`, limited to the changed paths, under the server
// lifetime context; on success the cached searcher is dropped so the next
// query sees the new passages. A busy index lock is returned as
// indexing.ErrIndexLocked so the watcher re-queues the batch and retries.
func (s *Server) autoSyncIndex(ctx context.Context, indexName string, files []string) error {
	cfg := s.cfg()
	// The watched directory wins (an env watch may differ from the recorded
	// source); fall back to the index's recorded SourceDir.
	docsDir := ""
	if ai := s.getAutoIndexer(); ai != nil {
		docsDir = ai.WatchedDir(indexName)
	}
	if docsDir == "" {
		meta, err := gleann.GetIndexMeta(cfg.IndexDir, indexName)
		if err != nil {
			if s.dropIfGone(indexName, err) {
				return nil
			}
			return fmt.Errorf("looking up index %q: %w", indexName, err)
		}
		docsDir = meta.SourceDir
	}
	if docsDir == "" {
		return fmt.Errorf("%w: %q", indexing.ErrNoSourceDir, indexName)
	}

	// The graph database admits one writer; release the pooled handles so
	// the sync can write the graph (they reopen on the next query).
	if s.graphPool != nil {
		s.graphPool.close(indexName)
	}
	var out bytes.Buffer
	opts := indexing.SyncOptions{
		Options: indexing.Options{Config: cfg, Stdout: &out, Stderr: &out},
		Name:    indexName,
		DocsDir: docsDir,
	}
	res, err := indexing.SyncChanged(ctx, opts, files)
	if res != nil || errors.Is(err, indexing.ErrGraphUpdate) {
		// A sync that failed after updating the passages (graph write) still
		// changed what a search returns: drop the cached searcher either way.
		s.invalidateSearcher(indexName)
	}
	if err != nil {
		if s.dropIfGone(indexName, err) {
			return nil
		}
		if tail := strings.TrimSpace(lastLines(out.String(), 20)); tail != "" {
			return fmt.Errorf("%w: %s", err, tail)
		}
		return err
	}
	if !res.UpToDate {
		log.Printf("auto-index: synced %q (%d changed, %d deleted)", indexName, len(res.Changed), len(res.Deleted))
	}
	for _, sk := range res.Skipped {
		log.Printf("auto-index: %q: skipped %s: %v", indexName, sk.Path, sk.Err)
	}
	return nil
}

// dropIfGone stops watching an index that no longer exists (deleted by
// another process) and reports true, so its changes stop producing failing
// tasks.
func (s *Server) dropIfGone(indexName string, err error) bool {
	if !errors.Is(err, gleann.ErrIndexNotFound) && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if _, serr := os.Lstat(filepath.Join(s.cfg().IndexDir, indexName)); !indexMissing(serr) {
		return false
	}
	if ai := s.getAutoIndexer(); ai != nil {
		ai.Unwatch(indexName)
	}
	log.Printf("auto-index: %q no longer exists, watch dropped", indexName)
	return true
}

// updateAccessibleMeta changes the metadata of an index and checks its tags
// again under the metadata lock: the index may have been replaced by another
// tenant's since the request was checked.
func (s *Server) updateAccessibleMeta(name string, update func(*gleann.IndexMeta)) error {
	_, err := gleann.UpdateIndexMetaIf(s.cfg().IndexDir, name, func(meta *gleann.IndexMeta) error {
		if allowed := allowedTags(); len(allowed) > 0 && !meta.HasAnyTag(allowed) {
			return errIndexForbidden(name)
		}
		update(meta)
		return nil
	})
	return err
}

// handleWatch toggles watch state for an index
func (s *Server) handleWatch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if s.denyIndexAccess(w, r, name) {
		return
	}

	var req struct {
		Enable *bool  `json:"enable"`
		Dir    string `json:"dir"` // Required if enable=true and not already set
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// A body without "enable" (for example only {"dir": ...}) used to mean
	// false: it silently turned the watch off and answered 200 watch:false.
	if req.Enable == nil {
		writeError(w, http.StatusBadRequest, `"enable" is required: send {"enable": true} to start watching or {"enable": false} to stop`)
		return
	}
	enable := *req.Enable

	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list indexes")
		return
	}
	var targetMeta *gleann.IndexMeta
	for i := range indexes {
		if indexes[i].Name == name {
			targetMeta = &indexes[i]
			break
		}
	}
	if targetMeta == nil {
		writeError(w, http.StatusNotFound, "index not found")
		return
	}

	if enable {
		dirToWatch := req.Dir
		if dirToWatch == "" {
			dirToWatch = targetMeta.SourceDir
		}
		if dirToWatch == "" {
			writeError(w, http.StatusBadRequest, "no directory provided or configured to watch")
			return
		}
		// A client-supplied directory is indexed on every change, so it is
		// held to allowed_roots, and what is watched and recorded is the path
		// that was checked: the raw one could be relative, or a symlink that
		// is pointed elsewhere later. The index's own recorded SourceDir is
		// only checked when it is relative.
		if req.Dir != "" || !filepath.IsAbs(dirToWatch) {
			resolved, ok := s.containClientPath(w, dirToWatch)
			if !ok {
				return
			}
			dirToWatch = resolved
		}

		s.aiMu.Lock()
		ai := s.autoIndexer
		if ai == nil {
			var err error
			ai, err = s.newAutoIndexer()
			if err != nil {
				s.aiMu.Unlock()
				writeError(w, http.StatusInternalServerError, "failed to start auto-indexer")
				return
			}
			s.autoIndexer = ai
			ai.Start(s.lifetime())
		}
		s.aiMu.Unlock()

		if err := ai.Watch(name, dirToWatch); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to watch dir: "+err.Error())
			return
		}

		ai.Resync(name) // what changed since the last sync
		if err := s.updateAccessibleMeta(name, func(meta *gleann.IndexMeta) {
			meta.AutoWatch = true
			meta.SourceDir = dirToWatch
		}); err != nil {
			if errors.Is(err, indexadmin.ErrAccessDenied) {
				ai.Unwatch(name)
				writeError(w, http.StatusForbidden, err.Error())
				return
			}
			log.Printf("watch %q: metadata not written: %v", name, err)
			writeError(w, http.StatusServiceUnavailable, "watching started but the index metadata could not be updated; retry")
			return
		}
	} else {
		err := s.updateAccessibleMeta(name, func(meta *gleann.IndexMeta) {
			meta.AutoWatch = false
		})
		if errors.Is(err, indexadmin.ErrAccessDenied) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if ai := s.getAutoIndexer(); ai != nil {
			ai.Unwatch(name)
		}
		if err != nil {
			log.Printf("unwatch %q: metadata not written: %v", name, err)
			writeError(w, http.StatusServiceUnavailable, "watching stopped but the index metadata could not be updated; retry")
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "watch": enable})
}
