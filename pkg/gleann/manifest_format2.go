package gleann

import (
	"context"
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
		if f := fileRowFor(src, sourceDir); f.Hash != "" {
			rows = append(rows, f)
		}
	}
	return st.RecordEmptyFiles(ctx, rows)
}
