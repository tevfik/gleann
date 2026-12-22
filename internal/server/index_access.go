package server

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/pkg/gleann"
)

// checkClientTarget validates whether a request with a client target constraint
// (via X-Gleann-Target / X-Gleann-Index header or ?target= / ?index= query parameter)
// is permitted to access the requested index.
func (s *Server) checkClientTarget(r *http.Request, indexName string) error {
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
	if clientTarget != "" && !strings.EqualFold(clientTarget, indexName) {
		return fmt.Errorf("access denied: client target is restricted to %q, cannot access index %q", clientTarget, indexName)
	}
	return nil
}

// isIndexAccessibleMeta returns true if an index is public (MCP exposed) and matches GLEANN_TAGS if configured.
func (s *Server) isIndexAccessibleMeta(meta *gleann.IndexMeta) bool {
	if meta == nil {
		return false
	}
	if !meta.IsMCPExposed() {
		return false
	}
	tagEnv := os.Getenv("GLEANN_TAGS")
	if tagEnv != "" {
		matched := false
		for _, t := range strings.Split(tagEnv, ",") {
			t = strings.TrimSpace(t)
			if t != "" && meta.HasTag(t) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// isIndexAccessible checks if the named index exists and satisfies accessibility/governance rules.
func (s *Server) isIndexAccessible(name string) bool {
	if gleann.ValidateName(name) != nil {
		return false
	}
	meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, name)
	if err != nil {
		if len(allowedTags()) > 0 {
			// Fail closed: the tag rule cannot be evaluated without readable metadata.
			return false
		}
		// Fallback for mock or test indexes where directory exists or graphPool has it
		if s.graphPool != nil && s.graphPool.has(name) {
			return true
		}
		indexPath := filepath.Join(s.cfg().IndexDir, name)
		if fi, serr := os.Stat(indexPath); serr == nil && fi.IsDir() {
			return true
		}
		return false
	}
	return s.isIndexAccessibleMeta(meta)
}

// firstAccessibleIndexName returns the first index that is public and satisfies GLEANN_TAGS.
func (s *Server) firstAccessibleIndexName() string {
	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err != nil {
		return ""
	}
	for _, idx := range indexes {
		if s.isIndexAccessibleMeta(&idx) {
			return idx.Name
		}
	}
	return ""
}

// allowedTags returns the tags GLEANN_TAGS restricts the server to.
func allowedTags() []string { return indexadmin.AllowedTags() }

// errIndexForbidden: see indexadmin.ErrIndexForbidden.
func errIndexForbidden(indexName string) error { return indexadmin.ErrIndexForbidden(indexName) }

// checkIndexAccess verifies both client target constraints and server-side tag isolation rules.
// With GLEANN_TAGS set it fails closed: an index that does not exist, or whose
// metadata cannot be read, is refused exactly like one whose tags do not
// match (same message); the real cause is only logged. This applies to every
// index-scoped route, reads and writes.
func (s *Server) checkIndexAccess(r *http.Request, indexName string) error {
	if err := s.checkClientTarget(r, indexName); err != nil {
		return err
	}
	return s.checkIndexTags(indexName)
}

// checkIndexTags is the GLEANN_TAGS half of checkIndexAccess.
func (s *Server) checkIndexTags(indexName string) error {
	allowed := allowedTags()
	if len(allowed) == 0 {
		return nil
	}
	meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, indexName)
	if err != nil {
		if !indexMissing(err) {
			log.Printf("access check for index %q: %v", indexName, err)
		}
		return errIndexForbidden(indexName)
	}
	if !meta.HasAnyTag(allowed) {
		return errIndexForbidden(indexName)
	}
	return nil
}

// checkRequestedTags limits the tags a restricted client may set (build,
// PATCH): every one must be in the GLEANN_TAGS set, and at least one must
// remain, so the client can neither move an index into another tenant nor
// make it vanish from its own view. Unrestricted servers accept any tags.
func checkRequestedTags(tags []string) error {
	allowed := allowedTags()
	if len(allowed) == 0 {
		return nil
	}
	set := gleann.IndexMeta{Tags: allowed}
	n := 0
	for _, t := range tags {
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "@")) == "" {
			continue
		}
		if !set.HasTag(t) {
			return fmt.Errorf("access denied: tags must stay within the allowed set (%s)", os.Getenv("GLEANN_TAGS"))
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("access denied: at least one of the allowed tags (%s) must stay on the index", os.Getenv("GLEANN_TAGS"))
	}
	return nil
}

// checkIndexCreateAccess is checkIndexAccess for a request that may create
// the index (build). Under GLEANN_TAGS, an index that does not exist may be
// created when the request assigns at least one allowed tag; without one it is
// refused like any forbidden index. An existing index follows the normal rule.
// An unreadable one is refused (fail closed).
func (s *Server) checkIndexCreateAccess(r *http.Request, indexName string, reqTags []string) error {
	if err := s.checkClientTarget(r, indexName); err != nil {
		return err
	}
	return s.checkIndexCreateTags(indexName, reqTags)
}

// checkIndexCreateTags is the GLEANN_TAGS half of checkIndexCreateAccess. It
// does not need the request, so a build that runs after the response can
// repeat it.
func (s *Server) checkIndexCreateTags(indexName string, reqTags []string) error {
	allowed := allowedTags()
	if len(allowed) == 0 {
		return nil
	}
	_, err := gleann.GetIndexMeta(s.cfg().IndexDir, indexName)
	if indexMissing(err) {
		if (gleann.IndexMeta{Tags: reqTags}).HasAnyTag(allowed) {
			return nil
		}
		return errIndexForbidden(indexName)
	}
	return s.checkIndexTags(indexName)
}

// checkMemoryVectorsAccess guards the index that mirrors the memory entities
// of indexName (see indexadmin.CheckMemoryVectorsAccess).
func (s *Server) checkMemoryVectorsAccess(indexName string) error {
	return indexadmin.CheckMemoryVectorsAccess(s.cfg().IndexDir, indexName)
}

// denyIndexAccess answers 403 and reports true when the request may not use
// the index (see checkIndexAccess).
func (s *Server) denyIndexAccess(w http.ResponseWriter, r *http.Request, name string) bool {
	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return true
	}
	return false
}
