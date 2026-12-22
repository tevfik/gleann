package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/gleann"
)

func (s *Server) handleListIndexes(w http.ResponseWriter, r *http.Request) {
	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	clientTarget := r.Header.Get("X-Gleann-Target")
	if clientTarget == "" {
		clientTarget = r.Header.Get("X-Gleann-Index")
	}
	if clientTarget == "" {
		clientTarget = r.URL.Query().Get("target")
	}
	if clientTarget == "" {
		clientTarget = r.URL.Query().Get("index")
	}
	if clientTarget != "" {
		if err := gleann.ValidateName(clientTarget); err != nil {
			writeError(w, http.StatusBadRequest, "invalid client target: "+err.Error())
			return
		}
	}

	tagFilter := r.URL.Query().Get("tag")
	exposedOnly := r.URL.Query().Get("exposed_only") == "true"
	tagEnv := os.Getenv("GLEANN_TAGS")

	filtered := []gleann.IndexMeta{} // [] in the answer, not null
	for _, idx := range indexes {
		if clientTarget != "" && !strings.EqualFold(idx.Name, clientTarget) {
			continue
		}
		if tagFilter != "" && !idx.HasTag(tagFilter) {
			continue
		}
		if exposedOnly && !idx.IsMCPExposed() {
			continue
		}
		// GLEANN_TAGS is an operator-set isolation boundary, not a client
		// filter: it always applies, so no query parameter (the old
		// ?all=true "admin" bypass) can widen the list. This matches
		// isIndexAccessibleMeta and checkIndexAccess on the other paths.
		if tagEnv != "" {
			matched := false
			for _, t := range strings.Split(tagEnv, ",") {
				t = strings.TrimSpace(t)
				if t != "" && idx.HasTag(t) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		filtered = append(filtered, idx)
	}

	cfg, emb := s.cfgAndEmbedder()
	var embedderName string
	if emb != nil {
		embedderName = emb.ModelName()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"indexes":                  filtered,
		"storage":                  indexStorage(cfg.IndexDir, filtered),
		"count":                    len(filtered),
		"current_embedding_model":  embedderName,
		"current_embedding_models": activeEmbeddingModels(embedderName, cfg),
	})
}

// activeEmbeddingModels lists every embedding model the server can search with:
// the general embedder plus the dedicated code/doc models, which are resolved
// per index. Clients use it to decide whether an index needs a rebuild.
func activeEmbeddingModels(general string, cfg gleann.Config) []string {
	var models []string
	seen := make(map[string]bool)
	for _, m := range []string{general, cfg.CodeEmbeddingModel, cfg.DocEmbeddingModel} {
		if m != "" && !seen[m] {
			seen[m] = true
			models = append(models, m)
		}
	}
	return models
}

func (s *Server) handleGetIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	searcher, release, err := s.acquireSearcher(r.Context(), name)
	if err != nil {
		writeSearcherError(w, r, name, err)
		return
	}
	defer release()

	writeJSON(w, http.StatusOK, searcher.Meta())
}

type patchIndexRequest struct {
	Tags        *[]string `json:"tags,omitempty"`
	Description *string   `json:"description,omitempty"`
	MCPExposed  *bool     `json:"mcp_exposed,omitempty"`
}

// indexMissing reports whether err from reading an index's metadata means the
// index does not exist: no metadata file, or a plain file where the index
// directory should be (GET answers 404 for both).
func indexMissing(err error) bool { return indexadmin.IndexMissing(err) }

func (s *Server) handlePatchIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	var req patchIndexRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if req.Tags != nil {
		norm := gleann.NormalizeTags(*req.Tags)
		req.Tags = &norm
		if err := checkRequestedTags(*req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}

	// One read-modify-write under the per-index lock: the metadata is read,
	// changed and written without another update (or a second read of ours)
	// interleaving. A not-exist error from the read is a missing index (404); one
	// from the write (ErrIndexMetaWrite) is a server fault. The tags are checked
	// again on the metadata read under the lock: the index may have been
	// replaced by another tenant's since the check above.
	meta, err := gleann.UpdateIndexMetaIf(s.cfg().IndexDir, name, func(meta *gleann.IndexMeta) error {
		if allowed := allowedTags(); len(allowed) > 0 && !meta.HasAnyTag(allowed) {
			return errIndexForbidden(name)
		}
		if req.Tags != nil {
			meta.Tags = *req.Tags
		}
		if req.Description != nil {
			meta.Description = *req.Description
		}
		if req.MCPExposed != nil {
			meta.MCPExposed = req.MCPExposed
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, indexadmin.ErrAccessDenied) {
			writeError(w, http.StatusForbidden, err.Error())
		} else if indexMissing(err) && !errors.Is(err, gleann.ErrIndexMetaWrite) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("index %q not found", name))
		} else {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to update index metadata: %v", err))
		}
		return
	}

	// Drop the cached searcher so the next request reloads it with the new
	// metadata (mutating the shared searcher in place would race with
	// concurrent readers).
	s.invalidateSearcher(name)

	writeJSON(w, http.StatusOK, meta)
}

// deleteLockTimeout bounds how long a delete waits for a running auto-sync to
// stop and for the index lock.
const deleteLockTimeout = 30 * time.Second

func (s *Server) deleteIndex(ctx context.Context, name string) (bool, error) {
	existed, err := indexadmin.DeleteIndex(ctx, s.cfg().IndexDir, name, indexadmin.DeleteHooks{
		StopWatch: func(wctx context.Context) (func(), error) {
			ai := s.getAutoIndexer()
			if ai == nil {
				return nil, nil
			}
			watchedDir := ai.WatchedDir(name)
			stopCtx, wcancel := context.WithTimeout(wctx, deleteLockTimeout)
			werr := ai.UnwatchAndWait(stopCtx, name)
			wcancel()
			if werr != nil {
				if watchedDir != "" {
					if err := ai.Watch(name, watchedDir); err != nil {
						log.Printf("delete %q: could not restore the watch on %s: %v", name, watchedDir, err)
					}
				}
				return nil, fmt.Errorf("index is being synced, retry shortly: %w", werr)
			}
			return func() {
				if watchedDir == "" {
					return
				}
				if err := ai.Watch(name, watchedDir); err != nil {
					log.Printf("delete %q: could not restore the watch on %s: %v", name, watchedDir, err)
				}
			}, nil
		},
		// The index may have been replaced by another tenant's while the
		// delete waited for the lock.
		Authorize:    func() error { return s.checkIndexTags(name) },
		MarkDeleting: func() func() { return s.markDeleting(name) },
		BeforeRemove: func() {
			if s.deleteHook != nil {
				s.deleteHook(name)
			}
		},
		Invalidate: func() {
			s.invalidateSearcher(name)
			if s.graphPool != nil {
				s.graphPool.close(name)
			}
		},
	})
	if !existed || err != nil {
		return existed, err
	}
	serverMetrics.RecordDelete()
	notifyWebhooks("index_deleted", map[string]any{
		"index": name,
	})
	return true, nil
}

func (s *Server) handleDeleteIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if s.denyIndexAccess(w, r, name) {
		return
	}

	existed, err := s.deleteIndex(r.Context(), name)
	// An error comes first: when the index directory cannot be read, existed is
	// false without the index being known to be missing.
	if err != nil {
		if errors.Is(err, indexadmin.ErrAccessDenied) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if errors.Is(err, indexadmin.ErrBusy) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		what := "delete failed"
		if errors.Is(err, gleann.ErrNotAnIndex) {
			what = "delete failed: the directory is not a gleann index (it holds files gleann did not write); remove it by hand"
		}
		writeInternalError(w, http.StatusInternalServerError, what, err)
		return
	}
	if !existed {
		writeError(w, http.StatusNotFound, fmt.Sprintf("index %q not found", name))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "deleted",
		"name":   name,
	})
}
