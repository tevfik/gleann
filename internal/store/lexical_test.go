package store

import (
	"context"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

// lexQuery builds a base-language query for the tests.
func lexQuery(text string) LexQuery {
	return LexQuery{Text: text, Analyzer: analysis.New("")}
}

func TestLexicalSearchRanking(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// Equal-length documents so term frequency, not length normalisation,
	// decides the order: p1 has apple three times, p2 once, p3 not at all.
	ids := applyTexts(t, s, "a.txt", []string{
		"apple apple apple zebra",
		"apple zebra zebra zebra",
		"cherry cherry cherry cherry",
	})

	hits, err := s.Search(ctx, lexQuery("apple"), 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2 (the two apple passages)", len(hits))
	}
	if hits[0].ID != ids[0] || hits[1].ID != ids[1] {
		t.Fatalf("ranking = %v, want [%d %d] (higher term frequency first)", hits, ids[0], ids[1])
	}
	// Higher is better: the negated bm25 must descend, and be positive for a
	// matching term in a small corpus.
	if hits[0].Score <= hits[1].Score {
		t.Errorf("scores not descending: %v", hits)
	}
	if hits[0].Score <= 0 {
		t.Errorf("best score = %v, want > 0 (score is -bm25)", hits[0].Score)
	}

	// k caps the result list.
	one, err := s.Search(ctx, lexQuery("apple"), 1)
	if err != nil || len(one) != 1 || one[0].ID != ids[0] {
		t.Fatalf("Search k=1 = %v, %v; want just the best hit", one, err)
	}

	stats, err := s.Stats(ctx)
	if err != nil || stats.Rows != 3 {
		t.Fatalf("Stats = %+v, %v; want 3 rows", stats, err)
	}
}

func TestLexicalEmptyAndStopWordQuery(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	applyTexts(t, s, "a.txt", []string{"apple banana"})

	// A query that tokenises to nothing must return no rows and no error,
	// without running SQL (FTS5 rejects MATCH ''). RFC 003 section 4.2 step 1.
	for _, q := range []string{"", "   ", "the and of", "a is on", "!!! ??? ..."} {
		hits, err := s.Search(ctx, lexQuery(q), 10)
		if err != nil {
			t.Errorf("Search(%q): unexpected error %v", q, err)
		}
		if len(hits) != 0 {
			t.Errorf("Search(%q) = %v, want no rows", q, hits)
		}
		scores, err := s.ScoreIDs(ctx, lexQuery(q), []int64{1, 2})
		if err != nil || len(scores) != 0 {
			t.Errorf("ScoreIDs(%q) = %v, %v; want empty map, no error", q, scores, err)
		}
	}
}

func TestLexicalQuoteInQuery(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	applyTexts(t, s, "a.txt", []string{"apple banana", "cherry date"})

	// A double quote in the query text must not break the MATCH expression.
	// The analyzer splits on it, and MatchExpr doubles any embedded quote.
	hits, err := s.Search(ctx, lexQuery(`apple"banana`), 10)
	if err != nil {
		t.Fatalf("Search with quote: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("got %d hits, want 1 (the apple/banana passage)", len(hits))
	}

	// The store must not depend on the analyzer never emitting a quote:
	// MatchExpr escapes an embedded quote by doubling it (FTS5 string syntax).
	if got := analysis.MatchExpr([][]string{{`a"b`}}); got != `"a""b"` {
		t.Errorf("MatchExpr quote escaping = %q, want %q", got, `"a""b"`)
	}
}

func TestLexicalRebuildAfterLanguageChange(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := analysis.New("")

	// A Turkish prose passage. ApplySource stores the text and kind; Rebuild
	// recomputes the tokens from them.
	if _, err := s.ApplySource(ctx, SourceDelta{
		Source: "doc.md",
		Passages: []NewPassage{{
			Text:   "ışıkları",
			Kind:   "prose",
			Tokens: strings.Join(base.Tokens("ışıkları", analysis.KindProse), " "),
		}},
	}); err != nil {
		t.Fatalf("ApplySource: %v", err)
	}

	// Base language: the ASCII query does not match the Turkish tokens.
	if err := s.Rebuild(ctx, base); err != nil {
		t.Fatalf("Rebuild(base): %v", err)
	}
	if hits, err := s.Search(ctx, lexQuery("isiklari"), 10); err != nil || len(hits) != 0 {
		t.Fatalf("base Search(isiklari) = %v, %v; want no match", hits, err)
	}
	if lang, err := s.Meta(ctx, "language"); err != nil || lang != "" {
		t.Fatalf("meta language = %q, %v; want empty", lang, err)
	}
	if an, err := s.Meta(ctx, "analyzer"); err != nil || an != LexIdentity(base) {
		t.Fatalf("base meta analyzer = %q, %v; want %q", an, err, LexIdentity(base))
	}

	// Switch to Turkish: prose folding adds the ASCII variant, so the ASCII
	// query now matches. Rebuild needs no embedding, only the stored text.
	tr := analysis.New("tr")
	if err := s.Rebuild(ctx, tr); err != nil {
		t.Fatalf("Rebuild(tr): %v", err)
	}
	hits, err := s.Search(ctx, LexQuery{Text: "isiklari", Analyzer: tr}, 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("tr Search(isiklari) = %v, %v; want one match", hits, err)
	}
	if an, err := s.Meta(ctx, "analyzer"); err != nil || an != LexIdentity(tr) {
		t.Fatalf("meta analyzer = %q, %v; want %q", an, err, LexIdentity(tr))
	}
	if lang, err := s.Meta(ctx, "language"); err != nil || lang != "tr" {
		t.Fatalf("meta language = %q, %v; want tr", lang, err)
	}
}

// In a Turkish index the case suffix after an apostrophe is neither indexed
// nor queried: "Kanunu'na" finds the passage about "Kanunu'nun" and no longer
// matches a passage through the stray term "na".
func TestLexicalTurkishApostropheSuffix(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	tr := analysis.New("tr")
	law, other := int64(1), int64(2)
	if _, err := s.ApplySource(ctx, SourceDelta{Source: "metin.txt", Passages: []NewPassage{
		{ID: &law, Text: "İş Kanunu'nun hükümleri", Kind: "prose"},
		{ID: &other, Text: "na ve ya kısaltmaları", Kind: "prose"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Rebuild(ctx, tr); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(ctx, LexQuery{Text: "Kanunu'na", Analyzer: tr}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != law {
		t.Errorf("Search(Kanunu'na) = %v, want only passage %d", hits, law)
	}
}

func TestLexicalScoreIDs(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	ids := applyTexts(t, s, "a.txt", []string{
		"apple apple apple zebra",
		"apple zebra zebra zebra",
		"cherry cherry cherry cherry",
	})

	scores, err := s.ScoreIDs(ctx, lexQuery("apple"), ids)
	if err != nil {
		t.Fatalf("ScoreIDs: %v", err)
	}
	if len(scores) != 2 {
		t.Fatalf("got %d scores, want 2 (the cherry passage does not match)", len(scores))
	}
	if _, ok := scores[ids[2]]; ok {
		t.Errorf("non-matching passage %d got a score", ids[2])
	}
	if scores[ids[0]] <= scores[ids[1]] {
		t.Errorf("scores not ordered by relevance: %v", scores)
	}

	// An empty ID list returns an empty map without SQL.
	if empty, err := s.ScoreIDs(ctx, lexQuery("apple"), nil); err != nil || len(empty) != 0 {
		t.Fatalf("ScoreIDs(nil) = %v, %v; want empty", empty, err)
	}
}

func TestLexicalScoreIDsChunked(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// More than maxInParams (500) passages so the IN list is split into
	// several queries; every one must still be scored.
	const n = 550
	texts := make([]string, n)
	for i := range texts {
		texts[i] = "apple zebra"
	}
	ids := applyTexts(t, s, "big.txt", texts)

	scores, err := s.ScoreIDs(ctx, lexQuery("apple"), ids)
	if err != nil {
		t.Fatalf("ScoreIDs: %v", err)
	}
	if len(scores) != n {
		t.Fatalf("got %d scores, want %d (chunked IN list lost rows)", len(scores), n)
	}
}

func TestApplySourceExplicitID(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// The sidecar/migration path: id = old passage ID, vec_slot = ID.
	id100, id200 := int64(100), int64(200)
	ids, err := s.ApplySource(ctx, SourceDelta{
		Source: "a.go",
		Passages: []NewPassage{
			{ID: &id100, VecSlot: &id100, Text: "alpha", Tokens: "alpha"},
			{ID: &id200, VecSlot: &id200, Text: "beta", Tokens: "beta"},
		},
	})
	if err != nil {
		t.Fatalf("ApplySource explicit ids: %v", err)
	}
	if len(ids) != 2 || ids[0] != 100 || ids[1] != 200 {
		t.Fatalf("ids = %v, want [100 200]", ids)
	}
	p, err := s.Get(ctx, 100)
	if err != nil || p.Text != "alpha" || p.VecSlot == nil || *p.VecSlot != 100 {
		t.Fatalf("Get(100) = %+v, %v; want alpha at slot 100", p, err)
	}
	// The lex rowid equals the explicit ID, so Search returns IDs the
	// format-1 searcher understands.
	hits, err := s.Search(ctx, lexQuery("beta"), 10)
	if err != nil || len(hits) != 1 || hits[0].ID != 200 {
		t.Fatalf("Search(beta) = %v, %v; want id 200", hits, err)
	}

	// AUTOINCREMENT semantics are kept for nil-ID passages: the next ID
	// continues after the highest explicit one.
	auto, err := s.ApplySource(ctx, SourceDelta{
		Source:   "b.go",
		Passages: []NewPassage{{Text: "gamma", Tokens: "gamma"}},
	})
	if err != nil || len(auto) != 1 || auto[0] != 201 {
		t.Fatalf("auto id = %v, %v; want [201]", auto, err)
	}
}

func TestLexicalSearchANDFirst(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	ids := applyTexts(t, s, "a.txt", []string{
		"apple banana cherry",
		"apple zebra",
		"banana zebra",
		"date fig",
	})

	// Case 1: AND returns enough hits (k=1)
	q1 := LexQuery{
		Text:     "apple banana",
		Analyzer: analysis.New(""),
		Options:  LexQueryOptions{ANDFirst: true},
	}
	hits1, err := s.Search(ctx, q1, 1)
	if err != nil {
		t.Fatalf("Search k=1: %v", err)
	}
	if len(hits1) != 1 || hits1[0].ID != ids[0] {
		t.Fatalf("Search k=1 = %v, want [%d] (only the passage matching both terms)", hits1, ids[0])
	}

	// Case 2: AND returns 1 hit, k=3 -> fills up with OR hits (deduped, AND hit first)
	hits3, err := s.Search(ctx, q1, 3)
	if err != nil {
		t.Fatalf("Search k=3: %v", err)
	}
	if len(hits3) != 3 {
		t.Fatalf("Search k=3 got %d hits, want 3", len(hits3))
	}
	if hits3[0].ID != ids[0] {
		t.Fatalf("first hit = %d, want %d (AND hit must stay first)", hits3[0].ID, ids[0])
	}
	// The other two hits must be ids[1] and ids[2] (in some order based on bm25), and ids[0] not repeated.
	remaining := map[int64]bool{hits3[1].ID: true, hits3[2].ID: true}
	if !remaining[ids[1]] || !remaining[ids[2]] {
		t.Fatalf("remaining hits = %v, want %d and %d", remaining, ids[1], ids[2])
	}

	// Case 3: Zero results when query terms don't match anything
	qNone := LexQuery{
		Text:     "nonexistent1 nonexistent2",
		Analyzer: analysis.New(""),
		Options:  LexQueryOptions{ANDFirst: true},
	}
	hitsNone, err := s.Search(ctx, qNone, 10)
	if err != nil || len(hitsNone) != 0 {
		t.Fatalf("Search nonexistent = %v, %v; want 0 hits", hitsNone, err)
	}
}

// TestLexicalSearchANDFirstScoresKeepOrder: the OR fill must score below the
// AND hits even when its own bm25 is higher, so a caller that re-sorts by
// score (format-2 SearchBM25) keeps the AND-first order.
func TestLexicalSearchANDFirstScoresKeepOrder(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	ids := applyTexts(t, s, "a.txt", []string{
		// Matches both terms but is long, so its bm25 is weak.
		"apple banana one two three four five six seven eight nine ten eleven twelve thirteen fourteen",
		// Matches one term only, short and repeated: a strong OR score.
		"banana banana banana",
		// Filler so both terms have a positive IDF.
		"cherry date", "elder fig", "grape kiwi", "lemon mango", "nectar olive", "peach pear",
		"apple quince rose sage thyme ulmo vine wheat yarrow zinnia acorn birch cedar dill",
	})
	q := LexQuery{Text: "apple banana", Analyzer: analysis.New(""), Options: LexQueryOptions{ANDFirst: true}}
	hits, err := s.Search(ctx, q, 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 2 || hits[0].ID != ids[0] || hits[1].ID != ids[1] {
		t.Fatalf("hits = %v, want [%d %d]", hits, ids[0], ids[1])
	}
	if hits[1].Score >= hits[0].Score {
		t.Fatalf("OR fill score %v >= AND hit score %v; re-sorting by score would put the OR hit first", hits[1].Score, hits[0].Score)
	}
}

// A query word that is in no passage must not stand in for "the rarest term":
// with "common" cut, "what common" searched for "what" alone and found nothing.
func TestLexicalSearchDocFreqCutIgnoresAbsentTerms(t *testing.T) {
	s := openTestStore(t)
	ids := applyTexts(t, s, "df.txt", []string{
		"common alpha", "common beta", "common gamma frequent", "common frequent", "delta",
	})
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"unseenword common", 4},
		{"common unseenword", 4},
		{"unseenword common frequent", 2}, // the rarest word the index holds
		{"unseenword common alpha", 1},    // a kept word: the cut works as before
		{"unseenword otherword", 0},
	} {
		for _, andFirst := range []bool{false, true} {
			q := LexQuery{Text: tc.query, Analyzer: analysis.New(""),
				Options: LexQueryOptions{ANDFirst: andFirst, DocFreqCut: 0.3}}
			hits, err := s.Search(context.Background(), q, 10)
			if err != nil {
				t.Fatalf("%q: %v", tc.query, err)
			}
			if len(hits) != tc.want {
				t.Errorf("%q (AND first %v): %d hits, want %d", tc.query, andFirst, len(hits), tc.want)
			}
			scores, err := s.ScoreIDs(context.Background(), q, ids)
			if err != nil {
				t.Fatalf("scoring %q: %v", tc.query, err)
			}
			if len(scores) != tc.want {
				t.Errorf("%q: %d passages scored, want %d", tc.query, len(scores), tc.want)
			}
		}
	}
}

func TestLexicalSearchDocFreqCut(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// 10 passages:
	// "common": 8 passages (df = 0.8)
	// "rare": 2 passages (df = 0.2)
	// "superrare": 1 passage (df = 0.1)
	texts := []string{
		"common rare superrare", // 0
		"common rare",           // 1
		"common alpha",          // 2
		"common beta",           // 3
		"common gamma",          // 4
		"common delta",          // 5
		"common epsilon",        // 6
		"common zeta",           // 7
		"eta theta",             // 8
		"iota kappa",            // 9
	}
	ids := applyTexts(t, s, "df.txt", texts)

	// Cut at 0.5 drops "common" (0.8 > 0.5), keeps "rare" (0.2 <= 0.5).
	// So "common rare" matches only passages with "rare" (ids[0] and ids[1]).
	qCut := LexQuery{
		Text:     "common rare",
		Analyzer: analysis.New(""),
		Options:  LexQueryOptions{DocFreqCut: 0.5},
	}
	hitsCut, err := s.Search(ctx, qCut, 10)
	if err != nil {
		t.Fatalf("Search with cut 0.5: %v", err)
	}
	if len(hitsCut) != 2 {
		t.Fatalf("hits with cut 0.5 = %d, want 2 (only the rare passages)", len(hitsCut))
	}
	if (hitsCut[0].ID != ids[0] && hitsCut[0].ID != ids[1]) || (hitsCut[1].ID != ids[0] && hitsCut[1].ID != ids[1]) {
		t.Fatalf("hits = %v, want [%d %d]", hitsCut, ids[0], ids[1])
	}

	// Cut at 0.15: both "common" (0.8) and "rare" (0.2) exceed 0.15.
	// Must not drop all terms: keeps the rarest ("rare").
	qAllExceed := LexQuery{
		Text:     "common rare",
		Analyzer: analysis.New(""),
		Options:  LexQueryOptions{DocFreqCut: 0.15},
	}
	hitsAllExceed, err := s.Search(ctx, qAllExceed, 10)
	if err != nil {
		t.Fatalf("Search with cut 0.15: %v", err)
	}
	if len(hitsAllExceed) != 2 {
		t.Fatalf("hits with cut 0.15 = %d, want 2 (kept rarest term 'rare')", len(hitsAllExceed))
	}

	// Cut with ANDFirst combined:
	// "common" is cut, so only "rare" is searched.
	qCombined := LexQuery{
		Text:     "common rare",
		Analyzer: analysis.New(""),
		Options:  LexQueryOptions{ANDFirst: true, DocFreqCut: 0.5},
	}
	hitsCombined, err := s.Search(ctx, qCombined, 10)
	if err != nil {
		t.Fatalf("Search combined: %v", err)
	}
	if len(hitsCombined) != 2 {
		t.Fatalf("hits combined = %d, want 2", len(hitsCombined))
	}

	// DocFreqCutMinRows above the index size (10 rows) turns the cut off:
	// "common" stays in the query, and the OR query also finds the passages
	// that have only "common". At the index size the cut applies again.
	for _, tc := range []struct {
		minRows int64
		want    int
	}{{11, 8}, {10, 2}, {0, 2}} {
		q := LexQuery{Text: "common rare", Analyzer: analysis.New(""),
			Options: LexQueryOptions{DocFreqCut: 0.5, DocFreqCutMinRows: tc.minRows}}
		hits, err := s.Search(ctx, q, 10)
		if err != nil {
			t.Fatalf("Search min rows %d: %v", tc.minRows, err)
		}
		if len(hits) != tc.want {
			t.Errorf("min rows %d: %d hits, want %d", tc.minRows, len(hits), tc.want)
		}
		// ScoreIDs and ExplainTerms use the same groups as Search.
		scores, err := s.ScoreIDs(ctx, q, []int64{ids[2]})
		if err != nil {
			t.Fatal(err)
		}
		if _, scored := scores[ids[2]]; scored != (tc.want == 8) {
			t.Errorf("min rows %d: ScoreIDs of a common-only passage scored=%v", tc.minRows, scored)
		}
	}
}

// TestLexicalTurkishLetters: a Turkish query finds text that lost its Turkish
// letters (a scan, an author without them) and code that kept them, and a word
// with a Turkish letter weighs no more than one without.
func TestLexicalTurkishLetters(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	tr := analysis.New("tr")
	var ps []NewPassage
	for i, p := range []struct {
		text string
		kind analysis.Kind
	}{
		{"Okul Cezayirli Hasan tarafindan kuruldu, Komutanliğı burada", analysis.KindProse},
		{"Yeni parola kaydeder // şifre üretir", analysis.KindCode},
		{"yalnız gömlek burada duruyor", analysis.KindProse},
		{"yalniz kalem burada duruyor", analysis.KindProse},
		{"başka bir parça daha duruyor", analysis.KindProse},
		{"son parça burada duruyor", analysis.KindProse},
	} {
		ps = append(ps, NewPassage{Text: p.text, Kind: string(p.kind), Tokens: tr.TokenString(p.text, p.kind), VecSlot: slot(int64(i))})
	}
	ids, err := s.ApplySource(ctx, SourceDelta{Source: "a.md", File: FileRow{Hash: "h"}, Passages: ps})
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range []LexQueryOptions{{}, {ANDFirst: true}, {DocFreqCut: 0.9}} {
		for query, want := range map[string]int{"tarafından": 0, "Komutanlığı": 0, "KOMUTANLIĞI": 0, "tarafından kuruldu": 0, "şifre üretir": 1, "ŞİFRE": 1} {
			q := LexQuery{Text: query, Analyzer: tr, Options: opts}
			hits, err := s.Search(ctx, q, 3)
			if err != nil || len(hits) == 0 || hits[0].ID != ids[want] {
				t.Errorf("Search(%q, %+v) = %v, %v; want passage %d first", query, opts, hits, err, ids[want])
				continue
			}
			scores, err := s.ScoreIDs(ctx, q, ids)
			if err != nil || scores[ids[want]] != hits[0].Score {
				t.Errorf("ScoreIDs(%q)[%d] = %v, %v; Search scored it %v", query, ids[want], scores, err, hits[0].Score)
			}
		}
	}
	hits, err := s.Search(ctx, LexQuery{Text: "gömlek kalem", Analyzer: tr}, 5)
	if err != nil || len(hits) != 2 {
		t.Fatalf("Search(gömlek kalem) = %v, %v; want two hits", hits, err)
	}
	if r := hits[0].Score / hits[1].Score; r > 1.2 {
		t.Errorf("a word with a Turkish letter scores %.2f times one without", r)
	}
	terms, err := s.ExplainTerms(ctx, LexQuery{Text: "gömlek", Analyzer: tr}, ids[2])
	if err != nil || len(terms) != 1 || terms[0].TF != 1 || terms[0].Term != "gömlek" || terms[0].Score <= 0 {
		t.Errorf("ExplainTerms(gömlek) = %+v, %v; want one occurrence", terms, err)
	}
}

// TestLexicalTurkishEndings: a Turkish word finds its other forms, and
// identifiers are not widened.
func TestLexicalTurkishEndings(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	tr := analysis.New("tr")
	var ps []NewPassage
	for i, text := range []string{
		"okullar pazartesi açılıyor",
		"okulun bahçesi geniş bir alan",
		"bakanlık yeni bir karar aldı",
		"parseConfig parser içinde çağrılır",
		"hava bugün çok güzel olacak",
		"yarın deniz biraz dalgalı",
	} {
		ps = append(ps, NewPassage{Text: text, Kind: string(analysis.KindProse), Tokens: tr.TokenString(text, analysis.KindProse), VecSlot: slot(int64(i))})
	}
	ids, err := s.ApplySource(ctx, SourceDelta{Source: "a.md", File: FileRow{Hash: "h"}, Passages: ps})
	if err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string][]int{
		"okul":            {0, 1},
		"okulun":          {1},
		"bahçeler":        {1},
		"bakanlığın":      {2},
		"kararı":          {2},
		"parseConfigFile": {3},
	} {
		hits, err := s.Search(ctx, LexQuery{Text: query, Analyzer: tr}, 5)
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[int64]bool)
		for _, h := range hits {
			got[h.ID] = true
		}
		for _, w := range want {
			if !got[ids[w]] {
				t.Errorf("Search(%q) misses passage %d", query, ids[w])
			}
		}
		if len(hits) != len(want) {
			t.Errorf("Search(%q) = %v; want passages %v", query, hits, want)
		}
	}
	for query, want := range map[string]QueryWords{
		"okulda":      {Rows: 6, Words: 1},                      // the index holds no word that starts with okuld
		"okul":        {Rows: 6, Words: 1, Found: 1, Rarest: 2}, // its forms counted together
		"okul okulda": {Rows: 6, Words: 2, Found: 1, Rarest: 2},
		"okul okul":   {Rows: 6, Words: 2, Found: 2, Rarest: 2, Together: 2},
	} {
		if w, err := s.QueryWords(ctx, LexQuery{Text: query, Analyzer: tr}); err != nil || w != want {
			t.Errorf("QueryWords(%q) = %+v, %v; want %+v", query, w, err, want)
		}
	}
	terms, err := s.ExplainTerms(ctx, LexQuery{Text: "okul", Analyzer: tr}, ids[0])
	if err != nil || len(terms) != 1 || terms[0].TF != 1 || terms[0].Score <= 0 {
		t.Errorf("ExplainTerms(okul) = %+v, %v; want one occurrence", terms, err)
	}
}
