package indexing

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// fallbackRetryAfter is how long a sync leaves a plugin that is not running
// alone before it tries to start it again for the files it did not read.
const fallbackRetryAfter = time.Hour

// Files that the native reader read because their document plugin was not
// available hold less text than they could. They do not change afterwards, so a
// sync would call them up to date for ever: their sources are remembered and
// read again once the plugin answers.

// dueFallbacks returns the remembered files to read again now.
func dueFallbacks(ctx context.Context, indexDir, name, dir string, pm *gleann.PluginManager) []string {
	if pm == nil {
		return nil
	}
	if err := gleann.RecordTitleOnlySources(ctx, indexDir, name, isPaperDocument); err != nil {
		log.Printf("documents without text not looked up: %v", err)
	}
	known := gleann.LoadFallbackSources(ctx, indexDir, name)
	if len(known) == 0 {
		return nil
	}
	ready := map[*gleann.Plugin]bool{}
	var due []string
	for src, s := range known {
		plugin := pm.FindDocumentExtractor(strings.ToLower(filepath.Ext(src)))
		if plugin == nil {
			continue
		}
		up, asked := ready[plugin]
		if !asked {
			h, err := pm.PingPlugin(plugin)
			up = err == nil && h.Ready
			ready[plugin] = up
		}
		if !up && (len(plugin.Command) == 0 || time.Since(s.At) < fallbackRetryAfter) {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(src))
		if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
			due = append(due, path)
		}
	}
	slices.Sort(due)
	return due
}

// readAsText returns the files that an older version indexed as plain text and that
// there is a reader for now. They do not change, so a sync would leave them so.
func readAsText(ctx context.Context, indexDir, name, dir string) (files []string) {
	sources, err := gleann.SourcesReadAsText(ctx, indexDir, name)
	if err != nil {
		log.Printf("documents read as text not looked up: %v", err)
		return nil
	}
	native := gleann.NewNativeExtractor()
	for _, src := range sources {
		if path := filepath.Join(dir, filepath.FromSlash(src)); native.CanRead(path) {
			files = append(files, path)
		}
	}
	return files
}

// updateFallbacks records the outcome of a build (all: every file was read) or
// of a sync that read the files in tried.
func updateFallbacks(ctx context.Context, indexDir, name, dir string, all bool, tried, fallbacks []string) error {
	known := gleann.LoadFallbackSources(ctx, indexDir, name)
	before := len(known)
	if all {
		clear(known)
	}
	for _, f := range tried {
		delete(known, sourceRel(dir, f))
	}
	if len(known) == before && len(fallbacks) == 0 {
		return nil
	}
	for _, src := range fallbacks {
		known[src] = gleann.SkippedSource{At: time.Now()}
	}
	return gleann.SaveFallbackSources(ctx, indexDir, name, known)
}

// pluginWasAway reports whether err means that the plugin could not be asked,
// as opposed to one that answered with an error for this file.
func pluginWasAway(err error) bool { return errors.Is(err, gleann.ErrPluginUnavailable) }
