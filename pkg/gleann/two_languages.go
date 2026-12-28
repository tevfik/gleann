package gleann

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/tevfik/gleann/internal/textlang"
)

// Words that show the language of a passage: most passages of prose hold one of
// them, and texts in the other language and source code without comments hold
// none. All are in the lexical index (no stop words) and look the same under
// both analyzers.
var (
	turkishMarkers = []string{"bir", "ve", "bu", "ile", "olarak", "daha", "olan", "gibi", "kadar"}
	englishMarkers = []string{"only", "when", "more", "than", "their", "other", "there", "these", "into", "used", "between"}
)

// otherLanguageShare is the part of the passages, one in otherLanguageShare,
// that must hold words of a language for a query to be translated into it. An
// index of one language stays below one in 300.
const otherLanguageShare = 33

// textLanguage is a language gleann tells apart: its textlang code, its name
// for the translator and the words that show it.
type textLanguage struct {
	code, name string
	markers    []string
}

var textLanguages = [...]textLanguage{
	{textlang.Turkish, "Turkish", turkishMarkers},
	{textlang.English, "English", englishMarkers},
}

// shortEnglishWords are English words that textlang.Detect leaves out, because
// other languages have them too. In an index of Turkish and English text they
// are enough: a wrong guess costs a translation and no result, for the query
// itself is searched too.
var shortEnglishWords = map[string]bool{"a": true, "an": true, "after": true, "been": true, "before": true, "by": true, "did": true, "do": true, "during": true, "for": true, "has": true, "it": true, "of": true, "or": true, "the": true, "to": true, "was": true}

// queryLanguage is the place in textLanguages of the language of a query, or -1.
func queryLanguage(query string) int {
	code := textlang.Detect(query)
	if code == textlang.Other && slices.ContainsFunc(strings.Fields(strings.ToLower(query)), func(w string) bool {
		return shortEnglishWords[strings.Trim(w, `.,;:?!()"`)]
	}) {
		code = textlang.English
	}
	return slices.IndexFunc(textLanguages[:], func(l textLanguage) bool { return l.code == code })
}

// inLanguage counts the passages that hold words of language l; 0 when they are
// no noticeable part of the index.
func (f *FTSScorer) inLanguage(ctx context.Context, l textLanguage) int64 {
	rows, with, err := f.store.CountAny(ctx, l.markers)
	if err != nil || with*otherLanguageShare < rows {
		return 0
	}
	return with
}

// wordsOnly reports whether an index that lacks most words of a query does hold
// text in its language, so that the language is not what keeps the words apart.
func (f *FTSScorer) wordsOnly(query string) bool {
	at := queryLanguage(query)
	return at >= 0 && f.inLanguage(context.Background(), textLanguages[at]) > 0
}

// otherLanguage returns the query in the other language of an index that holds
// Turkish and English text, source code included, when the caller has a
// translator. Such an index knows the words of the query, so translateForeign
// leaves it alone, and it would find only the passages in the language of the
// query. ok is false when there is nothing to search besides the query.
func (s *LeannSearcher) otherLanguage(ctx context.Context, query string, opts SearchConfig) (translated string, ok bool) {
	t, f := s.translatorFor(query, opts)
	if t == nil {
		return "", false
	}
	at := queryLanguage(query)
	if at < 0 {
		return "", false
	}
	own, other := textLanguages[at], textLanguages[1-at]
	if f.inLanguage(ctx, other) == 0 || f.inLanguage(ctx, own) == 0 {
		return "", false
	}
	out := translateQuery(ctx, t, query, other.name)
	return out, out != "" && !strings.EqualFold(out, strings.Join(strings.Fields(query), " "))
}

// noteOtherLanguage tells a caller without a translator, such as an agent, that
// most of an index of two languages is in the one the query is not in.
func (s *LeannSearcher) noteOtherLanguage(ctx context.Context, query string, opts SearchConfig) {
	f, fts := s.scorer.(*FTSScorer)
	if opts.Status == nil || !fts || IsIdentifierQuery(query) {
		return
	}
	at := queryLanguage(query)
	if at < 0 {
		return
	}
	if own := f.inLanguage(ctx, textLanguages[at]); own > 0 && f.inLanguage(ctx, textLanguages[1-at]) > own {
		opts.Status.markMostly(textLanguages[1-at].name)
	}
}

// sketchOnly hides that an expander can translate too.
type sketchOnly struct{ QueryExpander }

// searchBoth searches an index of two languages for the query and for its
// translation and ranks what they find together. The two lists are merged as
// those of two indexes are (CrossIndexScores): the raw distances and BM25 scores
// say which of the two found the better passages, their normalized Scores do
// not. Only then a pool of the usual size is reranked, every passage with the
// query that found it, so reranking costs what it costs for one query.
func (s *LeannSearcher) searchBoth(ctx context.Context, query, translated string, opts SearchConfig, topK int, rr Reranker) ([]SearchResult, error) {
	each := opts
	each.UseReranker, each.UseGraphContext = false, false
	each.Expand, each.Expander, each.Translator = false, nil, nil
	reranking := rr != nil && opts.UseReranker
	size := topK
	if reranking {
		size = rerankPool(rr, topK, opts)
	}
	// As many of each as are wanted together: all may be in one language. The
	// vector and word lists behind them are twice as long, and no shorter than
	// the 50 a reranked search takes (searchOne).
	each.TopK = max(size, 25)
	if size == math.MaxInt {
		each.TopK = max(topK*4, 50)
	}
	first := each
	if e := s.expanderFor(query, opts); e != nil && textLanguages[queryLanguage(query)].code == textlang.English {
		// A code sketch helps a question in English (--expand); one made from a
		// Turkish question finds less than the translation does.
		first.Expand, first.Expander = true, sketchOnly{e}
	}
	own, err := s.searchOne(ctx, query, first)
	if err != nil {
		return nil, err
	}
	others, err := s.searchOne(ctx, translated, each)
	if err != nil {
		return nil, err
	}
	opts.Status.markAlsoTranslated(translated)

	results, fromOther := mergeTwoQueries(own, others, opts.HybridAlpha)
	results = mergeCopies(query, results, opts)
	if opts.OnePerFile {
		results = onePerFile(results)
	}
	results = results[:min(size, len(results))]
	if reranking {
		if results, err = rerankTwoQueries(ctx, rr, [2]string{query, translated}, results, fromOther, opts); err != nil {
			return nil, err
		}
		placeTables(results)
	}
	results = results[:min(topK, len(results))]
	if opts.UseGraphContext && s.graphDB != nil {
		s.enrichWithGraphContext(results)
	}
	return results, nil
}

// mergeTwoQueries ranks the results of two queries to one index together and
// says which passages the second one found better. A passage that both found
// takes part once, with the better of its distances and of its BM25 scores.
func mergeTwoQueries(own, others []SearchResult, alpha float32) (merged []SearchResult, fromOther map[int64]bool) {
	fromOther = make(map[int64]bool, len(others))
	at := make(map[int64]int, len(own)+len(others))
	merged = slices.Clone(own)
	for i, r := range merged {
		at[r.ID] = i
	}
	for _, r := range others {
		i, both := at[r.ID]
		if !both {
			at[r.ID] = len(merged)
			merged = append(merged, r)
			fromOther[r.ID] = true
			continue
		}
		m := &merged[i]
		if r.VectorDistance != nil && (m.VectorDistance == nil || *r.VectorDistance < *m.VectorDistance) {
			m.VectorDistance = r.VectorDistance
			fromOther[r.ID] = true
		}
		if r.BM25Score != nil && (m.BM25Score == nil || *r.BM25Score > *m.BM25Score) {
			m.BM25Score = r.BM25Score
		}
		m.Score, m.tableRow, m.wholeName = max(m.Score, r.Score), max(m.tableRow, r.tableRow), m.wholeName || r.wholeName
	}
	if !slices.ContainsFunc(merged, func(r SearchResult) bool { return r.VectorDistance != nil }) {
		alpha = 0 // a search by words only
	}
	return FuseAcrossIndexes(merged, 2, alpha), fromOther
}

// rerankTwoQueries reranks the passages of a merged list with the query that
// found each, and blends the order of the scores with that of the list. The
// scores of two queries compare only roughly; blending gives same-language
// questions the quality they have without the translation. Only questions about
// code are better off with the scores alone, in which the built-in reranker has
// blended the order of the search already (docs/retrieval-experiments.md).
func rerankTwoQueries(ctx context.Context, rr Reranker, queries [2]string, results []SearchResult, fromOther map[int64]bool, opts SearchConfig) ([]SearchResult, error) {
	place := make(map[int64]int, len(results))
	var groups [2][]SearchResult
	for i, r := range results {
		place[r.ID] = i
		g := 0
		if fromOther[r.ID] {
			g = 1
		}
		groups[g] = append(groups[g], r)
	}
	all := make([]SearchResult, 0, len(results))
	for g, rs := range groups {
		if len(rs) == 0 {
			continue
		}
		rs, err := rerankStage(ctx, rr, queries[g], rs, len(rs), opts)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(rs, func(r SearchResult) bool { return !r.Reranked }) {
			return results, nil // the reranker failed or skipped some: the order of the search stands
		}
		all = append(all, rs...)
	}
	slices.SortStableFunc(all, func(a, b SearchResult) int { return cmp.Compare(b.Score, a.Score) })
	if mostlyCode(groups[0]) {
		return all, nil
	}
	byScore := make([]int, len(all))
	first := make([]SearchResult, len(all))
	scores := make([]float32, len(all))
	for i, r := range all {
		byScore[i], scores[i] = place[r.ID], r.Score
		first[place[r.ID]] = r
	}
	for i, p := range blendFirstStage(byScore, 1) {
		all[i] = first[p]
		all[i].Score = scores[i] // falls along the list
	}
	return all, nil
}
