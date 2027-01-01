package indexing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/internal/textenc"
	"github.com/tevfik/gleann/internal/vault"
	"github.com/tevfik/gleann/modules/chunking"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/walker"
)

// ReadOptions configures ReadDocuments.
type ReadOptions struct {
	ChunkSize      int
	ChunkOverlap   int
	MaxTokens      int // limits document chunks by estimated tokens instead (gleann.ChunkConfig.MaxTokens)
	SignaturesOnly bool
	// Tracker, when non-nil, receives file records for every processed file.
	Tracker *vault.Tracker
	// Multimodal enables vision/audio extraction for media files and PDFs.
	Multimodal        *multimodal.Processor
	Mode              Mode
	NoPlugins         bool
	IncludeSubmodules bool
	// Stdout / Stderr receive informational / warning lines (nil = discard).
	Stdout io.Writer
	Stderr io.Writer

	// PluginStartTimeout is the plugin_start_timeout config value (a Go
	// duration; empty = default). GLEANN_PLUGIN_START_TIMEOUT overrides it.
	PluginStartTimeout string
	// RetryPluginStart gives a plugin that does not start or become healthy
	// one more start attempt before its file is reported as failed. For a
	// read of one explicit file (an upload); a bulk read leaves it off.
	RetryPluginStart bool
	// PluginErrorsFatal makes a strict read fail on any extractor that failed
	// for a file (a document plugin, or vision analysis of a PDF) even when
	// the native reader could still read it, instead of accepting the
	// native reader's possibly thinner text. Set for a REST upload; the
	// repair rebuild keeps the native fallback.
	PluginErrorsFatal bool
	// SkipDamaged makes a strict read of named files leave out a file whose
	// content cannot be converted (see SkippedFile) and list it in
	// Stats.Skipped, instead of failing the read of all of them.
	SkipDamaged bool
	// PluginRetry names files (absolute paths) that are read again only to get
	// more out of their plugin. When it fails once more, a strict read keeps to
	// the native reader for them instead of failing.
	PluginRetry map[string]bool
	// Stats, when non-nil, receives what the read did (see ReadStats).
	Stats *ReadStats
	// OnRead, when non-nil, is told after each file how many files and bytes of
	// the read are done and how many there are. Calls do not overlap.
	OnRead func(files, totalFiles int, bytes, totalBytes int64)
	// Workers is the number of parallel read/chunk workers (0 = one per CPU,
	// at most 16). The order of the returned items does not depend on it.
	Workers int
}

// ReadStats reports what a read did beyond its items.
type ReadStats struct {
	// NativeFallbacks counts files whose document plugin failed and that the
	// native reader read instead (best-effort reads only: a strict read fails
	// on the first plugin failure). The native reader may get less text, for
	// example only the title of a scanned PDF.
	NativeFallbacks int
	// Fallbacks lists the sources (relative paths) read that way because the
	// plugin was not available, so another try can give more text. A scan read
	// while no document plugin was installed is one of them.
	Fallbacks []string
	// Skipped lists the files left out because their content cannot be
	// converted (in a read of named files: only with ReadOptions.SkipDamaged).
	Skipped []SkippedFile
	// Empty lists the sources (relative paths) of text files without any
	// text.
	Empty []string
	// NoText lists the other files that a read of a directory got through
	// and found nothing to index in. A file whose reader was unavailable is
	// in none of these lists.
	NoText []SkippedFile
	// OnlyTitle lists the documents, such as scans, of which nothing but the
	// name of the file is in the index.
	OnlyTitle []string
	// States holds, per source (relative path), the size and time of each file
	// right before it was read (see gleann.LeannBuilder.SetSourceStates).
	States map[string]gleann.SourceState
}

// seen records the state of a file that is about to be read.
func (s *ReadStats) seen(source string, info os.FileInfo) {
	if s.States == nil {
		s.States = make(map[string]gleann.SourceState)
	}
	s.States[source] = gleann.SourceStateOf(info)
}

// hugeSourceItems is the number of passages from which a build names a file: it
// takes most of the embedding time and crowds the search results.
const hugeSourceItems = 5000

// reportFallbacks prints how many files fell back to the native reader (the
// build/sync summary) and records the count in stats.
func reportFallbacks(p *printer, n int, stats *ReadStats) {
	if stats != nil {
		stats.NativeFallbacks = n
	}
	if n > 0 {
		p.Printf("⚠️  %d file(s) were read by the native reader because the document plugin failed; their text may be incomplete (see the warnings above)\n", n)
	}
}

// readOptionsFor derives ReadOptions from cfg chunking settings and opts.
func readOptionsFor(cfg gleann.Config, opts *Options, tracker *vault.Tracker, mm *multimodal.Processor) ReadOptions {
	return ReadOptions{
		ChunkSize:         cfg.ChunkConfig.ChunkSize,
		ChunkOverlap:      cfg.ChunkConfig.ChunkOverlap,
		MaxTokens:         cfg.ChunkConfig.MaxTokens,
		SignaturesOnly:    cfg.ChunkConfig.SignaturesOnly,
		Tracker:           tracker,
		Multimodal:        mm,
		Mode:              opts.mode(),
		NoPlugins:         opts.NoPlugins,
		IncludeSubmodules: opts.IncludeSubmodules,
		Workers:           opts.ReadWorkers,

		PluginStartTimeout: cfg.PluginStartTimeout,
	}
}

// sourceRel returns path relative to dir as a passage source: always with
// forward slashes, the form the files table (the manifest, keyed by
// gleann.manifestRelPath) and the code graph use. A source with backslashes
// on Windows never matched its manifest row, so every sync re-read the file
// and the removal of its old passages missed them.
func sourceRel(dir, path string) string {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "" {
		rel = filepath.Base(path)
	}
	return filepath.ToSlash(rel)
}

func makeFileRecord(path string, info os.FileInfo, data []byte) *vault.FileRecord {
	if info == nil {
		return nil
	}
	var hash string
	if len(data) > 0 {
		h := sha256.Sum256(data)
		hash = hex.EncodeToString(h[:])
	} else {
		h, err := vault.ComputeHash(path)
		if err == nil {
			hash = h
		}
	}
	return &vault.FileRecord{
		Hash:         hash,
		Path:         path,
		LastModified: info.ModTime().Unix(),
		Size:         info.Size(),
	}
}

// openPluginManager loads extraction plugins unless disabled for the mode.
// The returned close func is always non-nil.
func openPluginManager(noPlugins bool, mode Mode, startTimeout string) (*gleann.PluginManager, func()) {
	if noPlugins || mode == ModeCode {
		return nil, func() {}
	}
	pm, _ := gleann.NewPluginManager()
	if pm == nil {
		return nil, func() {}
	}
	pm.SetStartTimeout(startTimeout)
	pm.ResolveMultimodalPluginEnv()
	return pm, func() { pm.Close() }
}

// ensureAudioPlugin starts the registered audio transcription plugin on demand
// before an audio file is transcribed. The manager stops it again when the
// read finishes. It is a no-op for other media, when the plugin is already
// healthy, or when GLEANN_AUDIO_PLUGIN_URL points somewhere else.
func ensureAudioPlugin(pm *gleann.PluginManager, path string, p *printer) {
	if pm == nil || multimodal.DetectMediaType(path) != multimodal.MediaTypeAudio {
		return
	}
	plugin := pm.FindByCapability(gleann.CapAudioTranscription, "")
	if plugin == nil || strings.TrimRight(plugin.URL, "/") != strings.TrimRight(os.Getenv("GLEANN_AUDIO_PLUGIN_URL"), "/") {
		return
	}
	if err := pm.EnsurePluginRunning(plugin); err != nil {
		p.Warnf("Warning: audio plugin %s is not running: %v\n", plugin.Name, err)
	}
}

// sortPluginDocs orders plugin documents by SourcePath (the slash-form path
// relative to the docs root, the same key the file list is sorted by); the
// sort is stable, so one file's documents keep the order a worker added them.
func sortPluginDocs(docs []*PluginDoc) {
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].SourcePath < docs[j].SourcePath })
}

// indexedFile is a file with its position in the sorted file list.
type indexedFile struct {
	FileEntry
	idx int
}

func workerCount() int {
	n := runtime.GOMAXPROCS(0)
	if n > 16 {
		n = 16
	}
	if n < 1 {
		n = 1
	}
	return n
}

// ReadDocuments walks dir and reads + chunks every eligible file in
// parallel. It returns the chunks, graph-ready plugin documents, and an
// error if the walk fails or ctx is cancelled.
func ReadDocuments(ctx context.Context, dir string, ro ReadOptions) ([]gleann.Item, []*PluginDoc, error) {
	return readDocuments(ctx, dir, ro, newPrinter(ro.Stdout, ro.Stderr))
}

func readDocuments(ctx context.Context, dir string, ro ReadOptions, p *printer) ([]gleann.Item, []*PluginDoc, error) {
	return readDocumentsMode(ctx, dir, ro, p, false)
}

// readDocumentsStrict is readDocuments for a repair rebuild that must not
// silently drop a source it cannot read: a stat/read/extraction failure of an
// existing file is returned (joined) instead of being skipped, so the caller
// fails with the previous index restored. The best-effort read stays the rule
// for a normal build (an unreadable file is skipped, as before).
func readDocumentsStrict(ctx context.Context, dir string, ro ReadOptions, p *printer) ([]gleann.Item, []*PluginDoc, error) {
	return readDocumentsMode(ctx, dir, ro, p, true)
}

func readDocumentsMode(ctx context.Context, dir string, ro ReadOptions, p *printer, strict bool) ([]gleann.Item, []*PluginDoc, error) {
	var allItems []gleann.Item
	var allDocs []*PluginDoc
	err := readDocumentsBatched(ctx, dir, ro, p, strict, 0, 0, func(items []gleann.Item, docs []*PluginDoc, _ batchPosition) error {
		allItems = append(allItems, items...)
		allDocs = append(allDocs, docs...)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return allItems, allDocs, nil
}

// pictureRank orders the files of a batched build: 1 for a picture, 0 for others.
func pictureRank(path string) int {
	if gleann.DocumentCategory(path) == gleann.DocCategoryImage {
		return 1
	}
	return 0
}

// partitionFileBatches groups files into bounded batches by file count and
// total raw byte size. When both limits are <= 0, all files stay in one batch.
func partitionFileBatches(files []FileEntry, maxFiles int, maxBytes int64) [][]FileEntry {
	if len(files) == 0 {
		return nil
	}
	if maxFiles <= 0 && maxBytes <= 0 {
		return [][]FileEntry{files}
	}
	var batches [][]FileEntry
	start := 0
	var curBytes int64
	for i, f := range files {
		var sz int64
		if f.Info != nil {
			sz = f.Info.Size()
		}
		overFiles := maxFiles > 0 && (i-start) >= maxFiles
		overBytes := maxBytes > 0 && i > start && (curBytes+sz) > maxBytes
		if overFiles || overBytes {
			batches = append(batches, files[start:i])
			start = i
			curBytes = 0
		}
		curBytes += sz
	}
	if start < len(files) {
		batches = append(batches, files[start:])
	}
	return batches
}

// batchPosition says where a batch of readDocumentsBatched lies in the whole
// read.
type batchPosition struct {
	DoneFiles, Files, TotalFiles int
	DoneBytes, Bytes, TotalBytes int64
}

func entriesSize(files []FileEntry) (n int64) {
	for _, f := range files {
		if f.Info != nil {
			n += f.Info.Size()
		}
	}
	return n
}

// readDocumentsBatched walks dir once, keeps the plugin manager alive across
// all batches, and streams bounded slices of files to onBatch so large corpora
// never hold every file's extracted text and chunks in memory at once.
func readDocumentsBatched(
	ctx context.Context,
	dir string,
	ro ReadOptions,
	p *printer,
	strict bool,
	maxBatchFiles int,
	maxBatchBytes int64,
	onBatch func(items []gleann.Item, pluginDocs []*PluginDoc, pos batchPosition) error,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	// Load plugins once and manage their lifecycles only when plugins are allowed.
	pluginManager, closePlugins := openPluginManager(ro.NoPlugins, ro.Mode, ro.PluginStartTimeout)
	defer closePlugins()
	var nativeFallbacks atomic.Int64

	// Native extractor: pure-Go fallback for PDF, DOCX, XLSX, PPTX, CSV, HTML.
	nativeExtractor := gleann.NewNativeExtractor()

	// Phase 1: collect eligible file paths (serial walk is fast — just syscalls).
	var externalLinks, unread []string
	files, walkErr := CollectEligibleFiles(ctx, dir, CollectOptions{
		Mode:              ro.Mode,
		IncludeSubmodules: ro.IncludeSubmodules,
		PluginManager:     pluginManager,
		NativeExtractor:   nativeExtractor,
		Multimodal:        ro.Multimodal,
		OnExternalSymlink: func(path string) { externalLinks = append(externalLinks, path) },
		OnUnreadable:      func(path string) { unread = append(unread, path) },
	})
	if walkErr != nil {
		return walkErr
	}
	p.warnExternalLinks(externalLinks)

	converts := pluginManager != nil && pluginManager.FindDocumentExtractor(".pdf") != nil
	if len(files) == 0 {
		reportWithoutText(p, dir, unread, converts)
		return nil
	}
	if ro.Stats == nil {
		ro.Stats = &ReadStats{}
	}

	// Every batch can be searched once it is stored, and a picture takes as long
	// as pages of a PDF for a line of text or none: albums must not delay documents.
	slices.SortStableFunc(files, func(a, b FileEntry) int { return pictureRank(a.Path) - pictureRank(b.Path) })

	batches := partitionFileBatches(files, maxBatchFiles, maxBatchBytes)
	pos := batchPosition{TotalFiles: len(files), TotalBytes: entriesSize(files)}
	for _, batch := range batches {
		pos.Files, pos.Bytes = len(batch), entriesSize(batch)
		if err := ctx.Err(); err != nil {
			return err
		}
		items, docs, err := readFileBatch(ctx, dir, batch, ro, p, strict, pluginManager, nativeExtractor, &nativeFallbacks, pos)
		if err != nil {
			return err
		}
		if err := onBatch(items, docs, pos); err != nil {
			return err
		}
		pos.DoneFiles += pos.Files
		pos.DoneBytes += pos.Bytes
	}

	reportFallbacks(p, int(nativeFallbacks.Load()), ro.Stats)
	for _, f := range ro.Stats.NoText {
		if isPaperDocument(f.Path) {
			unread = append(unread, f.Path)
		}
	}
	reportWithoutText(p, dir, append(unread, ro.Stats.OnlyTitle...), converts)
	return nil
}

func readFileBatch(
	ctx context.Context,
	dir string,
	files []FileEntry,
	ro ReadOptions,
	p *printer,
	strict bool,
	pluginManager *gleann.PluginManager,
	nativeExtractor *gleann.NativeExtractor,
	nativeFallbacks *atomic.Int64,
	pos batchPosition,
) ([]gleann.Item, []*PluginDoc, error) {
	chunkSize, chunkOverlap, signaturesOnly := ro.ChunkSize, ro.ChunkOverlap, ro.SignaturesOnly
	tracker, mmProcessor := ro.Tracker, ro.Multimodal

	// Phase 2: parallel read + chunk.
	nWorkers := ro.Workers
	if nWorkers <= 0 {
		nWorkers = workerCount()
	}

	type result struct {
		items  []gleann.Item
		record *vault.FileRecord
		err    error
	}
	// notes says why a file gave no items; one slot per file, like out.
	type note struct {
		empty       bool  // a text file without text
		damaged     error // its content cannot be converted
		unavailable bool  // something that could have read it failed: try again
		fallback    bool  // read without its plugin, which was not available
		onlyTitle   bool  // the file name is all its reader found
	}

	jobCh := make(chan indexedFile, len(files))
	// Each file's result lands in its own slot, so the merge below is in file
	// order whatever order the workers finish in (stable passage order and IDs).
	out := make([]result, len(files))
	notes := make([]note, len(files))
	// The files as they are right before each is read; the walk may be long ago.
	before := make([]os.FileInfo, len(files))
	var workers sync.WaitGroup

	// Collected plugin results for deferred graph indexing.
	var pluginDocs []*PluginDoc
	var pluginDocsMu sync.Mutex
	addPluginDoc := func(pd *PluginDoc) {
		pluginDocsMu.Lock()
		pluginDocs = append(pluginDocs, pd)
		pluginDocsMu.Unlock()
	}

	// jobs hands out the files and counts one as read when the worker is through with it.
	var posMu sync.Mutex
	jobs := func(yield func(indexedFile) bool) {
		for job := range jobCh {
			if !yield(job) {
				return
			}
			if ro.OnRead != nil && ctx.Err() == nil {
				posMu.Lock()
				pos.DoneFiles++
				pos.DoneBytes += entriesSize([]FileEntry{job.FileEntry})
				ro.OnRead(pos.DoneFiles, pos.TotalFiles, pos.DoneBytes, pos.TotalBytes)
				posMu.Unlock()
			}
		}
	}

	for i := 0; i < nWorkers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			// Each worker gets its own splitter instances (they are not thread-safe).
			splitter := chunking.NewSentenceSplitter(chunkSize, chunkOverlap)
			splitter.MaxTokens = ro.MaxTokens
			astCfg := chunking.DefaultASTChunkerConfig()
			astCfg.MaxChunkSize = chunkSize
			astCfg.ChunkOverlap = chunkOverlap
			astCfg.SignaturesOnly = signaturesOnly
			codeSplitter := chunking.NewASTChunker(astCfg)
			mdChunker := chunking.NewMarkdownChunker(chunkSize, chunkOverlap)
			mdChunker.SetMaxTokens(ro.MaxTokens)

			for job := range jobs {
				fe, nt := job.FileEntry, &notes[job.idx]
				// Cancelled: drain remaining jobs without doing work.
				if ctx.Err() != nil {
					out[job.idx] = result{}
					continue
				}
				before[job.idx], _ = os.Stat(fe.Path)
				if fe.Info.Size() == 0 && !ro.PluginErrorsFatal {
					nt.empty = true
					out[job.idx] = result{record: makeFileRecord(fe.Path, fe.Info, nil)}
					continue
				}
				ext := strings.ToLower(filepath.Ext(fe.Path))
				var data []byte
				var err error

				var readErr error
				// recordErr is strict mode's policy (the repair rebuild): a
				// source that exists but cannot be read must fail the rebuild
				// instead of being dropped from the repaired index. A file whose
				// content cannot be converted is left out like in any build
				// (it would fail every repair), unless it was asked for (an
				// upload: PluginErrorsFatal).
				recordErr := func(err error) {
					if pluginRejectsFile(err) && !ro.PluginErrorsFatal {
						return
					}
					if strict && err != nil && !fsretry.IsGone(err) {
						readErr = err
					}
				}
				// If a plugin handles this extension, use structured extraction.
				pluginSucceeded := false
				// The processor keeps only what it can process: one that has just
				// an audio plugin must not keep images from the document plugin.
				if pluginManager != nil && !(ext == ".pdf" && visionPDFEnabled(mmProcessor)) && !(mmProcessor != nil && mmProcessor.CanProcess(fe.Path)) {
					if plugin := pluginManager.FindDocumentExtractor(ext); plugin != nil {
						pResult, perr := pluginManager.ProcessStructuredOpts(plugin, fe.Path, gleann.ProcessOptions{Context: ctx, RetryStart: ro.RetryPluginStart, WaitBusy: !ro.PluginErrorsFatal})
						if perr != nil {
							here := readHere(ext, perr) && ctx.Err() == nil
							if strict && ro.PluginErrorsFatal && !here {
								// A strict read fails on a plugin failure; the
								// native reader would hand back less text
								// (a scanned PDF: only its title). The error is
								// sent as is, not through recordErr: a plugin
								// binary that is missing wraps fs.ErrNotExist,
								// which recordErr treats as a vanished file.
								p.Warnf("Warning: plugin %s failed to extract %s: %v\n", plugin.Name, filepath.Base(fe.Path), perr)
								out[job.idx] = result{err: fmt.Errorf("extracting %s: %w", fe.Path, perr)}
								continue
							}
							if !ro.PluginErrorsFatal || !here {
								recordErr(fmt.Errorf("extracting %s: %w", fe.Path, perr))
							}
							if pluginRejectsFile(perr) {
								nt.damaged = perr
							} else {
								nt.unavailable = true
							}
							if readableWithoutPlugin(nativeExtractor, fe.Path) {
								nativeFallbacks.Add(1)
								nt.fallback = pluginWasAway(perr)
								p.Warnf("Warning: plugin %s failed to extract %s: %v (fallback to native)\n", plugin.Name, filepath.Base(fe.Path), perr)
							} else {
								p.Warnf("Warning: skipping %s: %s\n", filepath.Base(fe.Path), shortReason(perr))
								out[job.idx] = result{err: readErr}
								continue
							}
							// Fall through to native extractor
						} else if items := pluginItems(mdChunker, plugin, pResult, sourceRel(dir, fe.Path)); len(items) > 0 || !nativeExtractor.CanRead(fe.Path) {
							pluginSucceeded = true
							relPath := sourceRel(dir, fe.Path)

							// Save plugin result for graph indexing (if --graph is active).
							addPluginDoc(&PluginDoc{Result: pResult, SourcePath: relPath})

							out[job.idx] = result{items: items, record: makeFileRecord(fe.Path, fe.Info, data)}
							continue
						}
					}
				}

				// Multimodal PDF Vision RAG extraction
				if !pluginSucceeded && ext == ".pdf" && mmProcessor != nil {
					pdfCfg := multimodal.DefaultPDFConfig()
					pdfCfg.Context = ctx
					analysis, perr := mmProcessor.AnalyzePDF(fe.Path, pdfCfg)
					if perr == nil && analysis != nil {
						relPath := sourceRel(dir, fe.Path)
						items, fullMd := visionPDFItems(analysis, relPath, mdChunker)

						pResult := gleann.MarkdownToPluginResult(fullMd, relPath)
						if pResult != nil {
							pResult.PageMarks = true
						}
						if pResult != nil && (len(pResult.Nodes) > 0 || pResult.Markdown != "") {
							addPluginDoc(&PluginDoc{Result: pResult, SourcePath: relPath})
						}

						out[job.idx] = result{items: items, record: makeFileRecord(fe.Path, fe.Info, data)}
						continue
					}
					if perr != nil && strict && ro.PluginErrorsFatal {
						p.Warnf("Warning: vision extraction failed for %s: %v\n", filepath.Base(fe.Path), perr)
						// A vision server that cannot be reached is
						// unavailability (503 for an upload), not an own failure.
						if gleann.IsTransportError(perr) {
							perr = gleann.NewPluginUnavailableError("vision", "could not be reached: "+gleann.TransportReason(perr), perr)
						}
						out[job.idx] = result{err: fmt.Errorf("analysing %s: %w", fe.Path, perr)}
						continue
					}
					// Fallback to native if AnalyzePDF fails
					nt.unavailable = true
					p.Warnf("Warning: vision extraction failed for %s, falling back to native text: %v\n", filepath.Base(fe.Path), perr)
				}

				// Try native extractor for binary document formats (PDF, DOCX, etc.).
				// (Only if plugin didn't succeed)
				if !pluginSucceeded && nativeExtractor.CanRead(fe.Path) {
					md, nerr := nativeExtractor.Extract(fe.Path)
					if nerr != nil {
						p.Warnf("Warning: native extraction failed for %s: %v\n", filepath.Base(fe.Path), nerr)
						if !nativeRejectsFile(nerr) {
							nt.unavailable = true
							recordErr(fmt.Errorf("extracting %s: %w", fe.Path, nerr))
						} else {
							nt.damaged = nerr
							if ro.PluginErrorsFatal {
								recordErr(fmt.Errorf("extracting %s: %w: %w", fe.Path, ErrDamagedFile, nerr))
							}
						}
						out[job.idx] = result{err: readErr}
						continue
					}
					if md = strings.TrimSpace(md); md == "" {
						// Other formats may hold a scan that a plugin or model
						// installed later can read: see skipMemory.
						nt.empty = ext == ".md" || ext == ".txt"
						out[job.idx] = result{}
						continue
					}
					if onlyTitle(md, fe.Path) {
						if ro.PluginErrorsFatal { // an upload: say so instead of indexing a file name
							out[job.idx] = result{}
							continue
						}
						nt.onlyTitle = true
						// A document plugin installed later may read it.
						nt.fallback = nt.fallback || pluginManager == nil || pluginManager.FindDocumentExtractor(ext) == nil
					}

					relPath := sourceRel(dir, fe.Path)
					promoted := promoteSemanticHeadings(md)
					marks := nativePageMarks(relPath, md, promoted)
					mdChunker.SetPageMarks(marks)
					md = promoted
					mdChunks := mdChunker.ChunkMarkdown(md, relPath)

					var items []gleann.Item
					if len(mdChunks) == 0 {
						// Split plain text with SentenceSplitter instead of creating giant single chunks
						md = chunking.WithoutDateMarks(md)
						textChunks := splitter.Chunk(md)
						if len(textChunks) == 0 {
							textChunks = []string{md}
						}
						for idx, tc := range textChunks {
							items = append(items, gleann.Item{
								Text: tc,
								Metadata: map[string]any{
									"source":       relPath,
									"extractor":    "native",
									"chunk_index":  idx,
									"total_chunks": len(textChunks),
									"kind":         "docs",
									"is_test":      false,
									"ext":          chunking.FileExt(relPath),
									"is_vendor":    false,
								},
							})
						}
					} else {
						for _, ch := range mdChunks {
							ch.Metadata["source"] = relPath
							ch.Metadata["extractor"] = "native"
							ch.Metadata["kind"] = "docs"
							ch.Metadata["is_test"] = false
							ch.Metadata["is_vendor"] = false
							items = append(items, gleann.Item{
								Text:     ch.Text,
								Metadata: ch.Metadata,
							})
						}
					}

					// Generate graph-ready PluginResult from extracted markdown
					// so native-extracted documents also feed the knowledge graph.
					pResult := gleann.MarkdownToPluginResult(md, relPath)
					if pResult != nil {
						pResult.PageMarks = marks
					}
					if pResult != nil && (len(pResult.Nodes) > 0 || pResult.Markdown != "") {
						addPluginDoc(&PluginDoc{Result: pResult, SourcePath: relPath})
					}

					out[job.idx] = result{items: items, record: makeFileRecord(fe.Path, fe.Info, data)}
					continue
				}

				// Try multimodal processing for media files (images, audio, video).
				if mmProcessor != nil && mmProcessor.CanProcess(fe.Path) {
					ensureAudioPlugin(pluginManager, fe.Path, p)
					mr := mmProcessor.ProcessFile(fe.Path)
					if mr.Error != nil {
						p.Warnf("Warning: multimodal processing failed for %s: %v\n", filepath.Base(fe.Path), mr.Error)
						if pluginRejectsFile(mr.Error) {
							nt.damaged = mr.Error
						} else {
							nt.unavailable = true
						}
						recordErr(fmt.Errorf("processing %s: %w", fe.Path, mr.Error))
						out[job.idx] = result{record: makeFileRecord(fe.Path, fe.Info, data), err: readErr}
						continue
					}
					if desc := strings.TrimSpace(mr.Description); desc != "" {
						relPath := sourceRel(dir, fe.Path)
						items := mediaItems(desc, relPath, mr.MediaType, splitter)
						p.Printf("🎨 Multimodal: %s → %d chars\n", filepath.Base(fe.Path), len(desc))
						out[job.idx] = result{items: items, record: makeFileRecord(fe.Path, fe.Info, data)}
					} else {
						out[job.idx] = result{record: makeFileRecord(fe.Path, fe.Info, data)}
					}
					continue
				}

				if data == nil {
					data, err = os.ReadFile(fe.Path)
					if err != nil {
						nt.unavailable = true
						recordErr(fmt.Errorf("reading %s: %w", fe.Path, err))
						out[job.idx] = result{record: makeFileRecord(fe.Path, fe.Info, nil), err: readErr} // skip unreadable
						continue
					}
				}

				// Skip binary content (null bytes).
				if looksBinary(data) {
					out[job.idx] = result{record: makeFileRecord(fe.Path, fe.Info, data)}
					continue
				}

				text := textenc.WithoutBase64(textenc.Decode(data))
				if len(strings.TrimSpace(text)) == 0 {
					nt.empty = true
					out[job.idx] = result{record: makeFileRecord(fe.Path, fe.Info, data)}
					continue
				}

				relPath := sourceRel(dir, fe.Path)
				metadata := map[string]any{
					"source":    relPath,
					"file":      relPath,
					"file_path": relPath,
				}

				if tracker != nil {
					h := sha256.Sum256(data)
					metadata["hash"] = hex.EncodeToString(h[:])
				}

				// Markdown files get heading-aware chunking + graph structure.
				if chunking.IsMarkdownFile(fe.Path) {
					mdChunker.SetPageMarks(false)
					mdChunks := mdChunker.ChunkMarkdown(text, relPath)
					if len(mdChunks) > 0 {
						var items []gleann.Item
						for _, ch := range mdChunks {
							items = append(items, gleann.Item{
								Text:     ch.Text,
								Metadata: ch.Metadata,
							})
						}

						// Also produce graph-ready PluginResult for the document graph.
						plain := chunking.WithoutDateMarks(text)
						sections := chunking.ParseMarkdownHeadings(plain)
						if len(sections) > 0 {
							wordCount := len(strings.Fields(plain))
							addPluginDoc(&PluginDoc{
								Result:     MarkdownSectionsToPluginResult(sections, relPath, wordCount, plain),
								SourcePath: relPath,
							})
						}

						out[job.idx] = result{items: items, record: makeFileRecord(fe.Path, fe.Info, data)}
						continue
					}
					// No headings found — fall through to code/sentence chunking.
				}

				isCode := chunking.IsCodeFile(fe.Path)
				if !isCode {
					s := walker.SniffBytes(fe.Path, []byte(text))
					if s.Category == walker.CategoryCode || s.Category == walker.CategoryConfig {
						isCode = true
					}
				}

				var rawChunks []chunking.Chunk
				if isCode {
					rawChunks = codeSplitter.ChunkWithMetadata(text, metadata)
				} else {
					metadata["kind"] = "docs"
					metadata["is_test"] = false
					metadata["ext"] = chunking.FileExt(metadata["source"].(string))
					metadata["is_vendor"] = false
					rawChunks = splitter.ChunkWithMetadata(text, metadata)
				}

				var chunks []gleann.Item
				for _, rc := range rawChunks {
					chunks = append(chunks, gleann.Item{
						Text:     rc.Text,
						Metadata: rc.Metadata,
					})
				}
				out[job.idx] = result{items: chunks, record: makeFileRecord(fe.Path, fe.Info, data)}
			}
		}()
	}

	// Send all files to workers.
	for i, f := range files {
		jobCh <- indexedFile{FileEntry: f, idx: i}
	}
	close(jobCh)
	workers.Wait()

	// Collect results.
	total := 0
	for i := range out {
		total += len(out[i].items)
	}
	allItems := make([]gleann.Item, 0, total)
	var records []vault.FileRecord
	var readErrs []error
	for i := range out {
		r := out[i]
		out[i] = result{} // let the per-file slice go once copied
		if r.err != nil {
			readErrs = append(readErrs, r.err)
		}
		allItems = append(allItems, r.items...)
		if ro.Stats != nil && before[i] != nil {
			ro.Stats.seen(sourceRel(dir, files[i].Path), before[i])
		}
		if len(r.items) >= hugeSourceItems {
			p.Printf("ℹ️  %s alone gives %d passages; if it is a log or a data dump, exclude it with a line in .gleannignore\n", sourceRel(dir, files[i].Path), len(r.items))
		}
		if ro.Stats != nil && notes[i].fallback && len(r.items) > 0 {
			ro.Stats.Fallbacks = append(ro.Stats.Fallbacks, sourceRel(dir, files[i].Path))
		}
		if ro.Stats != nil && notes[i].onlyTitle {
			ro.Stats.OnlyTitle = append(ro.Stats.OnlyTitle, files[i].Path)
		}
		if nt := notes[i]; ro.Stats != nil && len(r.items) == 0 && r.err == nil && !nt.unavailable {
			switch path := files[i].Path; {
			case nt.empty:
				ro.Stats.Empty = append(ro.Stats.Empty, sourceRel(dir, path))
			case nt.damaged != nil:
				ro.Stats.Skipped = append(ro.Stats.Skipped, SkippedFile{Path: path, Err: nt.damaged})
			default:
				ro.Stats.NoText = append(ro.Stats.NoText, SkippedFile{Path: path, Err: errNoText})
			}
		}
		if r.record != nil && r.record.Hash != "" {
			records = append(records, *r.record)
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	if len(readErrs) > 0 {
		// A strict read must not hand a partial corpus to the caller: the
		// repair rebuild fails with the previous index restored instead.
		return nil, nil, errors.Join(readErrs...)
	}

	if tracker != nil && len(records) > 0 {
		_ = tracker.BatchUpsertRecords(ctx, records)
	}

	// Workers append plugin documents as they finish; restore file order.
	sortPluginDocs(pluginDocs)

	return allItems, pluginDocs, nil
}

// looksBinary reports whether the first 512 bytes contain a NUL character.
func looksBinary(data []byte) bool {
	check := data
	if len(check) > 512 {
		check = check[:512]
	}
	if bytes.HasPrefix(check, []byte("%PDF-")) {
		return true
	}
	if textenc.HasUTF16BOM(check) {
		return strings.ContainsRune(textenc.Decode(check), 0)
	}
	return bytes.ContainsRune(check, 0)
}

func mediaTypeName(t multimodal.MediaType) string {
	switch t {
	case multimodal.MediaTypeAudio:
		return "audio"
	case multimodal.MediaTypeVideo:
		return "video"
	}
	return "image"
}

// visionPDFItems converts a vision PDF analysis into per-page chunks and the
// concatenated markdown used for the document graph.
func visionPDFItems(analysis *multimodal.PDFAnalysis, relPath string, mdChunker *chunking.MarkdownChunker) ([]gleann.Item, string) {
	var items []gleann.Item
	var fullMd strings.Builder

	for _, page := range analysis.Pages {
		var pageMd strings.Builder
		fmt.Fprintf(&pageMd, "--- Page %d ---\n", page.PageNum)
		if page.Description != "" {
			fmt.Fprintln(&pageMd, page.Description)
		}
		if page.Tables != nil {
			for _, t := range page.Tables.Tables {
				fmt.Fprintln(&pageMd, t.Markdown)
			}
		}
		fullMd.WriteString(pageMd.String() + "\n")

		// Chunk this page specifically
		mdChunker.SetPageMarks(true)
		mdChunks := mdChunker.ChunkMarkdown(pageMd.String(), relPath)
		if len(mdChunks) == 0 {
			items = append(items, gleann.Item{
				Text:     pageMd.String(),
				Metadata: map[string]any{"source": relPath, "extractor": "vision_rag", "page": page.PageNum, "has_image": true},
			})
		} else {
			for _, ch := range mdChunks {
				ch.Metadata["source"] = relPath
				ch.Metadata["extractor"] = "vision_rag"
				ch.Metadata["page"] = page.PageNum
				ch.Metadata["has_image"] = true
				items = append(items, gleann.Item{
					Text:     ch.Text,
					Metadata: ch.Metadata,
				})
			}
		}
	}
	return items, fullMd.String()
}

// readDocumentsForFilesStrict is readDocumentsForFiles for an incremental
// update: a changed source that exists but cannot be read (including a failure
// of its configured plugin or native extractor) is an error, so the caller can
// fail the sync before the update deletes passages it could not re-create.
func readDocumentsForFilesStrict(ctx context.Context, dir string, filePaths []string, ro ReadOptions, p *printer) ([]gleann.Item, []*PluginDoc, []vault.FileRecord, error) {
	return readDocumentsForFilesMode(ctx, dir, filePaths, ro, p, true)
}

func readDocumentsForFilesMode(ctx context.Context, dir string, filePaths []string, ro ReadOptions, p *printer, strict bool) ([]gleann.Item, []*PluginDoc, []vault.FileRecord, error) {
	if len(filePaths) == 0 {
		return nil, nil, nil, nil
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	mode, mmProcessor := ro.Mode, ro.Multimodal

	pluginManager, closePlugins := openPluginManager(ro.NoPlugins, mode, ro.PluginStartTimeout)
	defer closePlugins()
	nativeFallbacks := 0
	nativeExtractor := gleann.NewNativeExtractor()
	ignoreMatcher := walker.NewMatcher(dir, ro.IncludeSubmodules, nil)

	splitter := chunking.NewSentenceSplitter(ro.ChunkSize, ro.ChunkOverlap)
	splitter.MaxTokens = ro.MaxTokens
	astCfg := chunking.DefaultASTChunkerConfig()
	astCfg.MaxChunkSize = ro.ChunkSize
	astCfg.ChunkOverlap = ro.ChunkOverlap
	astCfg.SignaturesOnly = ro.SignaturesOnly
	codeSplitter := chunking.NewASTChunker(astCfg)
	mdChunker := chunking.NewMarkdownChunker(ro.ChunkSize, ro.ChunkOverlap)
	mdChunker.SetMaxTokens(ro.MaxTokens)

	eligibility := CollectOptions{
		Mode:            mode,
		PluginManager:   pluginManager,
		NativeExtractor: nativeExtractor,
		Multimodal:      mmProcessor,
	}

	var allItems []gleann.Item
	var pluginDocs []*PluginDoc
	var records []vault.FileRecord
	var readErrs []error
	addRecord := func(path string, info os.FileInfo, data []byte) {
		if rec := makeFileRecord(path, info, data); rec != nil && rec.Hash != "" {
			records = append(records, *rec)
		}
	}
	// recordReadErr is strict mode's policy: a source that exists but cannot
	// be read must abort the incremental update (returning the error before
	// any passage is deleted). A vanished file is a deletion, not an error.
	recordReadErr := func(path, action string, err error) {
		if strict && err != nil && !fsretry.IsGone(err) {
			readErrs = append(readErrs, fmt.Errorf("%s %s: %w", action, path, err))
		}
	}
	// skipDamaged leaves a file out whose content cannot be converted. False
	// means the caller treats err as any other failure.
	skipDamaged := func(path string, err error) bool {
		if !strict || !ro.SkipDamaged || ro.Stats == nil {
			return false
		}
		p.Warnf("Warning: skipping %s: %s\n", filepath.Base(path), shortReason(err))
		ro.Stats.Skipped = append(ro.Stats.Skipped, SkippedFile{Path: path, Err: err})
		return true
	}

	markEmpty := func(relPath string) {
		if ro.Stats != nil {
			ro.Stats.Empty = append(ro.Stats.Empty, relPath)
		}
	}

	for _, filePath := range filePaths {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		info, err := os.Stat(filePath)
		if err != nil || !info.Mode().IsRegular() {
			recordReadErr(filePath, "reading", err)
			continue
		}

		absFilePath := filePath
		if afp, err := filepath.Abs(filePath); err == nil {
			absFilePath = afp
		}
		relPath, rerr := filepath.Rel(dir, absFilePath)
		if rerr != nil || relPath == "" {
			relPath = filepath.Base(filePath)
		}
		relPath = filepath.ToSlash(relPath)
		if ignoreMatcher.ShouldIgnore(relPath, false) {
			continue
		}

		if ro.Stats != nil {
			ro.Stats.seen(relPath, info)
		}

		ext := strings.ToLower(filepath.Ext(filePath))

		// The rule of a build: a file that grew too large, or became binary or
		// minified, leaves the index.
		if !fileEligible(filePath, info, eligibility) {
			addRecord(filePath, info, nil)
			continue
		}

		if info.Size() == 0 {
			addRecord(filePath, info, nil)
			markEmpty(relPath)
			continue
		}

		// Plugin extraction, for the same files as in a build.
		if pluginManager != nil && !(ext == ".pdf" && visionPDFEnabled(mmProcessor)) && !(mmProcessor != nil && mmProcessor.CanProcess(filePath)) {
			if plugin := pluginManager.FindDocumentExtractor(ext); plugin != nil {
				pResult, perr := pluginManager.ProcessStructuredOpts(plugin, filePath, gleann.ProcessOptions{Context: ctx, RetryStart: ro.RetryPluginStart, WaitBusy: !ro.PluginErrorsFatal})
				var items []gleann.Item
				if perr == nil {
					items = pluginItems(mdChunker, plugin, pResult, relPath)
				}
				// A document that the plugin found no text in keeps its name.
				noText := perr == nil && len(items) == 0 && nativeExtractor.CanRead(filePath)
				if perr == nil && !noText {
					allItems = append(allItems, items...)
					pluginDocs = append(pluginDocs, &PluginDoc{Result: pResult, SourcePath: relPath})
					addRecord(filePath, info, nil)
					continue
				}
				retried := ro.PluginRetry[filePath] && nativeExtractor.CanRead(filePath)
				if noText || retried {
					// Read natively, like the last time.
				} else if pluginRejectsFile(perr) && strict && ro.SkipDamaged {
					// Like a build: what the plugin refuses may still be
					// readable natively.
					if !nativeExtractor.CanRead(filePath) && skipDamaged(filePath, perr) {
						continue
					}
				} else if strict {
					readErrs = append(readErrs, fmt.Errorf("extracting %s: %w", filePath, perr))
					continue
				}
				if !noText && (!strict || ro.SkipDamaged || retried) {
					if readableWithoutPlugin(nativeExtractor, filePath) {
						nativeFallbacks++
						if ro.Stats != nil && pluginWasAway(perr) {
							ro.Stats.Fallbacks = append(ro.Stats.Fallbacks, relPath)
						}
						p.Warnf("Warning: plugin %s failed to extract %s: %v (fallback to native)\n", plugin.Name, filepath.Base(filePath), perr)
					} else {
						p.Warnf("Warning: skipping %s: %s\n", filepath.Base(filePath), shortReason(perr))
						continue
					}
				}
			}
		}

		// Multimodal PDF Vision RAG extraction
		if ext == ".pdf" && mmProcessor != nil {
			pdfCfg := multimodal.DefaultPDFConfig()
			pdfCfg.Context = ctx
			analysis, perr := mmProcessor.AnalyzePDF(filePath, pdfCfg)
			if perr == nil && analysis != nil {
				items, fullMd := visionPDFItems(analysis, relPath, mdChunker)
				allItems = append(allItems, items...)

				pResult := gleann.MarkdownToPluginResult(fullMd, relPath)
				if pResult != nil {
					pResult.PageMarks = true
				}
				if pResult != nil && (len(pResult.Nodes) > 0 || pResult.Markdown != "") {
					pluginDocs = append(pluginDocs, &PluginDoc{Result: pResult, SourcePath: relPath})
				}
				addRecord(filePath, info, nil)
				continue
			}
			p.Warnf("Warning: incremental vision extraction failed for %s, falling back to native text: %v\n", filepath.Base(filePath), perr)
		}

		// Native extraction (PDF, DOCX, etc.).
		if nativeExtractor.CanRead(filePath) {
			md, nerr := nativeExtractor.Extract(filePath)
			if nativeRejectsFile(nerr) && skipDamaged(filePath, nerr) {
				continue
			}
			if nerr == nil {
				md = strings.TrimSpace(md)
				if md != "" {
					if ro.Stats != nil && onlyTitle(md, filePath) {
						ro.Stats.OnlyTitle = append(ro.Stats.OnlyTitle, filePath)
						if pluginManager == nil || pluginManager.FindDocumentExtractor(ext) == nil {
							ro.Stats.Fallbacks = append(ro.Stats.Fallbacks, relPath)
						}
					}
					promoted := promoteSemanticHeadings(md)
					marks := nativePageMarks(relPath, md, promoted)
					mdChunker.SetPageMarks(marks)
					md = promoted
					mdChunks := mdChunker.ChunkMarkdown(md, relPath)
					if len(mdChunks) == 0 {
						md = chunking.WithoutDateMarks(md)
						textChunks := splitter.Chunk(md)
						if len(textChunks) == 0 {
							textChunks = []string{md}
						}
						for idx, tc := range textChunks {
							allItems = append(allItems, gleann.Item{
								Text: tc,
								Metadata: map[string]any{
									"source":       relPath,
									"extractor":    "native",
									"kind":         "docs",
									"is_test":      false,
									"is_vendor":    false,
									"chunk_index":  idx,
									"total_chunks": len(textChunks),
									"ext":          chunking.FileExt(relPath),
								},
							})
						}
					} else {
						for _, ch := range mdChunks {
							ch.Metadata["source"] = relPath
							ch.Metadata["extractor"] = "native"
							ch.Metadata["kind"] = "docs"
							ch.Metadata["is_test"] = false
							ch.Metadata["is_vendor"] = false
							allItems = append(allItems, gleann.Item{Text: ch.Text, Metadata: ch.Metadata})
						}
					}
					pResult := gleann.MarkdownToPluginResult(md, relPath)
					if pResult != nil {
						pResult.PageMarks = marks
					}
					if pResult != nil && (len(pResult.Nodes) > 0 || pResult.Markdown != "") {
						pluginDocs = append(pluginDocs, &PluginDoc{Result: pResult, SourcePath: relPath})
					}
				} else if ext == ".md" || ext == ".txt" {
					// Other formats may hold a scan that a plugin or model
					// installed later can read: see skipMemory.
					markEmpty(relPath)
				}
			}
			recordReadErr(filePath, "extracting", nerr)
			addRecord(filePath, info, nil)
			continue
		}

		// Multimodal processing (images, audio, video).
		if mmProcessor != nil && mmProcessor.CanProcess(filePath) {
			ensureAudioPlugin(pluginManager, filePath, p)
			mr := mmProcessor.ProcessFile(filePath)
			if pluginRejectsFile(mr.Error) && skipDamaged(filePath, mr.Error) {
				continue
			}
			// A failing vision model or audio plugin has no fallback here: the
			// file would lose its passages, so strict mode reports it.
			recordReadErr(filePath, "processing", mr.Error)
			if mr.Error == nil {
				if desc := strings.TrimSpace(mr.Description); desc != "" {
					allItems = append(allItems, mediaItems(desc, relPath, mr.MediaType, splitter)...)
				}
			}
			addRecord(filePath, info, nil)
			continue
		}

		// Text file: read, detect binary, chunk.
		data, err := os.ReadFile(filePath)
		if err != nil {
			recordReadErr(filePath, "reading", err)
			continue
		}
		if looksBinary(data) {
			addRecord(filePath, info, data)
			continue
		}

		text := textenc.WithoutBase64(textenc.Decode(data))
		if len(strings.TrimSpace(text)) == 0 {
			addRecord(filePath, info, data)
			markEmpty(relPath)
			continue
		}

		metadata := map[string]any{
			"source":    relPath,
			"file":      relPath,
			"file_path": relPath,
		}

		rec := makeFileRecord(filePath, info, data)
		if rec != nil && rec.Hash != "" {
			metadata["hash"] = rec.Hash
			records = append(records, *rec)
		}

		// Markdown files get heading-aware chunking.
		if chunking.IsMarkdownFile(filePath) {
			mdChunker.SetPageMarks(false)
			mdChunks := mdChunker.ChunkMarkdown(text, relPath)
			if len(mdChunks) > 0 {
				for _, ch := range mdChunks {
					allItems = append(allItems, gleann.Item{Text: ch.Text, Metadata: ch.Metadata})
				}
				plain := chunking.WithoutDateMarks(text)
				sections := chunking.ParseMarkdownHeadings(plain)
				if len(sections) > 0 {
					wordCount := len(strings.Fields(plain))
					pluginDocs = append(pluginDocs, &PluginDoc{
						Result:     MarkdownSectionsToPluginResult(sections, relPath, wordCount, plain),
						SourcePath: relPath,
					})
				}
				continue
			}
		}

		// Code or sentence chunking.
		var rawChunks []chunking.Chunk
		isCode := chunking.IsCodeFile(filePath)
		if !isCode {
			sn := walker.SniffBytes(filePath, []byte(text))
			if sn.Category == walker.CategoryCode || sn.Category == walker.CategoryConfig {
				isCode = true
			}
		}
		if isCode {
			rawChunks = codeSplitter.ChunkWithMetadata(text, metadata)
		} else {
			metadata["kind"] = "docs"
			metadata["is_test"] = false
			metadata["ext"] = chunking.FileExt(metadata["source"].(string))
			metadata["is_vendor"] = false
			rawChunks = splitter.ChunkWithMetadata(text, metadata)
		}
		for _, rc := range rawChunks {
			allItems = append(allItems, gleann.Item{Text: rc.Text, Metadata: rc.Metadata})
		}
	}

	if len(readErrs) > 0 {
		// The caller must not apply a partial update over sources it could not
		// read; report every failed file so the sync fails before mutating.
		return nil, nil, nil, errors.Join(readErrs...)
	}
	reportFallbacks(p, nativeFallbacks, ro.Stats)
	if ro.Stats != nil {
		reportWithoutText(p, dir, ro.Stats.OnlyTitle, pluginManager != nil && pluginManager.FindDocumentExtractor(".pdf") != nil)
	}
	return allItems, pluginDocs, records, nil
}

// visionPDFEnabled reports whether PDFs go through the vision model. A
// processor without a model cannot analyse PDFs, so it must not keep a working
// document plugin from reading them.
func visionPDFEnabled(p *multimodal.Processor) bool {
	return p != nil && p.Model != ""
}

// fileInMode reports whether a file of this extension is indexed in mode
// (the same rule readDocumentsForFiles applies). Files outside the mode are
// skipped by the reader, so callers must not delete their passages.
func fileInMode(mode Mode, path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch mode {
	case ModeCode:
		if IsOfficeDocExtension(ext) || binaryExts[ext] {
			return false
		}
		return IsCodeExtension(ext) || IsDocumentationExtension(ext)
	case ModeDocs:
		return IsOfficeDocExtension(ext) || IsDocumentationExtension(ext)
	}
	return true
}

// sniffedCode reports whether path is a file that a code index knows by its
// content only (a script without an extension, a Dockerfile). A sync in code
// mode that finds it no longer eligible removes it; the files of other modes
// that it leaves alone never look like this one.
func sniffedCode(indexMode string, mode Mode, path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return mode == ModeCode && indexMode == string(ModeCode) &&
		!IsCodeExtension(ext) && !IsDocumentationExtension(ext) && !IsOfficeDocExtension(ext) && !binaryExts[ext]
}

// setPluginProvenance records in a chunk's metadata which document plugin
// produced its text (and the page count it reported), for gleann_doc_info.
// Indexes written before these keys existed simply lack them.
func setPluginProvenance(md map[string]any, plugin *gleann.Plugin, pages *int) {
	md["extractor"] = "plugin"
	md["plugin"] = plugin.Name
	if plugin.Version != "" {
		md["plugin_version"] = plugin.Version
	}
	if pages != nil && *pages > 0 {
		md["page_count"] = *pages
	}
}

// promoteSemanticHeadings applies A5 semantic-heading promotion unless the
// build-time ablation switch disables it (GLEANN_SEMANTIC_HEADINGS=0).
func promoteSemanticHeadings(md string) string {
	if os.Getenv("GLEANN_SEMANTIC_HEADINGS") == "0" || os.Getenv("GLEANN_DISABLE_SEMANTIC_HEADINGS") == "1" {
		return md
	}
	return gleann.PromoteSemanticHeadingsMarkdown(md)
}
