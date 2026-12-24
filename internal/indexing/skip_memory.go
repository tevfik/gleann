package indexing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/pkg/gleann"
)

// skipRetryAfter is how long a sync trusts that a file cannot be converted.
// What a plugin can read may change without a new version (an OCR language or
// a model was added), so the file gets another try now and then.
const skipRetryAfter = 24 * time.Hour

// errNoText is the reason recorded for a file that was read without finding
// anything to index.
var errNoText = errors.New("no text found")

// skipMemory is what earlier syncs learned about files that cannot be
// converted or hold no text (gleann.SkippedSource). Reading them again at
// every sync can be slow: photos go through text recognition, and a long
// recording without speech is transcribed to the end first.
type skipMemory struct {
	dir     string // source directory
	readers string
	known   map[string]gleann.SkippedSource
	now     time.Time
}

func loadSkipMemory(ctx context.Context, name, dir string, opts *Options) *skipMemory {
	return &skipMemory{
		dir: dir, readers: readersID(opts), now: time.Now(),
		known: gleann.LoadSkippedSources(ctx, opts.Config.IndexDir, name),
	}
}

// readersID identifies everything that decides whether a file can be read.
func readersID(opts *Options) string {
	b, _ := json.Marshal([]any{gleann.GetGleannVersion(), gleann.GetInstalledPluginVersions(), opts.NoPlugins, opts.mode(),
		opts.multimodalModel(), os.Getenv("GLEANN_MULTIMODAL_MODEL"), opts.Config.AudioLanguage})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// filter splits changed into the files to read and those known to fail again.
func (m *skipMemory) filter(changed []string) (read, known []string) {
	for _, f := range changed {
		s, ok := m.known[sourceRel(m.dir, f)]
		if ok && s.Readers == m.readers && m.now.Sub(s.At) < skipRetryAfter && !s.At.After(m.now) {
			if fi, err := os.Stat(f); err == nil && fi.Size() == s.Size && fi.ModTime().UnixNano() == s.ModTime {
				known = append(known, f)
				continue
			}
		}
		read = append(read, f)
	}
	return read, known
}

// update records the outcome of a sync that tried the files in tried and left
// out those in skipped. Records of files that are gone are dropped.
func (m *skipMemory) update(ctx context.Context, indexDir, name string, tried []string, skipped []SkippedFile, states map[string]gleann.SourceState) error {
	next := maps.Clone(m.known)
	for _, f := range tried {
		delete(next, sourceRel(m.dir, f))
	}
	for _, s := range skipped {
		src := sourceRel(m.dir, s.Path)
		if fi, err := os.Stat(s.Path); err == nil {
			// Changed since it was read: what was found does not hold for it.
			if read, ok := states[src]; ok && read != gleann.SourceStateOf(fi) {
				delete(next, src)
				continue
			}
			next[src] = gleann.SkippedSource{Size: fi.Size(), ModTime: fi.ModTime().UnixNano(),
				Readers: m.readers, At: m.now, Reason: shortReason(s.Err)}
		}
	}
	maps.DeleteFunc(next, func(src string, _ gleann.SkippedSource) bool {
		_, err := os.Stat(filepath.Join(m.dir, filepath.FromSlash(src)))
		return fsretry.IsGone(err)
	})
	if maps.Equal(next, m.known) {
		return nil
	}
	return gleann.SaveSkippedSources(ctx, indexDir, name, next)
}

// report says which files a sync did not try again.
func (m *skipMemory) report(p *printer, known []string) {
	if len(known) == 0 {
		return
	}
	names := make([]string, 0, len(known))
	for _, f := range known {
		names = append(names, sourceRel(m.dir, f))
	}
	slices.Sort(names)
	if len(names) > 5 {
		names = append(names[:5], "...")
	}
	p.Printf("ℹ️  %d file(s) still not indexed, damaged or without text: %s (tried again when they change, when gleann or a plugin is updated, or after a day)\n",
		len(known), strings.Join(names, ", "))
}

// filesWithoutItems returns the files of a strict read that gave no items for
// no other reason than having nothing to index: failures, damaged files and
// empty text files are reported elsewhere.
func filesWithoutItems(dir string, files []string, items []gleann.Item, stats ReadStats) []SkippedFile {
	seen := make(map[string]bool, len(files))
	for _, it := range items {
		if src, ok := it.Metadata["source"].(string); ok {
			seen[src] = true
		}
	}
	for _, src := range stats.Empty {
		seen[src] = true
	}
	for _, s := range stats.Skipped {
		seen[sourceRel(dir, s.Path)] = true
	}
	var out []SkippedFile
	for _, f := range files {
		if !seen[sourceRel(dir, f)] {
			out = append(out, SkippedFile{Path: f, Err: errNoText})
		}
	}
	return out
}

// recordWithoutItems remembers the files a build read without finding anything
// to index. Without it the first sync after a build reads them all again.
func recordWithoutItems(ctx context.Context, name, docsDir string, opts *Options, stats ReadStats, p *printer) {
	dir := absSourceDir(docsDir)
	if err := gleann.RecordEmptySourcesRead(ctx, opts.Config.IndexDir, name, dir, stats.Empty, stats.States); err != nil {
		p.Warnf("warning: %v\n", err)
	}
	if err := updateFallbacks(ctx, opts.Config.IndexDir, name, dir, true, nil, stats.Fallbacks); err != nil {
		p.Warnf("warning: %v\n", err)
	}
	skips := loadSkipMemory(ctx, name, dir, opts)
	if err := skips.update(ctx, opts.Config.IndexDir, name, nil, slices.Concat(stats.Skipped, stats.NoText), stats.States); err != nil {
		p.Warnf("warning: %v\n", err)
	}
}
