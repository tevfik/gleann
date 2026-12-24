package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/pathpolicy"
)

// allowedRoots returns the directories a client may ask the server to index or
// read: GLEANN_ALLOWED_ROOTS (path-list separated), else allowed_roots from the
// config, else the user's home directory.
func (s *Server) allowedRoots() []string {
	if env := strings.TrimSpace(os.Getenv("GLEANN_ALLOWED_ROOTS")); env != "" {
		return pathpolicy.DefaultRoots(filepath.SplitList(env))
	}
	return pathpolicy.DefaultRoots(s.cfg().AllowedRoots)
}

// readSourceFile reads a source of /update; tests replace it.
var readSourceFile = os.ReadFile

// resolveClientPath resolves a client-supplied path that must lie inside the
// allowed roots and outside gleann's own data (indexadmin.PrivatePaths). With
// tree set, a directory that contains such data is refused too.
func (s *Server) resolveClientPath(p string, tree bool) (string, error) {
	return pathpolicy.ContainOutside(p, s.allowedRoots(), indexadmin.PrivatePaths(s.cfg().IndexDir), tree)
}

// clientRestricted reports whether the request may see only some indexes:
// GLEANN_TAGS is set or the client is pinned to one.
func clientRestricted(r *http.Request) bool {
	return len(allowedTags()) > 0 || !clientpin.FromRequest(r).Empty()
}

// containClientPath is resolveClientPath for a directory that is going to be
// indexed. On refusal it writes a 403 with the reason and returns false. A
// restricted client may not name a directory around gleann's data either:
// indexing it would read the indexes of others.
func (s *Server) containClientPath(w http.ResponseWriter, r *http.Request, p string) (string, bool) {
	resolved, err := s.resolveClientPath(p, clientRestricted(r))
	if errors.Is(err, pathpolicy.ErrPrivate) {
		writeError(w, http.StatusForbidden, fmt.Sprintf("path %q holds gleann's own data (settings, indexes, memory), which cannot be indexed; name a directory without it", p))
		return "", false
	}
	if err != nil {
		writeError(w, http.StatusForbidden, fmt.Sprintf("path %q is not inside the directories this server may read; add its parent to allowed_roots in config.json (or GLEANN_ALLOWED_ROOTS)", p))
		return "", false
	}
	return resolved, true
}
