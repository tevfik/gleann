package indexing

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// TestPassagesHaveTheDatesOfTheirDocuments: what a reader knows about the date of a
// document reaches every passage as a field, not as text; a document without such a
// date has the one in its name, or the time its file was written. A sync keeps that.
func TestPassagesHaveTheDatesOfTheirDocuments(t *testing.T) {
	env, docs := newEnv(t), t.TempDir()
	sent := time.Date(2026, 9, 14, 7, 0, 0, 0, time.UTC)
	writeFile(t, filepath.Join(docs, "home.ics"), "BEGIN:VCALENDAR\nBEGIN:VEVENT\nDTSTART:20260914T143000\nSUMMARY:Dentist\nEND:VEVENT\n"+
		"BEGIN:VEVENT\nDTSTART;VALUE=DATE:20260801\nSUMMARY:Holiday\nEND:VEVENT\nEND:VCALENDAR\n")
	writeFile(t, filepath.Join(docs, "boiler.eml"), "From: Ali <ali@example.com>\nSubject: Boiler\nDate: "+sent.Format(time.RFC1123Z)+"\n\nI will come on Thursday.\n")
	writeFile(t, filepath.Join(docs, "Inbox.mbox"), "From a@example.com Mon Sep 14 10:00:00 2026\nSubject: First\nDate: "+sent.Format(time.RFC1123Z)+
		"\n\none\n\nFrom b@example.com Tue Sep 15 10:00:00 2026\nSubject: Second\nDate: "+sent.AddDate(0, 0, 1).Format(time.RFC1123Z)+"\n\ntwo\n")
	writeFile(t, filepath.Join(docs, "2023-05 electricity.md"), "# Bill\n\nThe amount is 120.\n")
	writeFile(t, filepath.Join(docs, "notes.md"), "# Notes\n\nWater the plants.\n")
	writeFile(t, filepath.Join(docs, "marked.md"), "# Minutes\n\n<!-- date: 2024-02-29 -->\nWe met.\n\n## Decisions\n\nNone.\n")
	written := time.Date(2022, 4, 5, 6, 7, 0, 0, time.Local)
	if err := os.Chtimes(filepath.Join(docs, "notes.md"), written, written); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var out bytes.Buffer
	if _, err := Build(ctx, BuildOptions{Options: env.options(&out), Name: "d", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	if meta, err := gleann.GetIndexMeta(env.cfg.IndexDir, "d"); err != nil || !meta.Dated {
		t.Errorf("the index is not marked as dated: %+v, %v", meta, err)
	}
	local := func(t time.Time) string { return t.Local().Format("2006-01-02T15:04") }
	check := func(when string) {
		t.Helper()
		for _, tc := range []struct{ source, in, date, from string }{
			{"home.ics", "Dentist", "2026-09-14T14:30", gleann.DateFromDocument},
			{"home.ics", "Holiday", "2026-08-01", gleann.DateFromDocument},
			{"boiler.eml", "Thursday", local(sent), gleann.DateFromDocument},
			{"Inbox.mbox", "First", local(sent), gleann.DateFromDocument},
			{"Inbox.mbox", "Second", local(sent.AddDate(0, 0, 1)), gleann.DateFromDocument},
			{"2023-05 electricity.md", "amount", "2023-05-01", gleann.DateFromName},
			{"notes.md", "plants", "2022-04-05T06:07", gleann.DateFromFile},
			{"marked.md", "We met", "2024-02-29", gleann.DateFromDocument},
			{"marked.md", "None", "2024-02-29", gleann.DateFromDocument},
		} {
			found := false
			for _, p := range passages(t, env, tc.source) {
				if strings.Contains(p.Text, "<!-- date") {
					t.Errorf("%s, %s: the mark is in the text of a passage:\n%s", when, tc.source, p.Text)
				}
				if !strings.Contains(p.Text, tc.in) {
					continue
				}
				found = true
				if p.Metadata[gleann.MetaDate] != tc.date || p.Metadata[gleann.MetaDateSource] != tc.from {
					t.Errorf("%s, %s (%s): dated %v (%v), want %s (%s)", when, tc.source, tc.in, p.Metadata[gleann.MetaDate], p.Metadata[gleann.MetaDateSource], tc.date, tc.from)
				}
			}
			if !found {
				t.Errorf("%s: no passage of %s with %q", when, tc.source, tc.in)
			}
		}
	}
	check("after the build")

	writeFile(t, filepath.Join(docs, "notes.md"), "# Notes\n\nWater the plants twice.\n")
	if err := os.Chtimes(filepath.Join(docs, "notes.md"), written, written); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(ctx, SyncOptions{Options: env.options(&out), Name: "d"}); err != nil {
		t.Fatal(err)
	}
	check("after a sync")
}
