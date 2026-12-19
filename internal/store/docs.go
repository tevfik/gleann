package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Bounds of ListDocumentSources pages.
const (
	// DefaultDocListLimit is the page size when a caller passes limit 0.
	DefaultDocListLimit = 50
	// MaxDocListLimit is the largest page size a caller may ask for.
	MaxDocListLimit = 200
)

// SourceFilter selects the files ListDocumentSources and CountFilesWithPassages
// look at. Both fields are optional; they combine with AND.
type SourceFilter struct {
	// Prefix keeps the files whose path starts with it (slash form). A LIKE
	// pattern is built from it with the wildcards escaped.
	Prefix string
	// Exts keeps the files with one of these extensions (lower case, with the
	// leading dot). Empty means every file.
	Exts []string
}

// SourceSummary describes one source of the index: its manifest row (when it
// has one) and an aggregate over its passages. The metadata keys are the ones
// the extractors write into passages.meta; a value that was never recorded is
// the zero value, so an index written by an older gleann reads as "unknown".
type SourceSummary struct {
	Source    string
	HasFile   bool  // a files (manifest) row exists
	Size      int64 // files.size
	MtimeNS   int64
	IndexedAt int64 // unix nanoseconds, 0 when unknown

	Passages int
	Chars    int // sum of passage text lengths in bytes

	Extractor     string // meta "extractor"
	MediaType     string // meta "media_type"
	DocFormat     string // meta "doc_format"
	DocTitle      string // meta "doc_title"
	Plugin        string // meta "plugin"
	PluginVersion string // meta "plugin_version"
	Pages         int    // meta "page_count", else the highest "page"
}

// SourcePassages returns the passages of one source in chunk order. An unknown
// source returns an empty slice.
func (s *Store) SourcePassages(ctx context.Context, source string) ([]Passage, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT `+s.passageCols()+` FROM passages WHERE source = ? ORDER BY chunk_no, id`, source)
	if err != nil {
		return nil, fmt.Errorf("reading passages of %q: %w", source, err)
	}
	defer rows.Close()
	var out []Passage
	for rows.Next() {
		p, err := s.scanPassage(rows)
		if err != nil {
			return nil, fmt.Errorf("reading passages of %q: %w", source, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading passages of %q: %w", source, err)
	}
	return out, nil
}

// SourceChunkRange returns the passages of one source whose chunk_no lies in
// [minChunk, maxChunk], inclusive, in ascending chunk order. It uses the
// passages_source(source, chunk_no) index directly.
func (s *Store) SourceChunkRange(ctx context.Context, source string, minChunk, maxChunk int) ([]Passage, error) {
	if source == "" || maxChunk < minChunk {
		return nil, nil
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT `+s.passageCols()+` FROM passages WHERE source = ? AND chunk_no BETWEEN ? AND ? ORDER BY chunk_no, id`,
		source, minChunk, maxChunk)
	if err != nil {
		return nil, fmt.Errorf("reading chunk range [%d,%d] of %q: %w", minChunk, maxChunk, source, err)
	}
	defer rows.Close()
	var out []Passage
	for rows.Next() {
		p, err := s.scanPassage(rows)
		if err != nil {
			return nil, fmt.Errorf("reading chunk range [%d,%d] of %q: %w", minChunk, maxChunk, source, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading chunk range [%d,%d] of %q: %w", minChunk, maxChunk, source, err)
	}
	return out, nil
}

// escapeLike escapes the LIKE wildcards of s for use with ESCAPE '\'.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// filesWhere renders the WHERE clause (with a leading space) and arguments of f
// over the files table. A source filter on a file name is a LIKE on the lower
// cased path, so the listing never reads the passages table.
func filesWhere(f SourceFilter) (string, []any) {
	var conds []string
	var args []any
	if f.Prefix != "" {
		conds = append(conds, `path LIKE ? ESCAPE '\'`)
		args = append(args, escapeLike(f.Prefix)+"%")
	}
	if len(f.Exts) > 0 {
		var or []string
		for _, e := range f.Exts {
			or = append(or, `lower(path) LIKE ? ESCAPE '\'`)
			args = append(args, "%"+escapeLike(strings.ToLower(e)))
		}
		conds = append(conds, "("+strings.Join(or, " OR ")+")")
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListDocumentSources pages the files of the index in path order, filtered by
// f, and aggregates the passages of the files of the page only (the
// passages_source index serves each lookup). total is the number of files
// matching f. limit 0 means DefaultDocListLimit; a negative value or a limit
// above MaxDocListLimit is an error.
func (s *Store) ListDocumentSources(ctx context.Context, f SourceFilter, limit, offset int) (out []SourceSummary, total int, err error) {
	if offset < 0 || limit < 0 {
		return nil, 0, fmt.Errorf("listing documents: limit and offset must not be negative")
	}
	if limit == 0 {
		limit = DefaultDocListLimit
	}
	if limit > MaxDocListLimit {
		return nil, 0, fmt.Errorf("listing documents: limit %d exceeds the maximum of %d", limit, MaxDocListLimit)
	}
	where, args := filesWhere(f)
	if err := s.reader.QueryRowContext(ctx, `SELECT count(*) FROM files`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting documents: %w", err)
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT path, size, mtime_ns, indexed_at FROM files`+where+` ORDER BY path LIMIT ? OFFSET ?`,
		append(append([]any{}, args...), limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("listing documents: %w", err)
	}
	for rows.Next() {
		var d SourceSummary
		if err := rows.Scan(&d.Source, &d.Size, &d.MtimeNS, &d.IndexedAt); err != nil {
			rows.Close()
			return nil, 0, fmt.Errorf("listing documents: %w", err)
		}
		d.HasFile = true
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, fmt.Errorf("listing documents: %w", err)
	}
	rows.Close()
	for i := range out {
		if err := s.aggregateSource(ctx, &out[i]); err != nil {
			return nil, 0, err
		}
	}
	return out, total, nil
}

// SourceSummaryOf returns the summary of one source. found is false when the
// source has neither a files row nor passages.
func (s *Store) SourceSummaryOf(ctx context.Context, source string) (d SourceSummary, found bool, err error) {
	d.Source = source
	err = s.reader.QueryRowContext(ctx,
		`SELECT size, mtime_ns, indexed_at FROM files WHERE path = ?`, source).Scan(&d.Size, &d.MtimeNS, &d.IndexedAt)
	switch {
	case err == nil:
		d.HasFile = true
	case err == sql.ErrNoRows:
	default:
		return d, false, fmt.Errorf("reading files row of %q: %w", source, err)
	}
	if err := s.aggregateSource(ctx, &d); err != nil {
		return d, false, err
	}
	return d, d.HasFile || d.Passages > 0, nil
}

// aggregateSource fills the passage-derived fields of d. json_valid guards
// damaged metadata rows; MAX ignores NULLs, so a key written by some passages
// only still shows.
func (s *Store) aggregateSource(ctx context.Context, d *SourceSummary) error {
	const q = `SELECT count(*), COALESCE(sum(length(text)), 0),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.extractor') END), '') AS TEXT),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.media_type') END), '') AS TEXT),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.doc_format') END), '') AS TEXT),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.doc_title') END), '') AS TEXT),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.plugin') END), '') AS TEXT),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.plugin_version') END), '') AS TEXT),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.page_count') END), 0) AS INTEGER),
  CAST(COALESCE(max(CASE WHEN json_valid(meta) THEN json_extract(meta, '$.page') END), 0) AS INTEGER)
FROM passages WHERE source = ?`
	var pageCount, page int
	if err := s.reader.QueryRowContext(ctx, q, d.Source).Scan(&d.Passages, &d.Chars, &d.Extractor,
		&d.MediaType, &d.DocFormat, &d.DocTitle, &d.Plugin, &d.PluginVersion, &pageCount, &page); err != nil {
		return fmt.Errorf("summarising %q: %w", d.Source, err)
	}
	d.Pages = pageCount
	if d.Pages == 0 {
		d.Pages = page
	}
	return nil
}

// FilesWithPassages returns the paths of the files that own at least one
// passage and for which keep reports true, in path order. It scans the paths
// of the files table once, applies keep in Go (no per-row SQL string matching),
// and probes the passages_source index for the kept paths only; no passage
// text or metadata is touched. ctx ends the scan early.
func (s *Store) FilesWithPassages(ctx context.Context, keep func(path string) bool) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT path FROM files ORDER BY path`)
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	var cands []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, fmt.Errorf("listing files: %w", err)
		}
		if keep(p) {
			cands = append(cands, p)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("listing files: %w", err)
	}
	var out []string
	for _, p := range cands {
		var one int
		err := s.reader.QueryRowContext(ctx, `SELECT 1 FROM passages WHERE source = ? LIMIT 1`, p).Scan(&one)
		switch {
		case err == nil:
			out = append(out, p)
		case err == sql.ErrNoRows:
		default:
			return nil, fmt.Errorf("probing passages of %q: %w", p, err)
		}
	}
	return out, nil
}
