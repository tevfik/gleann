package bm25

import (
	"reflect"
	"testing"
)

func TestTokenize_TurkishDottedI(t *testing.T) {
	// Go's strings.ToLower("İstanbul") produces "i\u0307stanbul" unless U+0307 is stripped.
	gotUpper := Tokenize("İstanbul İletişim İNDEKSLEME")
	gotLower := Tokenize("istanbul iletişim indeksleme")
	if !reflect.DeepEqual(gotUpper, gotLower) {
		t.Fatalf("Turkish dotted-I mismatch:\n  upper -> %q\n  lower -> %q", gotUpper, gotLower)
	}

	s := NewScorer()
	s.AddDocument(1, "İstanbul Teknik Üniversitesi İletişim Fakültesi")
	s.AddDocument(2, "Ankara genel notlar")
	scores := s.Score("istanbul iletişim")
	if scores[1] <= 0 {
		t.Fatalf("expected positive BM25 score for Turkish dotted-I match, got %v", scores)
	}
}
