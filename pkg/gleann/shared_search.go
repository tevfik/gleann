package gleann

import (
	"context"
	"errors"
	"time"
)

// Borrow lends a searcher of one index that is up to date, from a cache that
// several requests share; release gives it back.
type Borrow func(ctx context.Context) (s *LeannSearcher, release func(), err error)

// sharedSearchTime is how long a search is repeated while the index keeps changing.
var sharedSearchTime = 5 * time.Second

// SearchShared searches with s, which other goroutines may be searching with as
// well. When the main vector file is replaced during the search (ErrIndexChanged),
// it searches again with the searcher that borrow lends. It never reloads s in
// place, as LeannSearcher.Refresh does: that closes it under the other searches.
func SearchShared(ctx context.Context, s *LeannSearcher, borrow Borrow, query string, opts ...SearchOption) ([]SearchResult, error) {
	var c SearchConfig
	for _, opt := range opts {
		opt(&c)
	}
	deadline := time.Now().Add(sharedSearchTime)
	results, err := s.Search(ctx, query, opts...)
	for errors.Is(err, ErrIndexChanged) && ctx.Err() == nil && time.Now().Before(deadline) {
		fresh, release, berr := borrow(ctx)
		if berr != nil {
			results, err = nil, berr
			continue
		}
		if c.Status != nil {
			c.Status.Reset() // what the discarded search noted
		}
		results, err = fresh.Search(ctx, query, opts...)
		release()
	}
	return results, err
}

// ShareSearcher tells the chat that other goroutines search with its searcher too:
// it does not reload it when the index changes, and searches again with one that
// borrow lends (SearchShared).
func (c *LeannChat) ShareSearcher(borrow Borrow) { c.borrow = borrow }

// search searches with the searcher of the chat.
func (c *LeannChat) search(ctx context.Context, query string, opts []SearchOption) ([]SearchResult, error) {
	if s, ok := c.searcher.(*LeannSearcher); ok && c.borrow != nil {
		return SearchShared(ctx, s, c.borrow, query, opts...)
	}
	return c.searcher.Search(ctx, query, opts...)
}
