package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func tempStorePath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	return filepath.Join(dir, "test_memory.db")
}

func TestStoreAddAndGet(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Add long-term block.
	block := &Block{
		Tier:    TierLong,
		Label:   "test",
		Content: "hello world",
		Source:  "user",
	}
	if err := s.Add(block); err != nil {
		t.Fatal(err)
	}
	if block.ID == "" {
		t.Fatal("expected ID to be generated")
	}

	// Retrieve.
	got, err := s.Get(block.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "hello world" {
		t.Errorf("expected 'hello world', got %q", got.Content)
	}
	if got.Tier != TierLong {
		t.Errorf("expected tier long, got %q", got.Tier)
	}
}

func TestStoreShortTerm(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	block := &Block{
		Tier:    TierShort,
		Label:   "note",
		Content: "session note",
		Source:  "user",
	}
	if err := s.Add(block); err != nil {
		t.Fatal(err)
	}

	// Should be in short-term (memory only).
	blocks, err := s.List(TierShort)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Fatalf("expected 1 short-term block, got %d", len(blocks))
	}
	if blocks[0].Content != "session note" {
		t.Errorf("expected 'session note', got %q", blocks[0].Content)
	}
}

func TestStoreDelete(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	block := &Block{Tier: TierLong, Label: "test", Content: "to delete"}
	if err := s.Add(block); err != nil {
		t.Fatal(err)
	}

	if err := s.Delete(block.ID); err != nil {
		t.Fatal(err)
	}

	_, err = s.Get(block.ID)
	if err == nil {
		t.Fatal("expected error after delete")
	}
}

func TestStoreSearch(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	s.Add(&Block{Tier: TierLong, Label: "pref", Content: "I prefer dark mode"})
	s.Add(&Block{Tier: TierLong, Label: "fact", Content: "The project uses Go"})
	s.Add(&Block{Tier: TierShort, Label: "note", Content: "Remember to test dark theme"})

	results, err := s.Search("dark")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results for 'dark', got %d", len(results))
	}
}

func TestStoreClearTier(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	s.Add(&Block{Tier: TierLong, Label: "a", Content: "long1"})
	s.Add(&Block{Tier: TierLong, Label: "b", Content: "long2"})
	s.Add(&Block{Tier: TierMedium, Label: "c", Content: "medium1"})

	count, err := s.ClearTier(TierLong)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("expected 2 deleted, got %d", count)
	}

	// Medium should still be there.
	blocks, err := s.List(TierMedium)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Errorf("expected 1 medium block, got %d", len(blocks))
	}
}

func TestStoreExpiration(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	past := time.Now().Add(-1 * time.Hour)
	s.Add(&Block{Tier: TierShort, Label: "expired", Content: "old", ExpiresAt: &past})
	s.Add(&Block{Tier: TierShort, Label: "active", Content: "new"})

	blocks, err := s.List(TierShort)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Fatalf("expected 1 active block, got %d", len(blocks))
	}
	if blocks[0].Content != "new" {
		t.Errorf("expected 'new', got %q", blocks[0].Content)
	}
}

func TestStoreSummary(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	sum := &Summary{
		ConversationID: "abc123",
		Title:          "Test Conversation",
		Content:        "Discussed testing strategies",
		MessageCount:   5,
	}
	if err := s.SaveSummary(sum); err != nil {
		t.Fatal(err)
	}

	summaries, err := s.ListSummaries()
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 {
		t.Fatalf("expected 1 summary, got %d", len(summaries))
	}
	if summaries[0].Title != "Test Conversation" {
		t.Errorf("expected 'Test Conversation', got %q", summaries[0].Title)
	}
}

func TestStoreStats(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	s.Add(&Block{Tier: TierShort, Label: "a", Content: "short"})
	s.Add(&Block{Tier: TierMedium, Label: "b", Content: "medium"})
	s.Add(&Block{Tier: TierLong, Label: "c", Content: "long1"})
	s.Add(&Block{Tier: TierLong, Label: "d", Content: "long2"})

	stats, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.ShortTermCount != 1 {
		t.Errorf("short: expected 1, got %d", stats.ShortTermCount)
	}
	if stats.MediumTermCount != 1 {
		t.Errorf("medium: expected 1, got %d", stats.MediumTermCount)
	}
	if stats.LongTermCount != 2 {
		t.Errorf("long: expected 2, got %d", stats.LongTermCount)
	}
	if stats.TotalCount != 4 {
		t.Errorf("total: expected 4, got %d", stats.TotalCount)
	}
}

func TestStoreBuildContext(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	s.Add(&Block{Tier: TierLong, Label: "pref", Content: "User prefers Go"})
	s.Add(&Block{Tier: TierShort, Label: "note", Content: "Working on tests"})

	cw, err := s.BuildContext()
	if err != nil {
		t.Fatal(err)
	}
	if len(cw.LongTerm) != 1 {
		t.Errorf("expected 1 long-term, got %d", len(cw.LongTerm))
	}
	if len(cw.ShortTerm) != 1 {
		t.Errorf("expected 1 short-term, got %d", len(cw.ShortTerm))
	}

	rendered := cw.Render()
	if rendered == "" {
		t.Error("expected non-empty rendered context")
	}
	if !contains(rendered, "memory_context") {
		t.Error("expected <memory_context> tag in rendered output")
	}
}

func TestManagerRememberForget(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(s)
	defer mgr.Close()

	// Remember.
	block, err := mgr.Remember("I like dark mode", "preference")
	if err != nil {
		t.Fatal(err)
	}
	if block.Tier != TierLong {
		t.Errorf("expected long tier, got %q", block.Tier)
	}

	// Search.
	results, err := mgr.Search("dark mode")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}

	// Forget by query.
	count, err := mgr.Forget("dark mode")
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("expected 1 deleted, got %d", count)
	}

	// Verify deleted.
	results, err = mgr.Search("dark mode")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results after forget, got %d", len(results))
	}
}

func TestManagerEndSession(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(s)
	mgr.AutoPromote = true
	defer mgr.Close()

	// Add short-term note.
	mgr.AddNote(TierShort, "session", "working on memory system")

	// Verify short-term.
	blocks, err := mgr.List(TierShort)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Fatalf("expected 1 short-term, got %d", len(blocks))
	}

	// End session.
	mgr.EndSession()

	// Short-term should be empty.
	blocks, err = mgr.List(TierShort)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Errorf("expected 0 short-term after session end, got %d", len(blocks))
	}

	// Should be promoted to medium-term.
	blocks, err = mgr.List(TierMedium)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 {
		t.Errorf("expected 1 medium-term after promotion, got %d", len(blocks))
	}
}

func TestDefaultStorePath(t *testing.T) {
	orig := os.Getenv("GLEANN_MEMORY_DIR")
	defer os.Setenv("GLEANN_MEMORY_DIR", orig)

	os.Unsetenv("GLEANN_MEMORY_DIR")
	path := DefaultStorePath()
	home, _ := os.UserHomeDir()
	expected := filepath.Join(home, ".gleann", "memory", "memory.db")
	if path != expected {
		t.Errorf("expected %q, got %q", expected, path)
	}

	os.Setenv("GLEANN_MEMORY_DIR", "/custom/mem/dir")
	expectedCustom := filepath.Join("/custom/mem/dir", "memory.db")
	if got := DefaultStorePath(); got != expectedCustom {
		t.Errorf("expected %q, got %q", expectedCustom, got)
	}
}

func TestParseTier(t *testing.T) {
	tests := []struct {
		input string
		want  Tier
		err   bool
	}{
		{"short", TierShort, false},
		{"short-term", TierShort, false},
		{"medium", TierMedium, false},
		{"medium-term", TierMedium, false},
		{"long", TierLong, false},
		{"long-term", TierLong, false},
		{"invalid", "", true},
	}

	for _, tt := range tests {
		got, err := ParseTier(tt.input)
		if tt.err && err == nil {
			t.Errorf("ParseTier(%q): expected error", tt.input)
		}
		if !tt.err && err != nil {
			t.Errorf("ParseTier(%q): unexpected error: %v", tt.input, err)
		}
		if got != tt.want {
			t.Errorf("ParseTier(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func contains(s, substr string) bool {
	return len(s) > 0 && len(substr) > 0 && len(s) >= len(substr) &&
		(s == substr || findSubstring(s, substr))
}

func findSubstring(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// A memory.sqlite that is a directory cannot be opened; the open fails
// instead of creating a second store.
func TestOpenStore_SQLitePathUnusable(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "memory.db")
	if err := os.Mkdir(sqlitePathFor(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(legacy)
	if err == nil {
		s.Close()
		t.Fatal("OpenStore over a directory named memory.sqlite succeeded")
	}
	wantErr(t, "OpenStore", err, "connecting memory writer")
}

// A store that was migrated but whose legacy file was replaced by content
// that is neither the guard nor a database refuses to open, and releases
// its handles.
func TestOpenStore_CompleteSwitchFailure(t *testing.T) {
	legacy := filepath.Join(t.TempDir(), "memory.db")
	s, err := OpenStore(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("migrated_from", "memory.db"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if err := os.WriteFile(legacy, []byte("someone else's file, longer than the guard text is not required"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(legacy)
	if err == nil {
		s.Close()
		t.Fatal("OpenStore accepted an unreadable legacy file next to a migrated store")
	}
	wantErr(t, "OpenStore", err, "cannot be read")
}

// Adding the same block again reinforces it instead of storing a copy, for
// both short-term (in memory) and persisted blocks.
func TestAdd_DuplicatesAreMerged(t *testing.T) {
	s := openTestStore(t)

	short := &Block{Tier: TierShort, Label: "note", Content: "scratch", Tags: []string{"a"}}
	if err := s.Add(short); err != nil {
		t.Fatal(err)
	}
	again := &Block{Tier: TierShort, Label: "note", Content: "scratch", Tags: []string{"b"}}
	if err := s.Add(again); err != nil {
		t.Fatal(err)
	}
	if len(s.shortTerm) != 1 || s.shortTerm[0].Confirms != 1 || len(s.shortTerm[0].Tags) != 2 {
		t.Fatalf("shortTerm = %+v, want one block, confirmed once, both tags", s.shortTerm)
	}
	if again.ID != short.ID || again.Confirms != 1 {
		t.Fatalf("caller's block = %+v, want the merged block", again)
	}

	long := addLong(t, s, "", "persisted fact")
	dup := &Block{Tier: TierLong, Label: "note", Content: "persisted fact", Tags: []string{"extra"}}
	if err := s.Add(dup); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(long.ID)
	if err != nil || got.Confirms != 1 || len(got.Tags) != 1 || got.Tags[0] != "extra" {
		t.Fatalf("persisted block = %+v, %v; want confirmed once with the new tag", got, err)
	}
	if found := searchIDs(t, s, "persisted"); len(found) != 1 {
		t.Fatalf("lexical index holds %v, want the single block", found)
	}
}

// Every persisted mutation reports a database that lost its blocks table.
func TestStore_MissingBlocksTable(t *testing.T) {
	s := openTestStore(t)
	b := addLong(t, s, "b1", "will be orphaned")
	execSQL(t, s, `DROP TABLE blocks`)

	wantErr(t, "Delete", s.Delete("b1"), "reading block b1")
	wantErr(t, "Update", s.Update(b), "reading block b1")
	_, err := s.MarkSuspect([]string{"x.go"}, nil)
	wantErr(t, "MarkSuspect", err, "marking suspect")
}

// A refused DELETE rolls back the whole bulk removal and says which one.
func TestStore_BulkDeletesAborted(t *testing.T) {
	s := openTestStore(t)
	past := time.Now().Add(-time.Hour)
	addLong(t, s, "keep", "kept content")
	expired := &Block{ID: "old", Tier: TierLong, Label: "note", Content: "expired content", ExpiresAt: &past}
	if err := s.Add(expired); err != nil {
		t.Fatal(err)
	}
	abortOn(t, s, "DELETE", "blocks")

	if _, err := s.ClearTier(TierLong); err == nil {
		t.Error("ClearTier succeeded with deletes aborted")
	} else {
		wantErr(t, "ClearTier", err, "clearing tier long")
	}
	if _, err := s.ClearAll(); err == nil {
		t.Error("ClearAll succeeded with deletes aborted")
	} else {
		wantErr(t, "ClearAll", err, "clearing blocks")
	}
	if _, err := s.PruneExpired(); err == nil {
		t.Error("PruneExpired succeeded with deletes aborted")
	} else {
		wantErr(t, "PruneExpired", err, "pruning expired blocks")
	}
	if _, err := s.DeleteOlderThan(TierLong, -time.Hour); err == nil {
		t.Error("DeleteOlderThan succeeded with deletes aborted")
	} else {
		wantErr(t, "DeleteOlderThan", err, "deleting old blocks in tier long")
	}

	// Nothing was half-removed: the lexical index still finds the block.
	if found := searchIDs(t, s, "kept"); len(found) != 1 {
		t.Fatalf("search after the aborted deletes = %v, want keep", found)
	}
}

// A summary row that cannot be read as text is reported, not skipped.
func TestSummaries_UnreadableRow(t *testing.T) {
	s := openTestStore(t)
	execSQL(t, s, `DROP TABLE summaries`)
	execSQL(t, s, `CREATE TABLE summaries (key TEXT PRIMARY KEY, data TEXT)`)
	execSQL(t, s, `INSERT INTO summaries (key, data) VALUES ('k', NULL)`)

	_, err := s.ListSummaries()
	wantErr(t, "ListSummaries", err, "listing summaries")
	_, err = s.DeleteSummariesOlderThan(time.Hour)
	wantErr(t, "DeleteSummariesOlderThan", err, "listing summaries")
}

// A block whose symbol is qualified is flagged when only its short name
// changed.
func TestMarkSuspect_QualifiedSymbolMatchesShortName(t *testing.T) {
	s := openTestStore(t)
	b := &Block{ID: "q", Tier: TierLong, Label: "note", Content: "uses a helper", Symbols: []string{"pkg.sub.Helper"}}
	if err := s.Add(b); err != nil {
		t.Fatal(err)
	}
	n, err := s.MarkSuspect(nil, []string{"Helper"})
	if err != nil || n != 1 {
		t.Fatalf("MarkSuspect = %d, %v", n, err)
	}
	got, err := s.Get("q")
	if err != nil || !got.Suspect || got.StaleReason != "symbol pkg.sub.Helper was modified" {
		t.Fatalf("block = %+v, %v", got, err)
	}
}
