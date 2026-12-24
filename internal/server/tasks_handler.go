package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/gleann"
)

// mountBackgroundTasks registers background task API endpoints on the given mux.
func (s *Server) mountBackgroundTasks(mux *http.ServeMux) {
	if s.bgManager == nil {
		return
	}
	mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	mux.HandleFunc("DELETE /api/tasks", s.handleCleanupTasks)
}

// taskVisible reports whether the request may see a task. A client that is
// restricted to some indexes does not see the work on the others.
func (s *Server) taskVisible(r *http.Request, t *background.Task) bool {
	if !clientRestricted(r) {
		return true
	}
	if t.Index == "" {
		return t.Type != background.TaskTypeAutoIndex && t.Type != background.TaskTypeReIndex
	}
	if s.checkClientTarget(r, t.Index) != nil {
		return false
	}
	meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, t.Index)
	if err != nil {
		// The first build of an index has no metadata yet.
		return indexadmin.IndexMissing(err)
	}
	return s.isIndexAccessibleMeta(meta)
}

// handleListTasks returns all background tasks, optionally filtered by status.
func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	status := background.TaskStatus(r.URL.Query().Get("status"))
	tasks := s.bgManager.List(status)
	tasks = slices.DeleteFunc(tasks, func(t background.Task) bool { return !s.taskVisible(r, &t) })
	if tasks == nil {
		tasks = []background.Task{}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"tasks": tasks,
		"count": len(tasks),
	})
}

// handleGetTask returns a single task by ID.
func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task := s.bgManager.Get(id)
	if task == nil || !s.taskVisible(r, task) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(task)
}

// handleCleanupTasks removes completed/failed tasks older than 1 hour.
func (s *Server) handleCleanupTasks(w http.ResponseWriter, r *http.Request) {
	removed := s.bgManager.Cleanup(1 * time.Hour)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"removed": removed,
	})
}
