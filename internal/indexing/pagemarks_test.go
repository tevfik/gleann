package indexing

import (
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestApplyPageMarksSingleMultiAndCarryOver(t *testing.T) {
	items := []gleann.Item{
		{Text: "--- Page 1 ---\n"},
		{Text: "--- Page 2 ---\n\nRevenue grew 15% year over year.\n\n--- Page 3 ---\n\nOperating margin rose."},
		{Text: "Continued discussion on the same page."},
		{Text: "No marker on page four yet.\n--- Page 4 ---\nFourth page text.", Metadata: map[string]any{"source": "r.pdf"}},
		{Text: "Explicit page kept.\n--- Page 9 ---\nMore text.", Metadata: map[string]any{"page": 7, "end_page": 8}},
	}

	got := applyPageMarks(items)
	if len(got) != 4 {
		t.Fatalf("got %d items, want 4 (marker-only item dropped): %+v", len(got), got)
	}

	// Item 0: spanned pages 2..3, marker lines stripped.
	if got[0].Text != "Revenue grew 15% year over year.\n\nOperating margin rose." {
		t.Errorf("got[0].Text = %q", got[0].Text)
	}
	if got[0].Metadata["page"] != 2 || got[0].Metadata["end_page"] != 3 {
		t.Errorf("got[0] page/end_page = %v/%v, want 2/3", got[0].Metadata["page"], got[0].Metadata["end_page"])
	}

	// Item 1: carries over page 3 from previous item.
	if got[1].Metadata["page"] != 3 {
		t.Errorf("got[1] page = %v, want 3", got[1].Metadata["page"])
	}
	if _, hasEnd := got[1].Metadata["end_page"]; hasEnd {
		t.Errorf("got[1] should not set end_page, got %v", got[1].Metadata["end_page"])
	}

	// Item 2: starts on carried-over page 3, transitions to page 4.
	if got[2].Text != "No marker on page four yet.\nFourth page text." {
		t.Errorf("got[2].Text = %q", got[2].Text)
	}
	if got[2].Metadata["page"] != 3 || got[2].Metadata["end_page"] != 4 {
		t.Errorf("got[2] page/end_page = %v/%v, want 3/4", got[2].Metadata["page"], got[2].Metadata["end_page"])
	}

	// Item 3: existing metadata.page/end_page preserved.
	if got[3].Metadata["page"] != 7 || got[3].Metadata["end_page"] != 8 {
		t.Errorf("got[3] page/end_page = %v/%v, want preserved 7/8", got[3].Metadata["page"], got[3].Metadata["end_page"])
	}
}

func TestApplyPageMarksNoMarkersUnchanged(t *testing.T) {
	items := []gleann.Item{
		{Text: "Plain chunk without markers.", Metadata: map[string]any{"source": "a.pdf"}},
	}
	got := applyPageMarks(items)
	if len(got) != 1 || got[0].Text != "Plain chunk without markers." {
		t.Fatalf("unexpected change: %+v", got)
	}
	if _, ok := got[0].Metadata["page"]; ok {
		t.Errorf("page should not be set without markers: %+v", got[0].Metadata)
	}
}

func TestLooksBinaryPDFMagic(t *testing.T) {
	if !looksBinary([]byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")) {
		t.Fatal("expected %PDF- header without NUL bytes to be detected as binary")
	}
	if looksBinary([]byte("plain text file\n")) {
		t.Fatal("plain text must not be detected as binary")
	}
}
