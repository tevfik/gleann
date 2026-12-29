package indexing

import (
	"context"

	"github.com/tevfik/gleann/internal/graph/indexer"
	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/vault"
	"github.com/tevfik/gleann/pkg/gleann"
)

// applyFileGraph extracts one file and applies its delta. Edge targets are
// classified against the declarations already in the graph: a target declared
// in another file is internal, anything else (third-party, standard library)
// is external. A declaration whose FQN another file holds gets an FQN of its
// own, as in the full build (graph_twins.go).
//
// resolver is the sync's type-checked view of the file's package, or nil for
// the syntactic resolver. A resolver from a partial load re-derives the
// method-set IMPLEMENTS edges only against the interfaces it loaded; the
// file's stored edges to the others are carried over (carryImplements).
// applyFileGraph is applyFileGraphModules without a module index (the fallback
// module name prefixes every file). Kept for callers that only have a
// single-module tree.
func applyFileGraph(ctx context.Context, g *graphstore.SQLite, module, root, absPath, source string, batch map[string]string, resolver *indexer.ExactResolver) error {
	return applyFileGraphModules(ctx, g, nil, module, root, absPath, source, batch, resolver, nil)
}

// fileGraphToDelta is fileGraphToDeltaModules without a module index, for a
// single-module tree.
func fileGraphToDelta(fg indexer.FileGraph, module, hash string, own func(string) bool, internal func(string) bool, members memberIndex) graphstore.FileDelta {
	return fileGraphToDeltaModules(fg, nil, module, hash, own, internal, members)
}

// readDocumentsForFiles reads and chunks only the specified files. It is
// used for incremental updates (watch / sync) where only changed files need
// processing — much faster than re-reading the entire directory. It also
// returns tracker records for the processed files.
//
// A file that cannot be read is skipped: this is the best-effort read. An
// incremental update that must not drop the passages of a changed file it
// could not re-read uses readDocumentsForFilesStrict instead.
func readDocumentsForFiles(ctx context.Context, dir string, filePaths []string, ro ReadOptions, p *printer) ([]gleann.Item, []*PluginDoc, []vault.FileRecord, error) {
	return readDocumentsForFilesMode(ctx, dir, filePaths, ro, p, false)
}

// withIndexRollback runs fn, which rewrites the index <indexDir>/<name>. The
// existing index directory is moved aside first and restored if fn fails, so a
// failure never replaces a working index with a partial or lexical-only one.
//
// The copy survives a killed process: the next run settles it first
// (recoverSyncBackupLocked) instead of deleting it, and a cross-process guard
// keeps a second gleann from "recovering" an index that is being rebuilt.
func withIndexRollback(indexDir, name string, p *printer, fn func() error) error {
	return withIndexRollbackMeta(indexDir, name, p, func(*gleann.IndexMeta) error { return fn() })
}
