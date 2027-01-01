package indexing

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/vault"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/walker"

	// Register the vector backends so the library is self-contained.
	_ "github.com/tevfik/gleann/pkg/backends"
)

// ErrNoDocuments is returned by Build when the source directory contains no
// indexable content.
var ErrNoDocuments = errors.New("no documents found")

// ErrIndexExists is returned by a build with NewIndexOnly when the index
// already holds passages.
var ErrIndexExists = errors.New("index already has passages")

// ErrIndexLeftBehind marks the error of a failed NewIndexOnly build that could
// not take its work back: an index with passages is still there (the directory
// held other files, so the build did not own it; or removing it failed). The
// caller must not promise that no index exists.
var ErrIndexLeftBehind = errors.New("a partly built index was left behind")

// UploadDirPrefix begins the name of the temporary directory that an upload's
// file is indexed from.
const UploadDirPrefix = "gleann_upload_"

// LeftByUpload reports whether an index is what an upload left when its process
// was killed or the power went away: the passages without their vectors, made from
// a file that is gone. Nobody was told that this index exists, and nothing but the
// same upload again can finish it. While the upload still runs it holds the index lock.
func LeftByUpload(meta *gleann.IndexMeta) bool {
	return meta.VectorsUnfinished() && strings.HasPrefix(filepath.Base(meta.SourceDir), UploadDirPrefix)
}

// BuildOptions configures Build.
type BuildOptions struct {
	Options

	// Name of the index to create. Required.
	Name string
	// DocsDir is the source directory to index. Required.
	DocsDir string

	// InstantOnly builds only the lexical (BM25) index, skipping embeddings.
	InstantOnly bool
	// Graph additionally builds the AST/document graph (treesitter builds).
	Graph bool
	// GraphReport writes GRAPH_REPORT.md into DocsDir after a graph build.
	GraphReport bool

	// Tags, Description and MCPExposed are persisted into the index meta.
	Tags        []string
	Description string
	MCPExposed  *bool

	// CodeModel / DocModel (and optional CodeProvider / DocProvider) select
	// specialised embedding models and providers per role. When Mode is ModeAll
	// and both roles are configured (either both models, or distinct providers),
	// Build produces two indexes, "<Name>-code" (ModeCode) and "<Name>-docs"
	// (ModeDocs). With ModeCode / ModeDocs the matching model and provider
	// replace Config.EmbeddingModel / Config.EmbeddingProvider.
	CodeModel    string
	DocModel     string
	CodeProvider string
	DocProvider  string

	// ReplacesIndex builds the index anew (`index rebuild`): an existing index
	// of this name, also one in the old store format, is moved aside for the
	// build, deleted when the build succeeded and put back when it failed. The
	// name is not held to the rule for new indexes (gleann.CheckNewIndexName).
	// Nothing of the old index is carried over, except files in its directory
	// that gleann did not write.
	ReplacesIndex bool

	// StrictReads makes a source that cannot be read, including one whose
	// document plugin failed, fail the build instead of being read by the
	// native reader or skipped. For a build of one explicit file (a REST
	// upload) whose caller can retry; it also gives a plugin that does not
	// start one more start attempt. Directory builds leave it off.
	StrictReads bool

	// JustWritten says that the files of DocsDir were only written for this build, as
	// that of an upload is, so that the time they were written is not the date of
	// the document (gleann.WithoutFileTimes).
	JustWritten bool

	// NewIndexOnly makes the build create the index and nothing else: under the
	// index lock it fails with ErrIndexExists if the index already holds
	// passages (it never replaces them), and when it fails it removes what it
	// created, but only if the index directory did not exist when the lock was
	// taken, so an index another request or process built stays. For a REST
	// upload. What an earlier upload left unfinished (LeftByUpload) counts as no index.
	NewIndexOnly bool
	// BeforeDiscard, with NewIndexOnly, runs under the index lock right before
	// a failed build's index is removed: the caller drops what it holds open
	// on the index (a cached searcher, a graph handle), which Windows would
	// not let the removal delete.
	BeforeDiscard func()
	// BeforeCommit, with NewIndexOnly, runs under the index lock as the last
	// step of a build that succeeded. An error fails the build, so the new
	// index is discarded: a caller whose request ended meanwhile (deadline,
	// disconnect) says so here and no index is left that the client never
	// heard of.
	BeforeCommit func() error

	// Authorize, when set, is called with the name of each index the build is
	// about to write (see IndexNames), under that index's lock and before
	// anything is written to it. An error fails the build with the index
	// untouched. For a server whose build runs later than the request it
	// checked: the index may have changed hands in between.
	Authorize func(name string) error

	// Estimate is an optional pre-computed job estimate (used to scale
	// byte-based progress). It is computed when nil.
	Estimate *gleann.JobEstimate
}

// dual reports whether Build makes two role indexes instead of Name.
func (o *BuildOptions) dual() bool {
	return o.mode() == ModeAll &&
		((o.CodeModel != "" && o.DocModel != "") ||
			(o.CodeProvider != "" && o.DocProvider != "" && o.CodeProvider != o.DocProvider))
}

// IndexNames lists the indexes Build writes for these options: Name, or
// "<Name>-code" and "<Name>-docs" for a dual-model build, which does not write
// Name itself.
func (o *BuildOptions) IndexNames() []string {
	if o.dual() {
		return []string{o.Name + "-code", o.Name + "-docs"}
	}
	return []string{o.Name}
}

// setGovernance adds the tags, description and MCP exposure of the options to
// the metadata of an index.
func (o *BuildOptions) setGovernance(meta *gleann.IndexMeta) {
	for _, t := range o.Tags {
		t = strings.TrimSpace(t)
		if t != "" && !meta.HasTag(t) {
			meta.Tags = append(meta.Tags, strings.TrimPrefix(t, "@"))
		}
	}
	if o.Description != "" {
		meta.Description = o.Description
	}
	if o.MCPExposed != nil {
		exp := *o.MCPExposed
		meta.MCPExposed = &exp
	}
}

// BuildResult describes a completed build.
type BuildResult struct {
	Name    string
	DocsDir string
	// Chunks is the number of passages written.
	Chunks int
	// PluginDocs are the structured documents collected for graph indexing.
	PluginDocs []*PluginDoc
	Elapsed    time.Duration
	// CacheHits / CacheLookups report embedding cache effectiveness.
	CacheHits    int
	CacheLookups int
	// NativeFallbacks counts files whose document plugin failed and that the
	// native reader read instead (best-effort reads).
	NativeFallbacks int
	// GraphReportPath is set when a graph report was written.
	GraphReportPath string
	Estimate        *gleann.JobEstimate
	// Parts holds the per-index results of a dual-model build.
	Parts []*BuildResult
}

// Build builds a new index (passages, lexical index and — unless
// InstantOnly — vector embeddings), records index metadata, optionally
// builds the code graph, and saves the Merkle manifest used by Sync.
//
// Build is safe for concurrent use; builds of the same index are
// serialised within the process. Cancelling ctx aborts the read and
// embedding phases.
func Build(ctx context.Context, opts BuildOptions) (*BuildResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Name == "" {
		return nil, errors.New("index name required")
	}
	if opts.DocsDir == "" {
		return nil, errors.New("source directory required")
	}

	switch opts.mode() {
	case ModeAll:
		if opts.dual() {
			return buildDual(ctx, opts)
		}
	case ModeCode:
		if opts.CodeModel != "" {
			opts.Config.EmbeddingModel = opts.CodeModel
		}
		if opts.CodeProvider != "" {
			if opts.CodeProvider != opts.Config.EmbeddingProvider {
				opts.Embedder = nil
			}
			opts.Config.EmbeddingProvider = opts.CodeProvider
		}
	case ModeDocs:
		if opts.DocModel != "" {
			opts.Config.EmbeddingModel = opts.DocModel
		}
		if opts.DocProvider != "" {
			if opts.DocProvider != opts.Config.EmbeddingProvider {
				opts.Embedder = nil
			}
			opts.Config.EmbeddingProvider = opts.DocProvider
		}
	}
	return buildOne(ctx, opts)
}

// buildDual builds <name>-code and <name>-docs in two targeted passes.
func buildDual(ctx context.Context, opts BuildOptions) (*BuildResult, error) {
	codeModel := opts.CodeModel
	if codeModel == "" {
		codeModel = opts.Config.EmbeddingModel
	}
	docModel := opts.DocModel
	if docModel == "" {
		docModel = opts.Config.EmbeddingModel
	}
	codeProv := opts.CodeProvider
	if codeProv == "" {
		codeProv = opts.Config.EmbeddingProvider
	}
	docProv := opts.DocProvider
	if docProv == "" {
		docProv = opts.Config.EmbeddingProvider
	}

	p := opts.printer()
	p.Printf("⚡ Dual-model mode active:\n")
	if opts.CodeProvider != "" {
		p.Printf("   💻 Code model: %s (%s)\n", codeModel, codeProv)
	} else {
		p.Printf("   💻 Code model: %s\n", codeModel)
	}
	if opts.DocProvider != "" {
		p.Printf("   📄 Docs model: %s (%s)\n\n", docModel, docProv)
	} else {
		p.Printf("   📄 Docs model: %s\n\n", docModel)
	}

	start := time.Now()
	res := &BuildResult{Name: opts.Name, DocsDir: opts.DocsDir}
	names := opts.IndexNames()

	code := opts
	code.Name = names[0]
	code.Mode = ModeCode
	code.Config.EmbeddingModel = codeModel
	if codeProv != opts.Config.EmbeddingProvider {
		code.Embedder = nil
	}
	code.Config.EmbeddingProvider = codeProv
	code.CodeModel, code.DocModel = "", ""
	code.CodeProvider, code.DocProvider = "", ""
	p.Printf("📦 Step 1/2: Building code index %q...\n", code.Name)
	codeRes, err := buildOne(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("code index %q: %w", code.Name, err)
	}

	docs := opts
	docs.Name = names[1]
	docs.Mode = ModeDocs
	docs.Config.EmbeddingModel = docModel
	if docProv != opts.Config.EmbeddingProvider {
		docs.Embedder = nil
	}
	docs.Config.EmbeddingProvider = docProv
	docs.CodeModel, docs.DocModel = "", ""
	docs.CodeProvider, docs.DocProvider = "", ""
	p.Printf("\n📦 Step 2/2: Building docs index %q...\n", docs.Name)
	docsRes, err := buildOne(ctx, docs)
	if err != nil {
		return nil, fmt.Errorf("docs index %q: %w", docs.Name, err)
	}

	p.Printf("\n🎉 Dual-index build complete for %q!\n", opts.Name)
	p.Printf("   💻 Code index: %s-code\n", opts.Name)
	p.Printf("   📄 Docs index: %s-docs\n", opts.Name)

	res.Parts = []*BuildResult{codeRes, docsRes}
	res.Chunks = codeRes.Chunks + docsRes.Chunks
	res.NativeFallbacks = codeRes.NativeFallbacks + docsRes.NativeFallbacks
	res.Elapsed = time.Since(start)
	return res, nil
}

func buildOne(ctx context.Context, opts BuildOptions) (_ *BuildResult, buildErr error) {
	p := opts.printer()
	cfg, name := opts.Config, opts.Name

	// Before the lock: its file is named after the index, so a name with a path
	// in it would create a file outside the index directory.
	if err := gleann.CheckIndexPathName(name); err != nil {
		return nil, err
	}
	if !opts.ReplacesIndex {
		if err := gleann.CheckNewIndexName(cfg.IndexDir, name); err != nil {
			return nil, err
		}
		// An index in the old store format is converted (index migrate) or
		// replaced (index rebuild), never overwritten by a build.
		if err := gleann.CheckStoreFormat(cfg.IndexDir, name); err != nil {
			return nil, err
		}
	}
	unlock, err := acquireIndexLock(ctx, cfg.IndexDir, name)
	if err != nil {
		return nil, err
	}
	// removeLockFile is set when a failed new-index build removed its index:
	// the lock file then goes too.
	removeLockFile := false
	defer func() { unlock(removeLockFile) }()

	if opts.Authorize != nil {
		if err := opts.Authorize(name); err != nil {
			return nil, err
		}
	}

	if opts.ReplacesIndex {
		var res *BuildResult
		var graphErr error
		err := replaceIndexDir(cfg.IndexDir, name, p, func(*gleann.IndexMeta) error {
			var err error
			res, err = buildLocked(ctx, opts)
			if errors.Is(err, ErrGraphUpdate) {
				// The passages and vectors are there; the next sync builds
				// the graph again. As in a sync, that is no reason to go back.
				graphErr = err
				return nil
			}
			return err
		}, nil)
		if err != nil {
			return nil, err
		}
		if err := gleann.RemoveOldGraph(cfg.IndexDir, name); err != nil {
			p.Warnf("warning: %v\n", err)
		}
		return res, graphErr
	}

	if opts.NewIndexOnly {
		// Decided under the index lock, so that no one else creates the
		// index between this check and the build, or between the build's
		// failure and its cleanup.
		if meta, merr := gleann.GetIndexMeta(cfg.IndexDir, name); merr == nil && meta.NumPassages > 0 {
			if !LeftByUpload(meta) {
				return nil, fmt.Errorf("%w: index %q has %d passages", ErrIndexExists, name, meta.NumPassages)
			}
			// The lock is ours, so the upload that made it is no longer running.
			if opts.BeforeDiscard != nil {
				opts.BeforeDiscard()
			}
			if !discardNewIndex(cfg.IndexDir, name, p) {
				return nil, fmt.Errorf("%w: index %q has %d passages", ErrIndexExists, name, meta.NumPassages)
			}
		}
		// What the build may take back: an index directory that did not exist,
		// or one that exists and is empty (it is put back empty). A directory
		// that holds files is not the build's to remove (a database left by a
		// sync that emptied the index, a graph, a person's files): the build
		// then writes into it and cannot undo that.
		indexPath := filepath.Join(cfg.IndexDir, name)
		absent, emptyDir := false, false
		if fi, serr := os.Lstat(indexPath); errors.Is(serr, fs.ErrNotExist) {
			absent = true
		} else if serr == nil && fi.IsDir() {
			entries, rerr := os.ReadDir(indexPath)
			emptyDir = rerr == nil && len(entries) == 0
		}
		// Registered after "defer unlock()", so it runs first: the index is
		// removed while the lock is still held.
		defer func() {
			if buildErr == nil {
				return
			}
			if absent || emptyDir {
				if opts.BeforeDiscard != nil {
					opts.BeforeDiscard()
				}
				if discardNewIndex(cfg.IndexDir, name, p) {
					if emptyDir {
						_ = os.Mkdir(indexPath, 0o755) // the state it was found in
					} else {
						removeLockFile = true
					}
				}
			}
			// Whatever the build could not take back is reported, so the
			// caller never claims that nothing is left.
			if meta, merr := gleann.GetIndexMeta(cfg.IndexDir, name); merr == nil && meta.NumPassages > 0 {
				buildErr = fmt.Errorf("%w: %w", ErrIndexLeftBehind, buildErr)
			}
		}()
	}
	return buildLocked(ctx, opts)
}

// buildLocked is the build itself; the caller holds the index lock.
func buildLocked(ctx context.Context, opts BuildOptions) (*BuildResult, error) {
	p := opts.printer()
	cfg := opts.Config
	name, docsDir := opts.Name, opts.DocsDir
	mode := opts.mode()

	var err error
	est := opts.Estimate
	if est == nil {
		est, err = gleann.EstimateJobWalk(docsDir, runtime.NumCPU(),
			walker.Options{IncludeSubmodules: opts.IncludeSubmodules, FollowSymlinks: true})
		if err != nil {
			return nil, fmt.Errorf("estimating job: %w", err)
		}
	}
	prog := newProgressEmitter(opts.Progress)

	switch mode {
	case ModeCode:
		p.Printf("⚡ Index mode: CODE (fast code & AST graph, skipping office doc plugins)\n")
	case ModeDocs:
		p.Printf("📄 Index mode: DOCUMENTS (office docs only, skipping raw code)\n")
	}

	// Multimodal model for indexing media files (images, audio, video).
	mmProcessor := newMultimodalProcessorFor(cfg, &opts.Options, p.Printf)

	var cached *embedding.CachedComputer
	if !opts.InstantOnly {
		var cleanup func()
		cached, cleanup, err = resolveEmbedder(ctx, &opts.Options, &cfg, p)
		defer cleanup()
		if err != nil {
			return nil, fmt.Errorf("initializing embedder: %w", err)
		}
	}

	var builderEmb gleann.EmbeddingComputer
	if cached != nil {
		builderEmb = cached
	}
	setChunkTokens(&cfg.ChunkConfig, cfg.EmbeddingModel, builderEmb)
	builder, err := gleann.NewBuilder(cfg, builderEmb)
	if err != nil {
		return nil, err
	}
	// The index is visible (lexical search) from the first metadata write on:
	// it carries its tags from there, so a build that fails or is killed later
	// does not leave an index that a tag-restricted client cannot see or delete.
	builder.SetMetaHook(opts.setGovernance)
	builder.SetSourceDir(absSourceDir(docsDir))
	var stream batchPosition // of the batch being built, in a streamed build
	builder.SetProgressCallback(func(phase string, done, total int) {
		if stream.TotalFiles > 0 {
			// A streamed build embeds batch by batch, and how many passages
			// will follow is not known: count files, over the whole build.
			files := stream.DoneFiles + stream.Files*done/max(total, 1)
			bytes := stream.DoneBytes + stream.Bytes*int64(done)/int64(max(total, 1))
			prog.emit(phase, files, stream.TotalFiles, bytes, stream.TotalBytes, done == total)
			return
		}
		approxBytes := int64(done) * est.TotalBytes / int64(max(total, 1))
		prog.emit(phase, done, total, approxBytes, est.TotalBytes, done == total)
	})

	tracker, release := acquireTracker(&opts.Options, p, "warning: could not initialize vault tracker: %v\n")
	defer release()

	// Read documents from directory.
	prog.emit("read_documents", 0, est.FileCount, 0, est.TotalBytes, true)
	p.Printf("📂 Reading documents from %s...\n", docsDir)
	var readStats ReadStats
	ro := readOptionsFor(cfg, &opts.Options, tracker, mmProcessor)
	ro.Stats = &readStats
	ro.OnRead = func(files, totalFiles int, bytes, totalBytes int64) {
		prog.emit("read_documents", files, totalFiles, bytes, totalBytes, files == totalFiles)
	}
	readStats.States = make(map[string]gleann.SourceState)
	builder.SetSourceStates(readStats.States)
	// BuildPassages drops the vectors of an existing index, so the new ones are
	// computed first: an embedder that is down then leaves the index as it was.
	hadVectors := false
	if meta, merr := gleann.GetIndexMeta(cfg.IndexDir, name); merr == nil {
		hadVectors = meta.VectorReady && !opts.InstantOnly
	}
	prepare := func(items []gleann.Item) error {
		if !hadVectors {
			return nil
		}
		p.Printf("🧠 Computing vector embeddings with model %s; the existing index stays in use until they are ready...\n", cfg.EmbeddingModel)
		if err := builder.PrepareVectors(ctx, items); err != nil {
			return fmt.Errorf("building vector index (the existing index was not changed): %w", err)
		}
		return nil
	}
	ro.RetryPluginStart = opts.StrictReads
	ro.PluginErrorsFatal = opts.StrictReads

	maxBatchFiles, maxBatchBytes, batchForced := buildBatchLimits()
	useBatched := !opts.InstantOnly && (maxBatchFiles > 0 || maxBatchBytes > 0) &&
		(batchForced || est.FileCount > maxBatchFiles || est.TotalBytes > maxBatchBytes)

	start := time.Now()
	totalChunks := 0
	var pluginDocs []*PluginDoc

	if useBatched {
		batchNum := 0
		builtFirst := false
		err := readDocumentsBatched(ctx, docsDir, ro, p, opts.StrictReads, maxBatchFiles, maxBatchBytes, func(batchItems []gleann.Item, batchDocs []*PluginDoc, pos batchPosition) error {
			stream = pos
			if len(batchItems) == 0 {
				return nil
			}
			if opts.JustWritten {
				gleann.WithoutFileTimes(batchItems)
			}
			batchNum++
			if !builtFirst {
				p.Printf("⚡ Streaming batch %d: storing %d passages and computing embeddings...\n", batchNum, len(batchItems))
				if err := prepare(batchItems); err != nil {
					return err
				}
				ids, err := builder.BuildPassages(name, batchItems)
				if err != nil {
					return fmt.Errorf("building passages (batch %d): %w", batchNum, err)
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := builder.BuildVectors(ctx, name, batchItems, ids); err != nil {
					return fmt.Errorf("building vector index (batch %d): %w", batchNum, err)
				}
				builtFirst = true
			} else {
				p.Printf("⚡ Streaming batch %d: appending %d passages...\n", batchNum, len(batchItems))
				if err := builder.UpdateIndex(ctx, name, batchItems, nil); err != nil {
					return fmt.Errorf("updating index (batch %d): %w", batchNum, err)
				}
			}
			totalChunks += len(batchItems)
			if opts.Graph {
				pluginDocs = append(pluginDocs, batchDocs...)
			}
			runtime.GC()
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("reading/building documents: %w", err)
		}
		if totalChunks == 0 {
			return nil, ErrNoDocuments
		}
	} else {
		read := readDocuments
		if opts.StrictReads {
			read = readDocumentsStrict
		}
		var items []gleann.Item
		var err error
		items, pluginDocs, err = read(ctx, docsDir, ro, p)
		if err != nil {
			return nil, fmt.Errorf("reading documents: %w", err)
		}
		if len(items) == 0 {
			return nil, ErrNoDocuments
		}
		totalChunks = len(items)
		if opts.JustWritten {
			gleann.WithoutFileTimes(items)
		}

		p.Printf("📝 Found %d text chunks\n", len(items))
		if cfg.ChunkConfig.SignaturesOnly {
			p.Printf("✂️  Signatures-only chunking enabled (body implementations omitted for fast embedding)\n")
		}

		if opts.InstantOnly {
			p.Printf("⚡ Building instant lexical index %q (skipping vector embeddings)...\n", name)
			if err := builder.BuildLexicalOnly(name, items); err != nil {
				return nil, fmt.Errorf("building lexical index: %w", err)
			}
			p.Printf("✅ Instant lexical index ready for %q (%d chunks) in %s\n", name, len(items), time.Since(start).Round(time.Millisecond))
		} else {
			if err := prepare(items); err != nil {
				return nil, err
			}
			p.Printf("⚡ Phase 1: Storing instant lexical passages for %q...\n", name)
			ids, err := builder.BuildPassages(name, items)
			if err != nil {
				return nil, fmt.Errorf("building passages: %w", err)
			}
			p.Printf("   ✅ Passages ready (%d chunks) — lexical BM25 search immediately active.\n", len(ids))
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if hadVectors {
				p.Printf("🧠 Phase 2: Writing the vector index...\n")
			} else {
				p.Printf("🧠 Phase 2: Computing vector embeddings with model %s...\n", cfg.EmbeddingModel)
			}
			prog.emit("vector_index", 0, len(items), 0, est.TotalBytes, true)
			if err := builder.BuildVectors(ctx, name, items, ids); err != nil {
				return nil, fmt.Errorf("building vector index: %w", err)
			}
		}
	}

	updateMetaLogged(cfg.IndexDir, name, func(meta *gleann.IndexMeta) {
		meta.SourceDir = absSourceDir(docsDir)
		// Remembered for syncs that nobody passes a mode to (the server's
		// watcher): without it a code index would take in documents.
		meta.Mode = ""
		if mode != ModeAll {
			meta.Mode = string(mode)
		}
		meta.GleannVersion = gleann.GetGleannVersion()
		meta.PluginVersions = gleann.GetInstalledPluginVersions()
		opts.setGovernance(meta)
	})
	recordWithoutItems(ctx, name, docsDir, &opts.Options, readStats, p)

	res := &BuildResult{
		Name:       name,
		DocsDir:    docsDir,
		Chunks:     totalChunks,
		PluginDocs: pluginDocs,
		Elapsed:    time.Since(start),
		Estimate:   est,

		NativeFallbacks: readStats.NativeFallbacks,
	}
	kind := "Vector Index"
	if opts.InstantOnly {
		kind = "Index" // no vectors: said above
	}
	p.Printf("✅ "+kind+" %q built: %d passages in %s\n", name, totalChunks, res.Elapsed.Round(time.Millisecond))

	// Report embedding cache stats.
	if cached != nil {
		if hits, total := cached.Stats(); total > 0 {
			res.CacheHits, res.CacheLookups = hits, total
			p.Printf("💾 Embedding cache: %d/%d hits (%.0f%%)\n", hits, total, cached.HitRate())
		}
	}

	// A format-2 build keeps the graph that is in the index database. Only a
	// database that had to be recreated (damaged, or from an incompatible
	// build) lost it, and then it is rebuilt from the sources even though
	// --graph was not given.
	graphLost := builder.DatabaseRecreated()
	if graphLost && !opts.Graph {
		p.Printf("⚠️  The index database was recreated, so the code graph is rebuilt from the sources.\n")
	}
	if opts.Graph || graphLost {
		if err := buildGraphIndex(GraphOptions{
			Name:              name,
			DocsDir:           docsDir,
			IndexDir:          cfg.IndexDir,
			PluginDocs:        pluginDocs,
			IncludeSubmodules: opts.IncludeSubmodules,
		}, p); err != nil {
			// Remembered, so that the next sync builds the missing graph.
			updateMetaLogged(cfg.IndexDir, name, func(m *gleann.IndexMeta) { m.HasGraph = true })
			return res, fmt.Errorf("%w: %v", ErrGraphUpdate, err)
		}
		if opts.Graph && opts.GraphReport {
			graphReportPath := filepath.Join(docsDir, "GRAPH_REPORT.md")
			if err := GenerateGraphReport(name, cfg.IndexDir, docsDir, graphReportPath); err == nil {
				res.GraphReportPath = graphReportPath
				p.Printf("📊 GRAPH_REPORT.md generated in %s\n", graphReportPath)
			}
		}
	}

	if opts.NewIndexOnly && opts.BeforeCommit != nil {
		if err := opts.BeforeCommit(); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// discardNewIndex removes the index a failed NewIndexOnly build created. The
// caller holds the index lock; the lock file is left for it to release. It
// reports whether the index directory is gone (false when it was refused,
// because it holds a file gleann did not write, or the removal failed).
func discardNewIndex(indexDir, name string, p *printer) bool {
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := gleann.RemoveIndexKeepingLock(indexDir, name)
		if err == nil {
			return true
		}
		if errors.Is(err, gleann.ErrNotAnIndex) {
			p.Warnf("warning: the directory of index %q was not removed after a failed build: %v\n", name, err)
			return false
		}
		if time.Now().After(deadline) {
			p.Warnf("warning: could not remove the index %q after a failed build: %v\n", name, err)
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// absSourceDir is the form in which an index records its source directory: a
// relative path would mean another directory to a sync started elsewhere.
func absSourceDir(docsDir string) string {
	if abs, err := filepath.Abs(docsDir); err == nil {
		return abs
	}
	return docsDir
}

// pipelineEnv bundles the resolved resources shared by the rebuild and
// incremental helpers.
type pipelineEnv struct {
	cfg      gleann.Config
	embedder gleann.EmbeddingComputer
	tracker  *vault.Tracker
	// indexMode is the mode the index was built in ("" for all or unknown).
	indexMode string
	opts      *Options
	p         *printer

	// lastUpdate is what the most recent vector update did and cost.
	lastUpdate gleann.UpdateStats

	// lexical makes incremental update an index without vectors; the
	// environment then has no embedder.
	lexical bool

	// skipDamaged lets incremental leave out files whose content cannot be
	// converted; skipped lists the ones it left out.
	skipDamaged bool
	skipped     []SkippedFile
	// empty lists the changed sources incremental found without text.
	empty []string
	// noText lists the other changed files that were read and gave nothing to
	// index, such as a photo or, without a plugin that can read it, a scan.
	noText []SkippedFile
	// fallbacks are the sources read without their document plugin, see
	// ReadStats.Fallbacks; pluginRetry goes to ReadOptions.PluginRetry.
	fallbacks   []string
	pluginRetry map[string]bool
	// states are the read-time states of the files behind empty and noText and
	// of every other file the last read looked at.
	states map[string]gleann.SourceState

	// dbRecreated is set by rebuild when the index database had to be created
	// anew (damaged, or from an incompatible build): the code graph that lived
	// in it is gone and the caller must rebuild it from the sources.
	dbRecreated bool

	// prevMeta is the metadata of the index a sync rebuild moved aside (set by
	// the caller before rebuildWith): the rebuilt index carries its user fields
	// from the first meta.json it writes.
	prevMeta *gleann.IndexMeta
}

// progressCallback forwards a builder's embedding progress to Options.Progress.
// Without it a rebuild or compaction that misses the embedding cache is as
// slow as the original pass and prints nothing after "Starting embedding".
func (e *pipelineEnv) progressCallback() func(phase string, done, total int) {
	prog := newProgressEmitter(e.opts.Progress)
	return func(phase string, done, total int) {
		prog.emit(phase, done, total, 0, 0, done == total)
	}
}

// RebuildIndex re-reads docsDir and rebuilds the index in one shot (used by
// watch mode and as Sync's fallback). opts.Embedder / opts.Tracker are used
// when set; otherwise they are resolved for the duration of the call.
func RebuildIndex(ctx context.Context, name, docsDir string, opts Options) ([]*PluginDoc, error) {
	if err := gleann.CheckNewIndexName(opts.Config.IndexDir, name); err != nil {
		return nil, err
	}
	unlock, err := lockIndex(ctx, opts.Config.IndexDir, name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	env, cleanup, err := newPipelineEnv(ctx, &opts, true)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if meta, err := gleann.GetIndexMeta(env.cfg.IndexDir, name); err == nil {
		useRecordedChunks(&env.cfg.ChunkConfig, meta)
	} else {
		setChunkTokens(&env.cfg.ChunkConfig, env.cfg.EmbeddingModel, env.embedder)
	}
	pDocs, err := env.rebuild(ctx, name, docsDir)
	if err != nil {
		return pDocs, err
	}
	recordWithoutItems(ctx, name, docsDir, &opts, ReadStats{Empty: env.empty, NoText: env.noText, States: env.states, Fallbacks: env.fallbacks}, env.p)
	// Like Build and Sync, a rebuild that had to recreate the database lost
	// its graph with it: rebuild the graph even though no graph option exists
	// on this path (watch mode).
	if env.dbRecreated {
		opts.printer().Printf("⚠️  The index database was recreated, so the code graph is rebuilt from the sources.\n")
		if gerr := buildGraphIndex(GraphOptions{
			Name:              name,
			DocsDir:           docsDir,
			IndexDir:          env.cfg.IndexDir,
			PluginDocs:        pDocs,
			IncludeSubmodules: opts.IncludeSubmodules,
		}, env.p); gerr != nil {
			return pDocs, fmt.Errorf("%w: %v", ErrGraphUpdate, gerr)
		}
	}
	return pDocs, nil
}

func newPipelineEnv(ctx context.Context, opts *Options, needEmbedder bool) (*pipelineEnv, func(), error) {
	p := opts.printer()
	env := &pipelineEnv{cfg: opts.Config, opts: opts, p: p}
	var cleanups []func()
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	if needEmbedder {
		if c, ok := opts.Embedder.(*embedding.CachedComputer); ok {
			env.embedder = c
		} else {
			cached, stop, err := resolveEmbedder(ctx, opts, &env.cfg, p)
			if err != nil {
				stop()
				return nil, func() {}, fmt.Errorf("initializing embedder: %w", err)
			}
			cleanups = append(cleanups, stop)
			env.embedder = cached
		}
	}
	t, release := acquireTracker(opts, p, "warning: could not initialize vault tracker: %v\n")
	cleanups = append(cleanups, release)
	env.tracker = t
	return env, cleanup, nil
}

func (e *pipelineEnv) readOptions() ReadOptions {
	mm := newMultimodalProcessorFor(e.cfg, e.opts, e.p.Printf)
	return readOptionsFor(e.cfg, e.opts, e.tracker, mm)
}

func (e *pipelineEnv) rebuild(ctx context.Context, name, docsDir string) ([]*PluginDoc, error) {
	return e.rebuildWith(ctx, name, docsDir, false, false)
}

// rebuildWith rebuilds the index from docsDir. strictReads makes an unreadable
// source fail the read (the store-loss repair must not silently drop it);
// requireItems makes an empty corpus fail instead of returning without writing
// anything, so the caller's rollback restores the previous index rather than
// deleting it. RebuildIndex (the watch-mode entry point) keeps the historical
// best-effort/empty-tree behaviour with both false.
func (e *pipelineEnv) rebuildWith(ctx context.Context, name, docsDir string, strictReads, requireItems bool) ([]*PluginDoc, error) {
	var (
		items      []gleann.Item
		pluginDocs []*PluginDoc
		err        error
	)
	var stats ReadStats
	ro := e.readOptions()
	ro.Stats = &stats
	if strictReads {
		items, pluginDocs, err = readDocumentsStrict(ctx, docsDir, ro, e.p)
	} else {
		items, pluginDocs, err = readDocuments(ctx, docsDir, ro, e.p)
	}
	if err != nil {
		return nil, fmt.Errorf("reading documents: %w", err)
	}
	e.skipped, e.empty, e.noText = nil, stats.Empty, slices.Concat(stats.Skipped, stats.NoText)
	e.fallbacks = stats.Fallbacks
	e.states = stats.States
	if len(items) == 0 {
		if requireItems {
			// Nothing to build. Reporting success would let the caller drop
			// the rollback copy of the only remaining index.
			return pluginDocs, ErrNoDocuments
		}
		return pluginDocs, nil
	}

	builder, err := gleann.NewBuilder(e.cfg, e.embedder)
	if err != nil {
		return nil, err
	}
	builder.SetSourceDir(absSourceDir(docsDir))
	builder.SetProgressCallback(e.progressCallback())
	builder.SetPreviousMeta(e.prevMeta)
	builder.SetSourceStates(e.states)

	// A rebuild recreates meta.json; carry over user-managed fields.
	prev, prevErr := gleann.GetIndexMeta(e.cfg.IndexDir, name)
	if prevErr != nil && e.prevMeta != nil {
		prev, prevErr = e.prevMeta, nil
	}

	start := time.Now()
	build := func() error { return builder.Build(ctx, name, items) }
	if e.lexical {
		build = func() error { return builder.BuildLexicalOnly(name, items) }
	}
	if err := build(); err != nil {
		return nil, fmt.Errorf("building: %w", err)
	}
	e.dbRecreated = builder.DatabaseRecreated()
	updateMetaLogged(e.cfg.IndexDir, name, func(meta *gleann.IndexMeta) {
		cur := *meta
		meta.GleannVersion = gleann.GetGleannVersion()
		meta.PluginVersions = gleann.GetInstalledPluginVersions()
		if prevErr == nil && prev != nil {
			if !prev.CreatedAt.IsZero() {
				meta.CreatedAt = prev.CreatedAt
			}
			// The file now holds what the builder wrote from the same
			// snapshot; a field that differs was edited (PATCH) during the
			// build and is kept.
			gleann.MergeUserMeta(meta, prev, prev, &cur)
		}
		meta.SourceDir = absSourceDir(docsDir)
	})
	e.p.Printf("✅ Rebuilt %q: %d passages in %s\n", name, len(items), time.Since(start).Round(time.Millisecond))
	return pluginDocs, nil
}

func (e *pipelineEnv) incremental(ctx context.Context, name, docsDir string, changedFiles []string) ([]*PluginDoc, error) {
	// Classify changes: existing files need re-chunking, missing files are deletions.
	var existingFiles []string
	var removeSources []string
	pluginManager, closePlugins := openPluginManager(e.opts.NoPlugins, e.opts.Mode, e.cfg.PluginStartTimeout)
	defer closePlugins()
	eligibility := CollectOptions{Mode: e.opts.Mode, PluginManager: pluginManager, NativeExtractor: gleann.NewNativeExtractor()}
	for _, f := range changedFiles {
		relPath := sourceRel(docsDir, f)
		if info, err := os.Stat(f); err != nil {
			if !fsretry.IsGone(err) {
				// A stat error that is not "gone" (a transiently unreadable
				// parent directory, EACCES) is not a deletion: removing the
				// passages here would silently unindex a file that still
				// exists. Fail before anything is mutated.
				return nil, fmt.Errorf("incremental: checking %s: %w", f, err)
			}
			removeSources = append(removeSources, relPath)
		} else if !fileInMode(e.opts.Mode, f) && !fileEligible(f, info, eligibility) && !sniffedCode(e.indexMode, e.opts.Mode, f) {
			// Outside the index mode (e.g. a .json/.pdf in a code-mode sync):
			// readDocumentsForFiles would skip it, so removing its passages here
			// would silently delete it from the index. Leave it untouched.
			continue
		} else {
			// File exists (new or modified) — remove old passages, then re-add.
			existingFiles = append(existingFiles, f)
			removeSources = append(removeSources, relPath)
		}
		// An index written before sources were normalised (Windows) may hold
		// the source with backslashes: remove that form too.
		if native, err := filepath.Rel(docsDir, f); err == nil && native != relPath {
			removeSources = append(removeSources, native)
		}
	}

	// A changed file that exists but cannot be read (or whose extractor fails)
	// must fail the sync here, before removeSources is applied: skipping it
	// would delete its passages and add nothing.
	// A file whose content cannot be converted is left out with its passages
	// kept (skipDamaged): one damaged document must not stop every other
	// change from reaching the index.
	var stats ReadStats
	ro := e.readOptions()
	ro.Stats, ro.SkipDamaged = &stats, e.skipDamaged
	ro.PluginRetry = e.pluginRetry
	items, pluginDocs, records, err := readDocumentsForFilesStrict(ctx, docsDir, existingFiles, ro, e.p)
	if err != nil {
		return nil, fmt.Errorf("incremental: reading changed files: %w", err)
	}
	e.skipped, e.empty, e.states = stats.Skipped, stats.Empty, stats.States
	e.fallbacks = stats.Fallbacks
	e.noText = filesWithoutItems(docsDir, existingFiles, items, stats)
	for _, s := range stats.Skipped {
		native, _ := filepath.Rel(docsDir, s.Path)
		removeSources = slices.DeleteFunc(removeSources, func(src string) bool {
			return src == sourceRel(docsDir, s.Path) || src == native
		})
	}

	if len(items) == 0 && len(removeSources) == 0 {
		if e.tracker != nil && len(records) > 0 {
			_ = e.tracker.BatchUpsertRecords(ctx, records)
		}
		return pluginDocs, nil
	}

	builder, err := gleann.NewBuilder(e.cfg, e.embedder)
	if err != nil {
		return nil, fmt.Errorf("incremental: creating builder: %w", err)
	}
	builder.SetSourceDir(docsDir)
	builder.SetSourceStates(e.states)
	builder.SetProgressCallback(e.progressCallback())

	update, what := builder.UpdateIndexWithStats, "vector"
	if e.lexical {
		update, what = builder.UpdateLexicalWithStats, "lexical"
	}
	st, err := update(ctx, name, items, removeSources)
	e.lastUpdate = st
	if err != nil {
		return nil, fmt.Errorf("incremental update failed: %w", err)
	}
	e.p.Printf("   ↳ %s index %s\n", what, describeUpdate(st))

	if e.tracker != nil && len(records) > 0 {
		_ = e.tracker.BatchUpsertRecords(ctx, records)
	}
	return pluginDocs, nil
}

// describeUpdate renders what an index update did and what it cost on one line,
// so a slow sync says why: an in-place append embeds only the new texts, a
// compaction re-embeds every remaining passage.
func describeUpdate(st gleann.UpdateStats) string {
	switch st.Mode {
	case gleann.UpdateLexical:
		return fmt.Sprintf("updated in place: -%d +%d passages (now %d) in %s", st.Removed, st.Added, st.Passages, fmtDur(st.Elapsed))
	case gleann.UpdateInPlace:
		return fmt.Sprintf("updated in place: +%d passages, %d text(s) embedded in %s (total %s)",
			st.Added, st.Embedded, fmtDur(st.EmbedTime), fmtDur(st.Elapsed))
	case gleann.UpdateMerge:
		return fmt.Sprintf("merged: -%d +%d passages (now %d), the vector index was rebuilt from stored vectors, %d text(s) embedded in %s (total %s)",
			st.Removed, st.Added, st.Passages, st.Embedded, fmtDur(st.EmbedTime), fmtDur(st.Elapsed))
	case gleann.UpdateCompact:
		return fmt.Sprintf("compacted: -%d +%d passages (now %d), %d text(s) re-embedded in %s (total %s)",
			st.Removed, st.Added, st.Passages, st.Embedded, fmtDur(st.EmbedTime), fmtDur(st.Elapsed))
	case gleann.UpdateEmptied:
		return fmt.Sprintf("emptied: -%d passages, the vector index was removed (total %s)", st.Removed, fmtDur(st.Elapsed))
	default:
		return "unchanged"
	}
}

// cacheCounters returns the embedding cache's lifetime hit and lookup counts,
// or ok=false when the embedder is not the caching one.
func cacheCounters(e gleann.EmbeddingComputer) (hits, total int, ok bool) {
	if c, isCached := e.(*embedding.CachedComputer); isCached {
		hits, total = c.Stats()
		return hits, total, true
	}
	return 0, 0, false
}

// fmtDur rounds a duration for display without turning a fast step into "0s".
func fmtDur(d time.Duration) string {
	if d > 0 && d < time.Millisecond {
		return "<1ms"
	}
	return d.Round(time.Millisecond).String()
}

const (
	defaultBuildBatchFiles = 64
	defaultBuildBatchBytes = 64 << 20 // 64 MiB raw file bytes per streaming batch
)

// buildBatchLimits returns the per-batch file and raw-byte caps for streaming
// large directory builds. Defaults to 64 files / 64 MiB; override with
// GLEANN_BUILD_BATCH_FILES (0 disables batching) and GLEANN_BUILD_BATCH_MB.
func buildBatchLimits() (maxFiles int, maxBytes int64, forced bool) {
	maxFiles = defaultBuildBatchFiles
	maxBytes = defaultBuildBatchBytes
	if v := strings.TrimSpace(os.Getenv("GLEANN_BUILD_BATCH_FILES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if n <= 0 {
				return 0, 0, false
			}
			maxFiles = n
			forced = true
		}
	}
	if v := strings.TrimSpace(os.Getenv("GLEANN_BUILD_BATCH_MB")); v != "" {
		if mb, err := strconv.Atoi(v); err == nil {
			if mb <= 0 {
				maxBytes = 0
			} else {
				maxBytes = int64(mb) << 20
				forced = true
			}
		}
	}
	return maxFiles, maxBytes, forced
}
