package gleann

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/store"
)

func f2SectionRows(t *testing.T, basePath string) map[string][2]string {
	t.Helper()
	st, err := store.Open(basePath+".db", store.Options{})
	if err != nil {
		t.Fatalf("open format-2 store: %v", err)
	}
	defer st.Close()
	out := make(map[string][2]string)
	if err := st.ForEach(context.Background(), func(p store.Passage) error {
		out[p.Text] = [2]string{p.SectionID, p.SectionNodeID}
		return nil
	}); err != nil {
		t.Fatalf("read passages: %v", err)
	}
	return out
}

func TestFormat2_SectionFieldsSurviveBuildSyncAndCompact(t *testing.T) {
	dir := t.TempDir()
	b, _ := newFormat2Builder(t, dir, 8)
	ctx := context.Background()
	items := []Item{
		{Text: "native section", Metadata: map[string]any{
			"source": "a.md", "chunk_index": 0, "section_id": "s0", "section_title": "Intro",
		}},
		{Text: "canonical section", Metadata: map[string]any{
			"source": "a.md", "chunk_index": 1, "section_id": "doc:a.md:s1",
		}},
		{Text: "plugin section", Metadata: map[string]any{
			"source": "p.pdf", "chunk_index": 0, "section_id": "s1",
			"extractor": "plugin", "plugin": "docs",
		}},
	}
	if err := b.Build(ctx, "idx", items); err != nil {
		t.Fatalf("Build: %v", err)
	}
	base := filepath.Join(dir, "idx", "idx")
	got := f2SectionRows(t, base)
	want := map[string][2]string{
		"native section":    {"s0", "doc:a.md:s0"},
		"canonical section": {"doc:a.md:s1", "doc:a.md:s1"},
		"plugin section":    {"s1", "s1"},
	}
	for text, fields := range want {
		if got[text] != fields {
			t.Errorf("after build %q section fields = %v, want %v", text, got[text], fields)
		}
	}

	// Incremental update: a.md is rewritten with new section metadata while
	// the untouched plugin source keeps its fields.
	newA := []Item{{Text: "a changed", Metadata: map[string]any{
		"source": "a.md", "chunk_index": 0, "section_id": "s2.0",
	}}}
	if err := b.UpdateIndex(ctx, "idx", newA, nil); err != nil {
		t.Fatalf("UpdateIndex: %v", err)
	}
	got = f2SectionRows(t, base)
	if got["a changed"] != [2]string{"s2.0", "doc:a.md:s2.0"} {
		t.Errorf("changed source section fields = %v", got["a changed"])
	}
	if got["plugin section"] != [2]string{"s1", "s1"} {
		t.Errorf("untouched source section fields = %v, want preserved", got["plugin section"])
	}
	if _, ok := got["native section"]; ok {
		t.Error("replaced source row survived the sync")
	}

	// Slot reassignment: remove the vector slot of the plugin source, then
	// Compact rewrites that slotless source through assignSlotlessSourcesTx.
	st, err := store.Open(base+".db", store.Options{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE passages SET vec_slot = NULL WHERE source = 'p.pdf'`); err != nil {
		st.Close()
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Compact(ctx, "idx"); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	got = f2SectionRows(t, base)
	if got["a changed"] != [2]string{"s2.0", "doc:a.md:s2.0"} {
		t.Errorf("after compaction a.md fields = %v", got["a changed"])
	}
	if got["plugin section"] != [2]string{"s1", "s1"} {
		t.Errorf("slot reassignment lost section fields: %v", got["plugin section"])
	}
}

func TestStorePassagesAddDerivesSectionFields(t *testing.T) {
	base := filepath.Join(t.TempDir(), "idx", "idx")
	sp := testPassageStore(base)
	t.Cleanup(func() { sp.Close() })
	_, err := sp.Add([]Item{
		{Text: "native", Metadata: map[string]any{"source": "a.md", "section_id": "s0"}},
		{Text: "plugin", Metadata: map[string]any{
			"source": "p.pdf", "section_id": "s1", "extractor": "plugin", "plugin": "docs",
		}},
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	ps, err := sp.st.ListPassages(context.Background(), 10, 0)
	if err != nil {
		t.Fatalf("ListPassages: %v", err)
	}
	got := make(map[string][2]string)
	for _, p := range ps {
		got[p.Text] = [2]string{p.SectionID, p.SectionNodeID}
	}
	if got["native"] != [2]string{"s0", "doc:a.md:s0"} {
		t.Errorf("native section fields = %v", got["native"])
	}
	if got["plugin"] != [2]string{"s1", "s1"} {
		t.Errorf("plugin section fields = %v", got["plugin"])
	}
}
