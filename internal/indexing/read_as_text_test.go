package indexing

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// TestSyncReadsOldTextAgain: an index of an older version holds a calendar as the
// text of its file. The next sync reads it, and only once.
func TestSyncReadsOldTextAgain(t *testing.T) {
	env, docs := newEnv(t), t.TempDir()
	const event = "BEGIN:VCALENDAR\nBEGIN:VEVENT\nDTSTART:20260914T143000\nSUMMARY:Dentist\nEND:VEVENT\nEND:VCALENDAR\n"
	writeFile(t, filepath.Join(docs, "home.ics"), event)
	writeFile(t, filepath.Join(docs, "genes.vcf"), "##fileformat=VCFv4.2\n#CHROM POS ID\n")
	ctx := context.Background()
	var out bytes.Buffer
	if _, err := Build(ctx, BuildOptions{Options: env.options(&out), Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	sync := func() string {
		t.Helper()
		out.Reset()
		if _, err := Sync(ctx, SyncOptions{Options: env.options(&out), Name: "d"}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if s := sync(); !strings.Contains(s, "up to date") {
		t.Errorf("a new index:\n%s", s)
	}

	db, err := sql.Open("sqlite", filepath.Join(env.cfg.IndexDir, "d", "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE passages SET text = ?, meta = json_remove(meta, '$.extractor') WHERE source = 'home.ics'`, event)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	sync()
	if ps := passages(t, env, "home.ics"); len(ps) != 1 || !strings.Contains(ps[0].Text, "- Date: 2026-09-14 14:30") {
		t.Errorf("after a sync: %+v\n%s", ps, out.String())
	}
	if s := sync(); !strings.Contains(s, "up to date") {
		t.Errorf("a second sync:\n%s", s)
	}
}
