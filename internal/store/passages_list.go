package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
)

// Page bounds of the read-only listing queries (ListPassages, ListSections).
// ListPassages serves the REST passage/section listing (RFC 004 G8) and
// `?limit=N` must never read the whole passages table: a page is one
// `ORDER BY id LIMIT ? OFFSET ?` over the integer primary key.
const (
	// DefaultListLimit is the page size when a caller passes limit 0.
	DefaultListLimit = 100
	// MaxListLimit is the largest page size a caller may ask for.
	MaxListLimit = 1000
)

// normalizePage validates a (limit, offset) page: a negative value is an
// error (never a silent clamp), limit 0 means DefaultListLimit and limit above
// MaxListLimit is refused so one request cannot stream the whole index.
func normalizePage(limit, offset int) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("offset must not be negative, got %d", offset)
	}
	if limit < 0 {
		return 0, fmt.Errorf("limit must not be negative, got %d", limit)
	}
	if limit == 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		return 0, fmt.Errorf("limit %d exceeds the maximum of %d", limit, MaxListLimit)
	}
	return limit, nil
}

// listPassagesQuery reads one page in internal id order. The id column is the
// table's integer primary key, so SQLite walks the table in id order and stops
// after LIMIT rows; it never sorts (no temporary b-tree) and never touches the
// vector files.
func (s *Store) listPassagesQuery() string {
	return `SELECT ` + s.passageCols() + ` FROM passages ORDER BY id LIMIT ? OFFSET ?`
}

// ListPassages returns up to limit passages in ascending internal id order,
// starting at offset. It reads the passages table only — no vector file, no
// lexical table, no document graph — so a metadata listing is cheap and works
// while a sync is writing (WAL: readers do not block the writer).
//
// limit 0 means DefaultListLimit; a negative limit/offset or a limit above
// MaxListLimit is an error. An empty store returns an empty slice, not an
// error.
func (s *Store) ListPassages(ctx context.Context, limit, offset int) ([]Passage, error) {
	limit, err := normalizePage(limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing passages: %w", err)
	}
	rows, err := s.reader.QueryContext(ctx, s.listPassagesQuery(), limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing passages: %w", err)
	}
	defer rows.Close()
	out := make([]Passage, 0, limit)
	for rows.Next() {
		p, err := s.scanPassage(rows)
		if err != nil {
			return nil, fmt.Errorf("listing passages: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing passages: %w", err)
	}
	return out, nil
}

// Section is one heading-delimited group of passages, aggregated from the
// section metadata chunkers store in passages.meta (RFC 004 G8). See
// ListSections for how the group key and the fallbacks are defined.
type Section struct {
	// Source is the document the section belongs to (passages.source).
	Source string
	// SectionID is the chunker's section ID (e.g. "s0.1"); empty when the
	// chunker wrote only a heading/title.
	SectionID string
	// Title is section_title, falling back to the "heading" key of the
	// document extractors and then to "title".
	Title string
	// Path is the heading breadcrumb ("Introduction > Details") when known.
	Path string
	// Summary is the section summary when the chunker wrote one.
	Summary string
	// Level is the heading level the chunker stored (heading_level, 1 for
	// "#"); 0 when unknown (older passages, non-Markdown sources).
	Level int
	// PassageCount is how many passages this section contributed.
	PassageCount int
	// FirstChunk and LastChunk bound the section's chunk_no range within its
	// source, so a caller can tell where the section sits in the document.
	FirstChunk int
	LastChunk  int
	// FirstPassage and LastPassage bound the internal passage IDs, so a
	// listing page can be extended with ListPassages.
	FirstPassage PassageID
	LastPassage  PassageID
}

// sectionsQuery groups the stored passages by their heading metadata. The
// group key is (source, section_id, title, path) so two sections that share a
// title but have distinct IDs stay apart, while the chunks of one section
// (identical metadata, as modules/chunking writes them) collapse into one row.
//
// title falls back from section_title to "heading" (internal/indexing and
// pkg/gleann document extractors) and then to "title". A passage with none of
// section_id, section_title, heading or title belongs to no section and is
// excluded: the grouping never returns a bogus group with an empty heading for
// every section-less document. json_valid guards damaged metadata rows (the
// repair tooling also reads those) instead of failing the whole listing.
//
// The scalar subquery extracts each metadata key once per row (json_extract
// parses the JSON, so repeating it in WHERE and SELECT would double the cost);
// the outer query then filters, groups and orders. The summary is picked
// deterministically with MIN over the non-empty values (MIN ignores NULLs)
// rather than as a bare column. ORDER BY source, first id keeps paging stable;
// both are aggregates computed by the GROUP BY.
const sectionsQuery = `
SELECT
  source,
  section_id,
  title,
  path,
  CAST(COALESCE(MIN(NULLIF(summary, '')), '') AS TEXT) AS summary,
  max(level) AS level,
  count(*) AS passage_count,
  min(chunk_no) AS first_chunk,
  max(chunk_no) AS last_chunk,
  min(id) AS first_passage,
  max(id) AS last_passage
FROM (
  SELECT
    id,
    source,
    chunk_no,
    CAST(COALESCE(json_extract(meta, '$.section_id'), '') AS TEXT) AS section_id,
    CAST(COALESCE(json_extract(meta, '$.section_title'),
                  json_extract(meta, '$.heading'),
                  json_extract(meta, '$.title'), '') AS TEXT) AS title,
    CAST(COALESCE(json_extract(meta, '$.section_path'), '') AS TEXT) AS path,
    CAST(COALESCE(json_extract(meta, '$.section_summary'), '') AS TEXT) AS summary,
    CAST(COALESCE(json_extract(meta, '$.heading_level'), 0) AS INTEGER) AS level
  FROM passages
  WHERE json_valid(meta)
) AS section_rows
WHERE section_id <> '' OR title <> ''
GROUP BY source, section_id, title, path
ORDER BY source, first_passage
LIMIT ? OFFSET ?`

// ListSections returns up to limit sections in (source, first passage id)
// order, starting at offset. The grouping runs in SQLite over the meta column
// only (no passage text and no vector access), so a listing does not load the
// index.
//
// Passages without any section metadata are not sections and are left out; an
// empty store therefore returns an empty slice. limit 0 means
// DefaultListLimit, and the same bounds as ListPassages apply.
func (s *Store) ListSections(ctx context.Context, limit, offset int) ([]Section, error) {
	limit, err := normalizePage(limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing sections: %w", err)
	}
	rows, err := s.reader.QueryContext(ctx, sectionsQuery, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing sections: %w", err)
	}
	defer rows.Close()
	out := make([]Section, 0, limit)
	for rows.Next() {
		var sec Section
		if err := rows.Scan(&sec.Source, &sec.SectionID, &sec.Title, &sec.Path, &sec.Summary, &sec.Level,
			&sec.PassageCount, &sec.FirstChunk, &sec.LastChunk, &sec.FirstPassage, &sec.LastPassage); err != nil {
			return nil, fmt.Errorf("listing sections: %w", err)
		}
		out = append(out, sec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing sections: %w", err)
	}
	return out, nil
}

// SourcesWithoutReader returns the sources with one of the extensions (".ics") whose
// passages were cut from the file as it is: no reader is named in their metadata.
func (s *Store) SourcesWithoutReader(ctx context.Context, exts []string) ([]string, error) {
	var where []string
	var args []any
	for _, ext := range exts {
		where, args = append(where, `source LIKE ?`), append(args, "%"+ext)
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT source FROM passages
		WHERE (`+strings.Join(where, " OR ")+`) AND json_extract(meta, '$.extractor') IS NULL ORDER BY source`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing documents read as text: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			return nil, fmt.Errorf("listing documents read as text: %w", err)
		}
		out = append(out, source)
	}
	return out, rows.Err()
}

// PassagesByDate returns the passages that have a date under key in their metadata,
// the newest first, or the oldest. Dates of one form (2026-12-15, 2026-12-15T10:00)
// are ordered like their text.
func (s *Store) PassagesByDate(ctx context.Context, key string, oldest bool, limit, offset int) ([]int64, error) {
	order := "DESC"
	if oldest {
		order = "ASC"
	}
	const date = `CASE WHEN json_valid(meta) THEN json_extract(meta, ?) END`
	path := `$."` + key + `"`
	return s.passageIDs(ctx, `SELECT id FROM (SELECT id, `+date+` AS date FROM passages)
		WHERE typeof(date) = 'text' ORDER BY date `+order+`, id LIMIT ? OFFSET ?`, path, limit, offset)
}

func (s *Store) passageIDs(ctx context.Context, query string, args ...any) ([]int64, error) {
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing passages by date: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("listing passages by date: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PassagesWithMetaKey returns up to limit passages that have text under key in their
// metadata.
func (s *Store) PassagesWithMetaKey(ctx context.Context, key string, limit int) ([]int64, error) {
	return s.passageIDs(ctx, `SELECT id FROM passages WHERE json_valid(meta) AND json_type(meta, ?) = 'text' ORDER BY id LIMIT ?`, `$."`+key+`"`, limit)
}

// HasMetaKey reports whether a passage has key in its metadata.
func (s *Store) HasMetaKey(ctx context.Context, key string) (bool, error) {
	var one int
	err := s.reader.QueryRowContext(ctx, `SELECT 1 FROM passages WHERE json_valid(meta) AND json_type(meta, ?) IS NOT NULL LIMIT 1`, `$."`+key+`"`).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// TitleOnlySources returns the sources whose only passage is "# " and the name of
// the file.
func (s *Store) TitleOnlySources(ctx context.Context) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT source, text FROM passages p
		WHERE length(text) <= length(source) + 2 AND text LIKE '# %'
		AND NOT EXISTS (SELECT 1 FROM passages q WHERE q.source = p.source AND q.id <> p.id)`)
	if err != nil {
		return nil, fmt.Errorf("listing documents without text: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var source, text string
		if err := rows.Scan(&source, &text); err != nil {
			return nil, fmt.Errorf("listing documents without text: %w", err)
		}
		if text == "# "+path.Base(source) {
			out = append(out, source)
		}
	}
	return out, rows.Err()
}
