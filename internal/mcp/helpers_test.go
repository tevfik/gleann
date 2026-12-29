package mcp

import (
	"context"

	"github.com/tevfik/gleann/pkg/gleann"
)

// resolveIndexName tries to auto-detect an exposed index name if none is provided.
// It checks GLEANN_INDEX, exact/ancestor SourceDir match for cwd, basename match,
// and single exposed index fallback.
func (s *Server) resolveIndexName() string { return s.resolveIndexNameCtx(context.Background()) }

// serverInstructionsFor returns the initialize instructions for the resolved
// tools profile (Config.ToolsProfile, or GLEANN_TOOLS, or "core"). Every tool
// name it emits is registered for that profile.
func serverInstructionsFor(profile string) string {
	return serverInstructionsWithDocs(profile, "")
}

// serverInstructionsWithDocs is serverInstructionsFor plus a summary of the
// converted documents the configured indexes hold ("docs: 92 pdf, 14 audio"),
// which is added when it is not empty (see documentSummary).
func serverInstructionsWithDocs(profile, docSummary string) string {
	return serverInstructionsWithDocsClean(profile, docSummary, false)
}

// acquireSearcher returns the cached searcher for name (loading it when
// needed) and a release func the caller must call exactly once when done. A
// searcher replaced or evicted while borrowed stays open until its last
// borrower releases it.
func (s *Server) acquireSearcher(name string) (*gleann.LeannSearcher, func(), error) {
	return s.acquireSearcherCtx(context.Background(), name)
}

// get returns the open graph of an index without holding a borrower refcount,
// so close/closeAll release it immediately. Production handlers use borrow.
func (p *graphPool) get(name string) (analysisGraph, error) {
	db, release, err := p.borrow(name)
	if release != nil {
		release()
	}
	return db, err
}
