package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestDeriveSectionFields(t *testing.T) {
	cases := []struct {
		name       string
		source     string
		meta       map[string]any
		wantID     string
		wantNodeID string
	}{
		{
			name:       "native short id",
			source:     "docs/guide.md",
			meta:       map[string]any{"section_id": "s0.1"},
			wantID:     "s0.1",
			wantNodeID: "doc:docs/guide.md:s0.1",
		},
		{
			name:       "already canonical",
			source:     "docs/guide.md",
			meta:       map[string]any{"section_id": "doc:docs/guide.md:s1"},
			wantID:     "doc:docs/guide.md:s1",
			wantNodeID: "doc:docs/guide.md:s1",
		},
		{
			name:       "plugin extractor keeps raw id",
			source:     "docs/report.pdf",
			meta:       map[string]any{"section_id": "s1.0", "extractor": "plugin"},
			wantID:     "s1.0",
			wantNodeID: "s1.0",
		},
		{
			name:       "plugin key keeps raw id",
			source:     "docs/report.pdf",
			meta:       map[string]any{"section_id": "s2", "plugin": ""},
			wantID:     "s2",
			wantNodeID: "s2",
		},
		{
			name:       "explicit node id wins",
			source:     "docs/guide.md",
			meta:       map[string]any{"section_id": "s0", "section_node_id": "custom-heading"},
			wantID:     "s0",
			wantNodeID: "custom-heading",
		},
		{
			name:       "no source keeps id",
			source:     "",
			meta:       map[string]any{"section_id": "s0"},
			wantID:     "s0",
			wantNodeID: "s0",
		},
		{
			name:   "no section",
			source: "docs/guide.md",
			meta:   map[string]any{"section_title": "Only title"},
		},
		{
			name:   "non-string section id",
			source: "docs/guide.md",
			meta:   map[string]any{"section_id": 7},
		},
		{
			name:   "nil metadata",
			source: "docs/guide.md",
			meta:   nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, nodeID := DeriveSectionFields(tc.source, tc.meta)
			if id != tc.wantID || nodeID != tc.wantNodeID {
				t.Fatalf("DeriveSectionFields = (%q, %q), want (%q, %q)",
					id, nodeID, tc.wantID, tc.wantNodeID)
			}
		})
	}
}

func TestPassagesSectionColumnsWriteAndFallback(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, err := s.ApplySource(ctx, SourceDelta{
		Source: "docs/guide.md",
		File:   FileRow{Hash: "h"},
		Passages: []NewPassage{
			{
				Text:          "explicit",
				Meta:          `{"section_id":"s0","section_title":"Intro"}`,
				SectionID:     "s0",
				SectionNodeID: "doc:docs/guide.md:s0",
			},
			{
				Text: "legacy meta only",
				Meta: `{"section_id":"s1","section_title":"Details"}`,
			},
		},
	})
	if err != nil {
		t.Fatalf("ApplySource: %v", err)
	}

	got, err := s.SourcePassages(ctx, "docs/guide.md")
	if err != nil {
		t.Fatalf("SourcePassages: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("SourcePassages = %d rows, want 2", len(got))
	}
	if got[0].SectionID != "s0" || got[0].SectionNodeID != "doc:docs/guide.md:s0" {
		t.Fatalf("explicit columns = (%q, %q)", got[0].SectionID, got[0].SectionNodeID)
	}
	if got[1].SectionID != "" || got[1].SectionNodeID != "" {
		t.Fatalf("meta-only row columns = (%q, %q), want NULL/empty", got[1].SectionID, got[1].SectionNodeID)
	}
	if got[1].EffectiveSectionID() != "s1" || got[1].EffectiveSectionNodeID() != "doc:docs/guide.md:s1" {
		t.Fatalf("fallback = (%q, %q), want (s1, doc:docs/guide.md:s1)",
			got[1].EffectiveSectionID(), got[1].EffectiveSectionNodeID())
	}
	// The fallback works through ListPassages and Get as well.
	listed, err := s.ListPassages(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListPassages: %v", err)
	}
	if len(listed) != 2 || listed[1].EffectiveSectionNodeID() != "doc:docs/guide.md:s1" {
		t.Fatalf("ListPassages = %+v", listed)
	}
	one, err := s.Get(ctx, listed[1].ID)
	if err != nil || one.EffectiveSectionID() != "s1" {
		t.Fatalf("Get fallback = %+v, %v", one, err)
	}
	var nulls int
	if err := s.reader.QueryRowContext(ctx,
		`SELECT count(*) FROM passages WHERE section_id IS NULL AND section_node_id IS NULL`).Scan(&nulls); err != nil {
		t.Fatal(err)
	}
	if nulls != 1 {
		t.Fatalf("empty section fields stored as NULL count = %d, want 1", nulls)
	}
}

func TestReplaceAllDerivesSectionFields(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	err := s.ReplaceAll(ctx, func(add func(SourcedPassage) error) error {
		return add(SourcedPassage{
			Source:     "docs/notes.md",
			NewPassage: NewPassage{Text: "text", Meta: `{"section_id":"s0"}`},
		})
	}, nil)
	if err != nil {
		t.Fatalf("ReplaceAll: %v", err)
	}
	ps, err := s.SourcePassages(ctx, "docs/notes.md")
	if err != nil || len(ps) != 1 {
		t.Fatalf("SourcePassages = %+v, %v", ps, err)
	}
	if ps[0].SectionID != "s0" || ps[0].SectionNodeID != "doc:docs/notes.md:s0" {
		t.Fatalf("ReplaceAll section fields = (%q, %q)", ps[0].SectionID, ps[0].SectionNodeID)
	}
}

// mockOldPassagesDB creates a pre-RFC-011 format-2 database whose passages
// table has no section columns and inserts rows covering the metadata shapes
// the backfill must derive from.
func mockOldPassagesDB(t *testing.T, path string) {
	t.Helper()
	mockOldGraphDB(t, path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	type row struct {
		pid, source, meta string
	}
	rows := []row{
		{"p-native", "docs/a.md", `{"section_id":"s0"}`},
		{"p-canonical", "docs/a.md", `{"section_id":"doc:docs/a.md:s1"}`},
		{"p-plugin-extractor", "docs/a.pdf", `{"section_id":"s1","extractor":"plugin"}`},
		{"p-plugin-key", "docs/b.pdf", `{"section_id":"s2","plugin":"docs"}`},
		{"p-explicit", "docs/c.md", `{"section_id":"s3","section_node_id":"custom-heading"}`},
		{"p-no-source", "", `{"section_id":"s0"}`},
		{"p-invalid", "docs/d.md", `{bad`},
		{"p-nonstring", "docs/d.md", `{"section_id":7}`},
		{"p-empty", "docs/d.md", `{"section_id":""}`},
		{"p-none", "docs/d.md", `{}`},
	}
	for i, r := range rows {
		if _, err := db.Exec(`INSERT INTO passages (id, pid, source, chunk_no, vec_slot, kind, text, meta)
VALUES (?, ?, ?, ?, NULL, 'prose', ?, ?)`, i+1, r.pid, r.source, 0, "text "+r.pid, r.meta); err != nil {
			t.Fatalf("inserting old passage %s: %v", r.pid, err)
		}
	}
}

func passagesSectionColumns(t *testing.T, s *Store) map[string][2]string {
	t.Helper()
	rows, err := s.reader.Query(`SELECT pid, COALESCE(section_id, ''), COALESCE(section_node_id, '') FROM passages`)
	if err != nil {
		t.Fatalf("reading section columns: %v", err)
	}
	defer rows.Close()
	out := make(map[string][2]string)
	for rows.Next() {
		var pid, sid, snid string
		if err := rows.Scan(&pid, &sid, &snid); err != nil {
			t.Fatalf("scanning section columns: %v", err)
		}
		out[pid] = [2]string{sid, snid}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reading section columns: %v", err)
	}
	return out
}

func TestMigratePassagesSectionBackfillAndSources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idx", "idx.db")
	mockOldPassagesDB(t, path)

	s, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open old passages db: %v", err)
	}
	ctx := context.Background()
	want := map[string][2]string{
		"p-native":           {"s0", "doc:docs/a.md:s0"},
		"p-canonical":        {"doc:docs/a.md:s1", "doc:docs/a.md:s1"},
		"p-plugin-extractor": {"s1", "s1"},
		"p-plugin-key":       {"s2", "s2"},
		"p-explicit":         {"s3", "custom-heading"},
		"p-no-source":        {"s0", "s0"},
		"p-invalid":          {"", ""},
		"p-nonstring":        {"", ""},
		"p-empty":            {"", ""},
		"p-none":             {"", ""},
	}
	got := passagesSectionColumns(t, s)
	if len(got) != len(want) {
		t.Fatalf("rows = %d, want %d: %v", len(got), len(want), got)
	}
	for pid, w := range want {
		if got[pid] != w {
			t.Errorf("%s section columns = %v, want %v", pid, got[pid], w)
		}
	}
	var n int
	if err := s.reader.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'passages_section'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("passages_section index count = %d, %v; want 1", n, err)
	}
	if v, err := s.Meta(ctx, "migration:passages_section"); err != nil || v != "1" {
		t.Fatalf("migration:passages_section = %q, %v; want 1", v, err)
	}
	// Readers use the columns after migration.
	ps, err := s.SourcePassages(ctx, "docs/a.md")
	if err != nil || len(ps) != 2 {
		t.Fatalf("SourcePassages = %+v, %v", ps, err)
	}
	for _, p := range ps {
		if p.SectionID == "" || p.SectionNodeID == "" {
			t.Errorf("migrated passage %s has empty columns: %+v", p.PID, p)
		}
	}

	// A re-run after a lost marker is idempotent: existing non-NULL values are
	// preserved and only NULL rows are derived again.
	if _, err := s.writer.ExecContext(ctx, `UPDATE passages SET section_node_id = 'keep-me' WHERE pid = 'p-native'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer.ExecContext(ctx, `UPDATE passages SET section_id = NULL, section_node_id = NULL WHERE pid = 'p-plugin-extractor'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writer.ExecContext(ctx, `DELETE FROM meta WHERE key = 'migration:passages_section'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	got = passagesSectionColumns(t, s2)
	if got["p-native"][1] != "keep-me" {
		t.Errorf("existing section_node_id overwritten: %v", got["p-native"])
	}
	if got["p-plugin-extractor"] != want["p-plugin-extractor"] {
		t.Errorf("NULL row not backfilled on re-run: %v, want %v", got["p-plugin-extractor"], want["p-plugin-extractor"])
	}
}

func TestOpenReadOnlyOldPassagesFallsBackToMeta(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idx", "idx.db")
	mockOldPassagesDB(t, path)

	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	ctx := context.Background()
	ps, err := ro.SourcePassages(ctx, "docs/a.md")
	if err != nil {
		ro.Close()
		t.Fatalf("SourcePassages on old read-only store: %v", err)
	}
	if len(ps) != 2 {
		ro.Close()
		t.Fatalf("SourcePassages = %d rows, want 2", len(ps))
	}
	if ps[0].SectionID != "" || ps[0].EffectiveSectionID() != "s0" ||
		ps[0].EffectiveSectionNodeID() != "doc:docs/a.md:s0" {
		ro.Close()
		t.Fatalf("read-only fallback = %+v (effective %q, %q)",
			ps[0], ps[0].EffectiveSectionID(), ps[0].EffectiveSectionNodeID())
	}
	var hasColumn int
	if err := ro.ReaderDB().QueryRowContext(ctx,
		`SELECT count(*) FROM pragma_table_info('passages') WHERE name = 'section_id'`).Scan(&hasColumn); err != nil {
		ro.Close()
		t.Fatal(err)
	}
	if hasColumn != 0 {
		ro.Close()
		t.Fatal("OpenReadOnly migrated the old schema")
	}
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}

	// A normal Open then migrates the rows.
	s, err := Open(path, Options{})
	if err != nil {
		t.Fatalf("Open after read-only: %v", err)
	}
	defer s.Close()
	got := passagesSectionColumns(t, s)
	if got["p-native"] != [2]string{"s0", "doc:docs/a.md:s0"} {
		t.Fatalf("after normal Open = %v", got["p-native"])
	}
}
