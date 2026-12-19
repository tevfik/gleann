package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSourceChunkRange(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	_, err = st.ApplySource(ctx, SourceDelta{
		Source: "doc.pdf",
		Passages: []NewPassage{
			{Text: "c0", SectionID: "s1"},
			{Text: "c1", SectionID: "s1"},
			{Text: "c2", SectionID: "s1"},
			{Text: "c3", SectionID: "s2"},
			{Text: "c4", SectionID: "s2"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := st.SourceChunkRange(ctx, "doc.pdf", 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	if got[0].ChunkNo != 1 || got[1].ChunkNo != 2 || got[2].ChunkNo != 3 {
		t.Fatalf("chunks = [%d, %d, %d], want [1, 2, 3]", got[0].ChunkNo, got[1].ChunkNo, got[2].ChunkNo)
	}

	empty, err := st.SourceChunkRange(ctx, "doc.pdf", 3, 1)
	if err != nil || len(empty) != 0 {
		t.Fatalf("inverted range = (%v, %v), want empty nil", empty, err)
	}
}
