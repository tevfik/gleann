package indexing

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/walker"
)

// FileEntry is a file eligible for indexing.
type FileEntry struct {
	Path string
	Info os.FileInfo
}

// CollectOptions configures CollectEligibleFiles. All extractor fields are
// optional; they widen the set of binary extensions that are accepted.
type CollectOptions struct {
	Mode              Mode
	IncludeSubmodules bool
	PluginManager     *gleann.PluginManager
	NativeExtractor   *gleann.NativeExtractor
	Multimodal        *multimodal.Processor

	// OnExternalSymlink is called for every file skipped because it is a
	// symlink to a target outside dir (see walker.FollowExternalSymlinks).
	OnExternalSymlink func(path string)

	// OnUnreadable is called for every document that no reader here knows, such
	// as a .doc file without the document plugin.
	OnUnreadable func(path string)
}

// CollectEligibleFiles walks dir and returns files eligible for indexing,
// respecting .gitignore/.gleannignore, submodules, hidden dirs, binary
// extensions and the mode filter. The walk stops early when ctx is done.
func CollectEligibleFiles(ctx context.Context, dir string, co CollectOptions) ([]FileEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts := walker.Options{
		IncludeSubmodules: co.IncludeSubmodules,
		FollowSymlinks:    true,
		OnExternalSymlink: co.OnExternalSymlink,
	}

	var files []FileEntry
	err := walker.Walk(dir, opts, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if d.IsDir() {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		if !fileEligible(path, info, co) {
			if co.OnUnreadable != nil && info.Size() > 0 && unreadableDocument(path, co) {
				co.OnUnreadable(path)
			}
			return nil
		}
		files = append(files, FileEntry{Path: path, Info: info})
		return nil
	})
	sortFileEntries(dir, files)
	return files, err
}

// fileEligible reports whether a build in co.Mode indexes the file at path, by
// its extension, size and first bytes. A sync asks it about each changed file
// too, so that both agree on what belongs in the index. Ignore rules are the
// caller's.
func fileEligible(path string, info os.FileInfo, co CollectOptions) bool {
	pluginManager, nativeExtractor, mmProcessor, mode := co.PluginManager, co.NativeExtractor, co.Multimodal, co.Mode
	ext := strings.ToLower(filepath.Ext(path))

	// Skip binary extensions unless a plugin, native extractor, or multimodal can handle them
	canHandle := (pluginManager != nil && pluginManager.FindDocumentExtractor(ext) != nil) ||
		(nativeExtractor != nil && nativeExtractor.CanRead(path)) ||
		(mmProcessor != nil && mmProcessor.CanProcess(path))
	if binaryExts[ext] && !canHandle {
		return false
	}

	// Fast path: skip minified bundles
	if strings.Contains(strings.ToLower(filepath.Base(path)), ".min.") {
		return false
	}

	isStdCode := IsCodeExtension(ext)
	isStdDoc := IsDocumentationExtension(ext)
	isStdOffice := IsOfficeDocExtension(ext)

	var sniffResult *walker.SniffResult
	getSniff := func() walker.SniffResult {
		if sniffResult == nil {
			res, _ := walker.SniffFile(path)
			sniffResult = &res
		}
		return *sniffResult
	}

	switch mode {
	case ModeCode:
		// Code mode: source code, configs, and documentation text.
		// Office docs, binary files, and massive data dumps (>1MB) are skipped.
		// The size of a notebook is mostly its pictures, which are not indexed.
		if isStdOffice || info.Size() > 1<<20 && ext != ".ipynb" {
			return false
		}
		if !isStdCode && !isStdDoc {
			s := getSniff()
			if s.IsBinary || s.IsMinified {
				return false
			}
			if s.Category != walker.CategoryCode && s.Category != walker.CategoryConfig && s.Category != walker.CategoryDoc {
				return false
			}
		} else {
			// Verify text content for small files with code/doc extensions (protect against disguised binaries)
			if info.Size() > 0 && info.Size() < 2048 {
				s := getSniff()
				if s.IsBinary || s.IsMinified {
					return false
				}
			}
		}
	case ModeDocs:
		// Docs mode: office docs, PDFs, and documentation text. Pure code files are skipped.
		// The size of a mailbox is mostly its attachments, which it is read without.
		if (!isStdOffice && !isStdDoc && !canHandle) || info.Size() > 100<<20 && ext != ".mbox" {
			return false
		}
		if !isStdOffice && !canHandle {
			s := getSniff()
			if s.IsBinary || s.IsMinified {
				return false
			}
		}
	case ModeAll, "":
		hasMultimodal := mmProcessor != nil && mmProcessor.CanProcess(path)
		if !isStdOffice && !hasMultimodal && !canHandle {
			if info.Size() > 100<<20 {
				return false
			}
			s := getSniff()
			if s.IsBinary || s.IsMinified {
				return false
			}
		}
	}
	return true
}

// sortFileEntries orders files by their slash-form path relative to dir, the
// key of a passage source. WalkDir order differs (it sorts within each
// directory, so "a/x" comes before "a-b/x"), and native separators sort
// differently on Windows; this key gives the same passage order on every
// platform and does not depend on the walk.
func sortFileEntries(dir string, files []FileEntry) {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	keys := make(map[string]string, len(files))
	for _, f := range files {
		keys[f.Path] = sourceRel(dir, f.Path)
	}
	sort.SliceStable(files, func(i, j int) bool { return keys[files[i].Path] < keys[files[j].Path] })
}
