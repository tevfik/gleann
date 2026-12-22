package conversations

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStoreEmptyIDRejected(t *testing.T) {
	s := NewStore(t.TempDir())
	c := &Conversation{
		Title:    "Keep me",
		Messages: []Message{{Role: "user", Content: "important"}},
	}
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(""); err == nil {
		t.Fatal("Load(\"\") should return error")
	}
	if err := s.Delete(""); err == nil {
		t.Fatal("Delete(\"\") should return error")
	}
	if _, err := s.Load(c.ID); err != nil {
		t.Fatalf("conversation was unexpectedly deleted by Delete(\"\"): %v", err)
	}
}

func TestAutoTitlePreservesUTF8(t *testing.T) {
	long := strings.Repeat("ığüşöç", 20)
	title := autoTitle(&Conversation{
		Messages: []Message{{Role: "user", Content: long}},
	})
	if !utf8.ValidString(title) {
		t.Fatalf("autoTitle produced invalid UTF-8: %q", title)
	}
	if len([]rune(title)) != 60 {
		t.Fatalf("autoTitle rune len = %d, want 60", len([]rune(title)))
	}
}
