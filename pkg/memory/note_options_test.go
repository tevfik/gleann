package memory

import (
	"testing"
	"time"
)

// AddNoteWith sets its options on the stored block, also when the note repeats
// one, and keeps the metadata that is there.
func TestAddNoteWith(t *testing.T) {
	for _, tier := range []Tier{TierShort, TierLong} {
		s, err := OpenStore(tempStorePath(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		m := NewManager(s)
		exp := time.Now().Add(time.Hour).Round(time.Second)
		if _, err := m.AddNoteWith(tier, "l", "the build needs go 1.27", NoteOptions{Metadata: map[string]string{"a": "1"}}); err != nil {
			t.Fatal(err)
		}
		b, err := m.AddNoteWith(tier, "l", "the build needs go 1.27", NoteOptions{Metadata: map[string]string{"b": "2"}, CharLimit: 77, ExpiresAt: &exp})
		if err != nil {
			t.Fatal(err)
		}
		all, err := m.store.List("")
		if err != nil {
			t.Fatal(err)
		}
		if len(all) != 1 {
			t.Fatalf("%s: %d blocks, want 1", tier, len(all))
		}
		got := all[0]
		if got.ID != b.ID || got.Metadata["a"] != "1" || got.Metadata["b"] != "2" || got.CharLimit != 77 || got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) {
			t.Errorf("%s: stored %+v", tier, got)
		}
	}
}
