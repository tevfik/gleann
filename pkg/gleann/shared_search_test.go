package gleann

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A chat and a search use the same searcher while the main vector file is
// replaced: both find the new text with a borrowed searcher, and the shared one
// stays open for the others.
func TestSharedSearcherIsNotReloadedInPlace(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b, emb := newFormat2Builder(t, dir, 8)
	if err := b.Build(ctx, "sh", f2Items()); err != nil {
		t.Fatal(err)
	}
	lent := 0
	load := func(ctx context.Context) (*LeannSearcher, func(), error) {
		lent++
		s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
		if err := s.Load(ctx, "sh"); err != nil {
			return nil, nil, err
		}
		return s, func() { s.Close() }, nil
	}
	shared, closeShared, err := load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closeShared()
	if err := b.Build(ctx, "sh", append(f2Items(), Item{Text: "durian custard", Metadata: map[string]any{"source": "d.md"}})); err != nil {
		t.Fatal(err)
	}
	backend := shared.backend

	chat := &LeannChat{searcher: shared}
	chat.ShareSearcher(load)
	var st SearchStatus
	for what, search := range map[string]func() ([]SearchResult, error){
		"chat": func() ([]SearchResult, error) { return chat.searchFresh(ctx, "durian custard") },
		"search": func() ([]SearchResult, error) {
			return SearchShared(ctx, shared, load, "durian custard", WithSearchStatus(&st))
		},
	} {
		lent = 0
		results, err := search()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		found := false
		for _, r := range results {
			found = found || strings.Contains(r.Text, "durian")
		}
		if !found || lent != 1 {
			t.Errorf("%s: found the new text: %v, searchers borrowed: %d; want true, 1", what, found, lent)
		}
	}
	if !shared.loaded || shared.backend != backend {
		t.Error("the shared searcher was reloaded under its other users")
	}
}

// The search is repeated as long as the index changes, for a limited time, and
// reports why no searcher could be borrowed.
func TestSearchSharedGivesUp(t *testing.T) {
	ctx := context.Background()
	_, _, b, s := fxLoaded(t, nil)
	if _, err := b.Compact(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	defer func(d time.Duration) { sharedSearchTime = d }(sharedSearchTime)
	sharedSearchTime = 50 * time.Millisecond
	borrowed, released := 0, 0
	stale := func(context.Context) (*LeannSearcher, func(), error) {
		borrowed++
		return s, func() { released++ }, nil
	}
	if _, err := SearchShared(ctx, s, stale, "banana"); !errors.Is(err, ErrIndexChanged) {
		t.Errorf("a search of an index that keeps changing gave %v", err)
	}
	if borrowed == 0 || borrowed != released {
		t.Errorf("%d searchers borrowed, %d given back", borrowed, released)
	}
	gone := errors.New("gone")
	if _, err := SearchShared(ctx, s, func(context.Context) (*LeannSearcher, func(), error) { return nil, nil, gone }, "banana"); !errors.Is(err, gone) {
		t.Errorf("a searcher that cannot be borrowed gave %v", err)
	}
}

// The publisher renames its files without the write lock, so a reader that rolls
// the publication forward finds one gone at any moment.
func TestRecoveryWhileThePublisherRenames(t *testing.T) {
	ctx := context.Background()
	_, base, _ := fxBuilt(t)
	st := fxOpen(t, base)
	data, err := os.ReadFile(base + ".index")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 150 {
		if err := os.WriteFile(base+".index.tmp", data, 0o644); err != nil {
			t.Fatal(err)
		}
		for k, v := range map[string]string{"pending_vector_file": "idx.index.tmp", "pending_vector_generation": strconv.Itoa(i + 2)} {
			if err := st.SetMeta(ctx, k, v); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan struct{})
		go func() {
			time.Sleep(time.Duration(i) * 5 * time.Microsecond)
			_ = os.Rename(base+".index.tmp", base+".index")
			close(done)
		}()
		err := recoverVectorPublication(ctx, st, base)
		<-done
		if err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
	}
}
