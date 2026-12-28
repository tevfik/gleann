package gleann

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/tevfik/gleann/internal/store"
)

// LoadIndexManifest returns the file inventory of an index for change
// detection. The index has no manifest file: its files table IS the manifest
// (RFC 003 sections 3.4 and 6.1), so the entries are built from store.Files
// with the same Path/Size/ModTime/Hash shape QuickDiffDirectory expects. The
// content hash is the one committed with the passages, so a
// synced-but-uncommitted file never looks indexed. An index in the old store
// format is refused (*OldFormatError).
func LoadIndexManifest(indexDir, name string) (*Manifest, error) {
	basePath := filepath.Join(indexDir, name, name)
	switch DetectStoreFormat(basePath) {
	case StoreOld:
		return nil, &OldFormatError{Name: name}
	case StoreNone:
		return nil, fmt.Errorf("loading the manifest of index %q: %w", name, ErrIndexNotFound)
	}
	st, err := openFormat2Store(basePath)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	files, err := st.Files(context.Background())
	if err != nil {
		return nil, fmt.Errorf("reading files table: %w", err)
	}
	entries := make(map[string]ManifestEntry, len(files))
	for path, f := range files {
		entries[path] = ManifestEntry{
			Path:    f.Path,
			Size:    f.Size,
			ModTime: f.MtimeNS,
			Hash:    f.Hash,
		}
	}
	sourceDir := ""
	if m, err := GetIndexMeta(indexDir, name); err == nil {
		sourceDir = m.SourceDir
	}
	return &Manifest{
		Version:   "1.0.0",
		IndexName: name,
		SourceDir: sourceDir,
		CreatedAt: time.Now(),
		RootHash:  ComputeRootHash(entries),
		Entries:   entries,
	}, nil
}

// RecordEmptySources writes the manifest rows of sources (paths relative to
// sourceDir) that were read and hold no text. The rows of other files come
// with their passages; these have none, and without a row change detection
// would report them at every sync. A source that has passages is left alone.
func RecordEmptySources(ctx context.Context, indexDir, name, sourceDir string, sources []string) error {
	return RecordEmptySourcesRead(ctx, indexDir, name, sourceDir, sources, nil)
}

// RecordEmptySourcesRead is RecordEmptySources for files that were read in the
// given states (see SetSourceStates): one that changed since gets no row, so the
// next sync reads it.
func RecordEmptySourcesRead(ctx context.Context, indexDir, name, sourceDir string, sources []string, states map[string]SourceState) error {
	if len(sources) == 0 {
		return nil
	}
	st, err := openFormat2Store(filepath.Join(indexDir, name, name))
	if err != nil {
		return fmt.Errorf("recording files without text: %w", err)
	}
	defer st.Close()
	rows := make([]store.FileRow, 0, len(sources))
	for _, src := range sources {
		if f := readFileRow(src, sourceDir, states); f.Hash != "" {
			rows = append(rows, f)
		}
	}
	return st.RecordEmptyFiles(ctx, rows)
}

// metaSkippedSources is the store's meta key that holds the SkippedSource
// records as JSON.
const metaSkippedSources = "skipped_sources"

// metaFallbackSources holds the files read without their document plugin, see
// LoadFallbackSources.
const metaFallbackSources = "fallback_sources"

// SkippedSource remembers a source file a sync left out because its content
// cannot be converted, so that later syncs do not convert it again for the
// same result.
type SkippedSource struct {
	Size    int64     `json:"size"`
	ModTime int64     `json:"mtime_ns"`
	Readers string    `json:"readers"` // what tried to read it: gleann, plugins, models
	At      time.Time `json:"at"`
	Reason  string    `json:"reason,omitempty"`
}

// LoadSkippedSources returns the skipped files of an index, keyed by source
// path. The record only saves work: an unreadable one is an empty one.
func LoadSkippedSources(ctx context.Context, indexDir, name string) map[string]SkippedSource {
	return loadSourceRecord(ctx, indexDir, name, metaSkippedSources)
}

// LoadFallbackSources returns the files that were read without their document
// plugin because it was not available, keyed by source path. Only At is set.
func LoadFallbackSources(ctx context.Context, indexDir, name string) map[string]SkippedSource {
	return loadSourceRecord(ctx, indexDir, name, metaFallbackSources)
}

// RecordTitleOnlySources starts that record for an index of an older version, which
// has none: it holds the documents whose only passage is the heading made from the
// name of the file, such as a scan read without the document plugin. With a record
// it does nothing.
func RecordTitleOnlySources(ctx context.Context, indexDir, name string, include func(source string) bool) error {
	st, err := openFormat2Store(filepath.Join(indexDir, name, name))
	if err != nil {
		return fmt.Errorf("looking for documents without text: %w", err)
	}
	defer st.Close()
	if v, err := st.Meta(ctx, metaFallbackSources); err != nil || v != "" {
		return err
	}
	sources, err := st.TitleOnlySources(ctx)
	if err != nil {
		return err
	}
	record := map[string]SkippedSource{}
	for _, src := range sources {
		if include(src) {
			record[src] = SkippedSource{}
		}
	}
	v, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("recording documents without text: %w", err)
	}
	return st.SetMeta(ctx, metaFallbackSources, string(v))
}

// SourcesReadAsText returns the mailboxes, calendars and contacts of an index that a
// version without a reader for them cut as plain text.
func SourcesReadAsText(ctx context.Context, indexDir, name string) ([]string, error) {
	st, err := openFormat2Store(filepath.Join(indexDir, name, name))
	if err != nil {
		return nil, fmt.Errorf("looking for documents read as text: %w", err)
	}
	defer st.Close()
	return st.SourcesWithoutReader(ctx, []string{".mbox", ".ics", ".vcf"})
}

// SaveFallbackSources replaces the record LoadFallbackSources returns.
func SaveFallbackSources(ctx context.Context, indexDir, name string, sources map[string]SkippedSource) error {
	return saveSourceRecord(ctx, indexDir, name, metaFallbackSources, sources)
}

func loadSourceRecord(ctx context.Context, indexDir, name, key string) map[string]SkippedSource {
	out := map[string]SkippedSource{}
	st, err := openFormat2Store(filepath.Join(indexDir, name, name))
	if err != nil {
		return out
	}
	defer st.Close()
	if v, err := st.Meta(ctx, key); err == nil && v != "" {
		if json.Unmarshal([]byte(v), &out) != nil || out == nil {
			return map[string]SkippedSource{}
		}
	}
	return out
}

// SaveSkippedSources replaces the record LoadSkippedSources returns.
func SaveSkippedSources(ctx context.Context, indexDir, name string, skipped map[string]SkippedSource) error {
	return saveSourceRecord(ctx, indexDir, name, metaSkippedSources, skipped)
}

func saveSourceRecord(ctx context.Context, indexDir, name, key string, skipped map[string]SkippedSource) error {
	v, err := json.Marshal(skipped)
	if err != nil {
		return fmt.Errorf("recording skipped files: %w", err)
	}
	st, err := openFormat2Store(filepath.Join(indexDir, name, name))
	if err != nil {
		return fmt.Errorf("recording skipped files: %w", err)
	}
	defer st.Close()
	if err := st.SetMeta(ctx, key, string(v)); err != nil {
		return fmt.Errorf("recording skipped files: %w", err)
	}
	return nil
}
