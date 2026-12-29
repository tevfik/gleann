package gleann

import (
	"context"

	"github.com/tevfik/gleann/internal/analysis"
	"github.com/tevfik/gleann/internal/store"
)

// FTSScorer is the persisted FTS5 lexical leg wrapped as a Scorer (RFC 003
// section 8 step 3). It implements TopKScorer and PersistedScorer over a
// SQLite database. For a format-1 sidecar the lex rowids equal the bbolt
// passage IDs. For a format-2 index it reads <name>.db directly (no sidecar)
// and slotIDs is set: the searcher's ID space is vec_slot there, so TopK maps
// lex rowids to slots and Score maps slots back to rowids. Because it is
// persisted, Searcher.Load skips the in-RAM BM25 build for it.
type FTSScorer struct {
	store    *store.Store
	analyzer analysis.Analyzer
	opts     store.LexQueryOptions
	// slotIDs marks a format-2 index: results are translated between lex
	// rowids (the store's internal IDs) and the searcher's IDs — vec_slot for
	// a vector-addressed passage, the negative rowid for a slotless one.
	slotIDs bool
}

var (
	_ Scorer          = (*FTSScorer)(nil)
	_ TopKScorer      = (*FTSScorer)(nil)
	_ PersistedScorer = (*FTSScorer)(nil)
	_ TermExplainer   = (*FTSScorer)(nil)
)

// Persisted reports that the lexical index lives on disk, so Searcher.Load
// skips the passage scan and AddDocuments build (RFC 003 section 3.1).
func (f *FTSScorer) Persisted() bool { return true }

// AddDocuments is a no-op: the lexical index is persisted, not built in RAM.
func (f *FTSScorer) AddDocuments(passages []Passage) {}

// Score scores the query against the given passages through the persisted
// index (ScoreIDs), returning one score per passage in the same order.
// Passages the query does not match score 0. A store error degrades to zero
// scores rather than failing the whole hybrid search.
func (f *FTSScorer) Score(query string, passages []Passage) []float32 {
	out := make([]float32, len(passages))
	ctx := context.Background()
	q := f.lexQuery(query)

	rowids := make([]int64, len(passages))
	if f.slotIDs {
		// The passages carry searcher IDs: vec_slots for vector-addressed
		// passages, negative rowids for slotless ones (see PassageStore).
		// Translate both to lex rowids first.
		rowidOf := make(map[int64]int64, len(passages))
		var slots []int64
		for _, p := range passages {
			if p.ID < 0 {
				rowidOf[p.ID] = -p.ID
			} else {
				slots = append(slots, p.ID)
			}
		}
		if len(slots) > 0 {
			ps, err := f.store.BySlot(ctx, slots)
			if err != nil {
				return out
			}
			for _, p := range ps {
				if p.VecSlot != nil {
					rowidOf[*p.VecSlot] = p.ID
				}
			}
		}
		rowids = rowids[:0]
		for _, rid := range rowidOf {
			rowids = append(rowids, rid)
		}
		scores, err := f.store.ScoreIDs(ctx, q, rowids)
		if err != nil {
			return out
		}
		for i, p := range passages {
			if rid, ok := rowidOf[p.ID]; ok {
				out[i] = scores[rid]
			}
		}
		return out
	}

	for i, p := range passages {
		rowids[i] = p.ID
	}
	scores, err := f.store.ScoreIDs(ctx, q, rowids)
	if err != nil {
		return out
	}
	for i, id := range rowids {
		out[i] = scores[id]
	}
	return out
}

// TopK returns the top-k passage IDs and scores (higher is better) from the
// persisted index. A store error degrades to no results.
func (f *FTSScorer) TopK(query string, k int) ([]int64, []float32) {
	ctx := context.Background()
	hits, err := f.store.Search(ctx, f.lexQuery(query), k)
	if err != nil {
		return nil, nil
	}
	rowids := make([]int64, len(hits))
	scores := make([]float32, len(hits))
	for i, h := range hits {
		rowids[i], scores[i] = h.ID, h.Score
	}
	ids, err := f.searcherIDs(ctx, rowids)
	if err != nil {
		return nil, nil
	}
	return ids, scores
}

// searcherIDs translates lex rowids to searcher IDs, in their order: a vec_slot for a
// vector-addressed passage, the negative rowid for a slotless one (see PassageStore).
// None is dropped: a slotless passage is still lexically retrievable.
func (f *FTSScorer) searcherIDs(ctx context.Context, rowids []int64) ([]int64, error) {
	if !f.slotIDs {
		return rowids, nil
	}
	ps, err := f.store.GetMany(ctx, rowids)
	if err != nil {
		return nil, err
	}
	slotOf := make(map[int64]int64, len(ps))
	for _, p := range ps {
		if p.VecSlot != nil {
			slotOf[p.ID] = *p.VecSlot
		}
	}
	ids := make([]int64, len(rowids))
	for i, id := range rowids {
		if slot, ok := slotOf[id]; ok {
			ids[i] = slot
		} else {
			ids[i] = -id
		}
	}
	return ids, nil
}

// rowIDs translates searcher IDs to lex rowids, in their order (the other way
// round from searcherIDs). An unknown slot becomes 0, which no passage has.
func (f *FTSScorer) rowIDs(ctx context.Context, ids []int64) ([]int64, error) {
	if !f.slotIDs {
		return ids, nil
	}
	var slots []int64
	for _, id := range ids {
		if id >= 0 {
			slots = append(slots, id)
		}
	}
	ps, err := f.store.BySlot(ctx, slots)
	if err != nil {
		return nil, err
	}
	rowOf := make(map[int64]int64, len(ps))
	for _, p := range ps {
		if p.VecSlot != nil {
			rowOf[*p.VecSlot] = p.ID
		}
	}
	rowids := make([]int64, len(ids))
	for i, id := range ids {
		if id < 0 {
			rowids[i] = -id
		} else {
			rowids[i] = rowOf[id]
		}
	}
	return rowids, nil
}

// ScoreRowIDs scores the query against explicit lex rowids through the
// persisted index, returning a map from rowid to BM25 score (higher is better).
// Rowids the query does not match are absent from the map. It is the
// pre-selection seam for filtered search: the caller already knows the matching
// rowids from the passages table, so it scores them directly instead of
// retrieving and translating a top-k list. A store error degrades to an empty
// map rather than failing the search.
func (f *FTSScorer) ScoreRowIDs(query string, rowids []int64) map[int64]float32 {
	if len(rowids) == 0 {
		return map[int64]float32{}
	}
	q := f.lexQuery(query)
	scores, err := f.store.ScoreIDs(context.Background(), q, rowids)
	if err != nil {
		return map[int64]float32{}
	}
	return scores
}

// ExplainTerms implements TermExplainer: the FTS5 bm25 contribution of each
// query term to passage id (a searcher ID), best first. A store error or an
// unknown passage degrades to no explanation.
func (f *FTSScorer) ExplainTerms(query string, id int64) []TermExplanation {
	ctx := context.Background()
	rowid := id
	if f.slotIDs {
		if id < 0 {
			rowid = -id
		} else {
			ps, err := f.store.BySlot(ctx, []int64{id})
			if err != nil || len(ps) == 0 {
				return nil
			}
			rowid = ps[0].ID
		}
	}
	terms, err := f.store.ExplainTerms(ctx, f.lexQuery(query), rowid)
	if err != nil {
		return nil
	}
	out := make([]TermExplanation, 0, len(terms))
	for _, t := range terms {
		out = append(out, TermExplanation{Term: t.Term, TF: t.TF, Score: t.Score})
	}
	return out
}

// lexQuery is the query for the word index.
func (f *FTSScorer) lexQuery(query string) store.LexQuery {
	return f.store.NewQuery(context.Background(), f.analyzer, query, f.opts)
}

// queryWords says how well the words of the query are known to the index.
func (f *FTSScorer) queryWords(query string) (store.QueryWords, error) {
	return f.store.QueryWords(context.Background(), f.lexQuery(query))
}

// Close releases the database handle. For a format-2 index the handle is
// shared with the passage store; sql.DB.Close is safe to call twice.
func (f *FTSScorer) Close() error { return f.store.Close() }
