package indexing

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/walker"
)

// namedFiles turns the paths a caller named into absolute paths below docsDir,
// each once however often and in whatever spelling it was named: a repeated
// path would store its passages twice. A path that reaches docsDir through a
// symlink gets the name it has below docsDir. outside lists the paths that are
// not in docsDir.
func namedFiles(docsDir string, files []string) (named, outside []string) {
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		abs := filepath.Clean(f)
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(docsDir, f)
		}
		if !pathBelow(docsDir, abs) {
			root, err := filepath.EvalSymlinks(docsDir)
			if err != nil {
				root = docsDir
			}
			// Only the directory is resolved first: a symlink inside docsDir
			// is indexed under its own name.
			real := filepath.Join(realPath(filepath.Dir(abs)), filepath.Base(abs))
			if !pathBelow(root, real) {
				real = realPath(abs)
			}
			if !pathBelow(root, real) {
				outside = append(outside, f)
				continue
			}
			rel, _ := filepath.Rel(root, real)
			abs = filepath.Join(docsDir, rel)
		}
		if !seen[abs] {
			seen[abs] = true
			named = append(named, abs)
		}
	}
	return named, outside
}

// ignoredBelow reports whether the full walk of docsDir leaves out the file
// path: by its own name or because it does not enter one of its directories.
func ignoredBelow(m *walker.Matcher, docsDir, path string) bool {
	rel, err := filepath.Rel(docsDir, path)
	if err != nil || rel == "." {
		return false
	}
	rel = filepath.ToSlash(rel)
	for i, c := range rel {
		if c == '/' && m.ShouldIgnore(rel[:i], true) {
			return true
		}
	}
	return m.ShouldIgnore(rel, false)
}

// realPath resolves the symlinks of path; of a path that does not exist, those
// of its longest existing parent.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	if parent := filepath.Dir(path); parent != path {
		return filepath.Join(realPath(parent), filepath.Base(path))
	}
	return path
}

// pathBelow reports whether path is dir or lies below it.
func pathBelow(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type changes struct{ changed, deleted []string }

// changedBelow finds what differs from the index in the directories dirs: a
// caller may name a directory, and a watcher reports one that was moved in.
func changedBelow(ctx context.Context, opts SyncOptions, docsDir string, dirs []string) (changes, error) {
	var out changes
	pluginManager, closePlugins := openPluginManager(opts.NoPlugins, opts.mode(), opts.Config.PluginStartTimeout)
	defer closePlugins()
	entries, err := CollectEligibleFiles(ctx, docsDir, CollectOptions{
		Mode:              opts.mode(),
		IncludeSubmodules: opts.IncludeSubmodules,
		PluginManager:     pluginManager,
		NativeExtractor:   gleann.NewNativeExtractor(),
		Multimodal:        newMultimodalProcessorFor(opts.Config, &opts.Options, opts.printer().Printf),
	})
	if err != nil {
		return out, fmt.Errorf("scanning workspace: %w", err)
	}
	below := func(path string) bool {
		for _, d := range dirs {
			if pathBelow(d, path) {
				return true
			}
		}
		return false
	}
	var files []string
	for _, e := range entries {
		if below(e.Path) {
			files = append(files, e.Path)
		}
	}
	manifest, _ := gleann.LoadIndexManifest(opts.Config.IndexDir, opts.Name)
	if manifest == nil {
		out.changed = files
		return out, nil
	}
	diff, _, err := gleann.QuickDiffDirectory(manifest, docsDir, files)
	if err != nil {
		out.changed = files
		return out, nil
	}
	for _, rel := range append(diff.Added, diff.Modified...) {
		out.changed = append(out.changed, filepath.Join(docsDir, rel))
	}
	// The diff calls everything outside dirs deleted as well. A file that is
	// still there but no longer eligible is left to the next full sync, which
	// knows what other modes put into the index.
	for _, rel := range diff.Deleted {
		path := filepath.Join(docsDir, rel)
		if _, err := os.Lstat(path); below(path) && os.IsNotExist(err) {
			out.deleted = append(out.deleted, path)
		}
	}
	return out, nil
}

// appendNew appends the paths of more that list does not have yet.
func appendNew(list, more []string) []string {
	have := make(map[string]bool, len(list))
	for _, f := range list {
		have[f] = true
	}
	for _, f := range more {
		if !have[f] {
			have[f] = true
			list = append(list, f)
		}
	}
	return list
}

// reportUnknown names the paths that are neither on disk nor in the index: most
// likely they are misspelt, or relative to another directory.
func reportUnknown(p *printer, indexDir, name, docsDir string, gone []string) {
	if len(gone) == 0 {
		return
	}
	manifest, err := gleann.LoadIndexManifest(indexDir, name)
	if err != nil || manifest == nil {
		return
	}
	var unknown []string
	for _, path := range gone {
		rel := sourceRel(docsDir, path)
		_, known := manifest.Entries[rel]
		for key := range manifest.Entries {
			if known {
				break
			}
			known = strings.HasPrefix(key, rel+"/")
		}
		if !known {
			unknown = append(unknown, rel)
		}
	}
	if len(unknown) > 0 {
		p.Warnf("warning: neither on disk nor in the index (paths are relative to %s): %s\n", docsDir, strings.Join(unknown, ", "))
	}
}
