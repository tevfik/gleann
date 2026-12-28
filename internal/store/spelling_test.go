package store

import (
	"context"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

func TestNearestWord(t *testing.T) {
	s, ctx := openTestStore(t), context.Background()
	applyTexts(t, s, "a.txt", []string{"invoice invoices summary", "invoice storm story", "özgeçmiş storm"})
	for typed, want := range map[string]string{
		"invocie":  "invoice", // swapped
		"invoce":   "invoice", // missing
		"invoicee": "invoice", // one more; "invoices" is as near, but rarer
		"invoise":  "invoice", // another
		"stor":     "storm",   // in more passages than "story"
		"invoice":  "invoices",
		"özgeçmis": "özgeçmiş",
		"ivnocie":  "", // two errors
		"snvoice":  "", // another first letter
		"x":        "",
		"zebra":    "",
	} {
		if got, err := s.NearestWord(ctx, typed); err != nil || got != want {
			t.Errorf("NearestWord(%q) = %q, %v; want %q", typed, got, err, want)
		}
	}
	for form, want := range map[string]bool{"invoice": true, "invoi" + analysis.PrefixMark: true, "invocie": false} {
		if got, err := s.HasWord(ctx, []string{"zebra", form}); err != nil || got != want {
			t.Errorf("HasWord(%q) = %v, %v", form, got, err)
		}
	}
	s.Close()
	if _, err := s.NearestWord(ctx, "invocie"); err == nil {
		t.Error("no error from a closed store")
	}
	if _, err := s.HasWord(ctx, []string{"invocie"}); err == nil {
		t.Error("no error from a closed store")
	}
}
