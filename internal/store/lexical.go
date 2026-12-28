package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/tevfik/gleann/internal/analysis"
)

// LexQueryOptions configures lexical search execution (RFC 003 section 4.2).
// The zero value keeps today's behaviour: pure OR query, no document frequency cut.
type LexQueryOptions struct {
	// ANDFirst runs the query with all term groups AND-ed first (forms within a
	// group stay OR-ed: ("a" OR "a2") AND "b"); if it returns fewer than k rows,
	// it fills up with the OR query (deduped, keeping AND hits first in their
	// bm25 order, then OR hits; RFC 003 section 4.2 step 2).
	ANDFirst bool

	// DocFreqCut drops query terms whose document frequency is above this
	// fraction of N (total passages in the lexical index), using lex_vocab.
	// For example 0.05, 0.1, 0.2. <= 0 disables the cut. It never drops all
	// terms: at least the rarest term is kept (RFC 003 section 4.2 step 3).
	DocFreqCut float64

	// DocFreqCutMinRows applies DocFreqCut only to a lexical index with at
	// least this many rows (0: any size). In a small index the most frequent
	// words are its subject (one document's index: the law's or the model's
	// name), which a question names and the cut would drop; and a query over
	// a small index is fast without the cut.
	DocFreqCutMinRows int64
}

// LexQuery is one lexical query: the raw query text plus the analyzer that
// turns it into FTS5 terms (RFC 003 section 3.2). The analyzer, not FTS5,
// decides what a term is (section 4); FTS5 only splits the pre-tokenised
// expression on spaces. Options configures AND-first and document frequency cut.
type LexQuery struct {
	Text string
	// Numbers are looked for as they are, each in one of its forms (Store.NewQuery).
	Numbers  [][]string
	Analyzer analysis.Analyzer
	Options  LexQueryOptions
}

// ScoredID is one lexical hit: a passage ID (the lex rowid) and its score.
// Higher is better: Search negates FTS5's bm25(), which is lower-is-better.
type ScoredID struct {
	ID    int64
	Score float32
}

// LexStats describes the persisted lexical index.
type LexStats struct {
	Rows int
}

// Lexical is the persisted keyword index over the same database (RFC 003
// section 3.2). *Store implements it. Search and ScoreIDs answer from the
// contentless FTS5 table lex; Rebuild refills lex from passages.text and
// passages.kind without any embedding.
type Lexical interface {
	// Search returns passage IDs and scores, best first.
	Search(ctx context.Context, q LexQuery, k int) ([]ScoredID, error)
	// ScoreIDs scores only the given passage IDs, for the Scorer.Score path.
	ScoreIDs(ctx context.Context, q LexQuery, ids []int64) (map[int64]float32, error)
	// Rebuild refills lex from passages.text, no embedding.
	Rebuild(ctx context.Context, an analysis.Analyzer) error
	Stats(ctx context.Context) (LexStats, error)
}

var _ Lexical = (*Store)(nil)

// filterDocFreq drops query term groups whose document frequency exceeds
// cut * N, where N is the total row count of the lexical index; it keeps them
// all when N < minRows. It queries
// the fts5vocab table lex_vocab for term document frequencies. It never
// drops all terms the index holds: if each of them exceeds the cut, it keeps
// the rarest one (RFC 003 section 4.2 step 3). A term that is in no passage
// does not count as that term: "what is document 5" would otherwise search
// for "what" alone and find nothing where every passage says "document".
// The last exact groups, the numbers and dates of the query, stay however many
// passages hold them: they say which passages are meant.
func (s *Store) filterDocFreq(ctx context.Context, groups [][]string, exact int, cut float64, minRows int64) ([][]string, error) {
	if cut <= 0 || len(groups) == 0 {
		return groups, nil
	}
	n, err := s.lexRowCount(ctx)
	if err != nil || n == 0 {
		return nil, err
	}
	if n < minRows {
		return groups, nil
	}
	threshold := cut * float64(n)

	stmt, err := s.reader.PrepareContext(ctx, `SELECT doc FROM lex_vocab WHERE term = ?`)
	if err != nil {
		return nil, fmt.Errorf("preparing lex_vocab query: %w", err)
	}
	defer stmt.Close()

	var kept [][]string
	var minDF int64
	rarest, found := -1, false // index of the rarest group the index holds; found: one was kept

	keep := make([]bool, len(groups))
	for i, group := range groups {
		var maxDoc int64
		for _, form := range group {
			if form == "" || strings.HasSuffix(form, analysis.PrefixMark) {
				continue
			}
			var doc int64
			err := stmt.QueryRowContext(ctx, form).Scan(&doc)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("querying term doc frequency for %q: %w", form, err)
			}
			if doc > maxDoc {
				maxDoc = doc
			}
		}
		if maxDoc > 0 && (rarest < 0 || maxDoc < minDF) {
			minDF, rarest = maxDoc, i
		}
		keep[i] = float64(maxDoc) <= threshold || i >= len(groups)-exact
		found = found || (keep[i] && maxDoc > 0)
	}
	if !found && rarest >= 0 {
		keep[rarest] = true
	}

	for i, group := range groups {
		if keep[i] {
			kept = append(kept, group)
		}
	}
	return kept, nil
}

// searchGroups returns the top k passages for the term groups, joined by match
// (analysis.MatchExpr or MatchExprAND). Each reading of the groups is one
// query and a passage keeps its better score.
func (s *Store) searchGroups(ctx context.Context, groups [][]string, match func([][]string) string, k int) ([]ScoredID, error) {
	var out []ScoredID
	at := make(map[int64]int)
	readings := analysis.Readings(groups)
	for _, r := range readings {
		expr := match(r)
		if expr == "" {
			continue
		}
		hits, err := s.searchExpr(ctx, expr, k)
		if err != nil {
			return nil, err
		}
		if len(readings) == 1 {
			return hits, nil
		}
		for _, h := range hits {
			if i, ok := at[h.ID]; ok {
				out[i].Score = max(out[i].Score, h.Score)
				continue
			}
			at[h.ID] = len(out)
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	return out[:min(k, len(out))], nil
}

// searchExpr executes a single FTS5 MATCH query and returns the scored hits.
func (s *Store) searchExpr(ctx context.Context, expr string, k int) ([]ScoredID, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT rowid, bm25(lex) FROM lex WHERE lex MATCH ? ORDER BY bm25(lex), rowid LIMIT ?`, expr, k)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScoredID
	for rows.Next() {
		var id int64
		var bm25 float64
		if err := rows.Scan(&id, &bm25); err != nil {
			return nil, fmt.Errorf("scanning hit: %w", err)
		}
		out = append(out, ScoredID{ID: id, Score: float32(-bm25)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Search returns the top-k lexical hits, best first. FTS5's bm25() is
// lower-is-better, so the score is negated to make higher better and match the
// rest of gleann's scorers. Ties are ordered by rowid for a deterministic list
// (RFC 003 section 4.2). A query that tokenises to nothing (empty, only stop
// words, punctuation or one-character words) returns no rows without running
// SQL: FTS5 rejects an empty MATCH expression with a syntax error.
//
// When q.Options.DocFreqCut > 0, query terms whose document frequency exceeds
// that fraction of N are dropped, keeping at least the rarest term (step 3).
// When q.Options.ANDFirst is set, all term groups are AND-ed first; if fewer
// than k hits return, the remaining slots are filled with the OR query (step 2).
func (s *Store) Search(ctx context.Context, q LexQuery, k int) ([]ScoredID, error) {
	if k <= 0 {
		return nil, nil
	}
	groups := q.groups()
	var cleanGroups [][]string
	for _, g := range groups {
		var forms []string
		for _, f := range g {
			if f != "" {
				forms = append(forms, f)
			}
		}
		if len(forms) > 0 {
			cleanGroups = append(cleanGroups, forms)
		}
	}
	groups = cleanGroups
	if len(groups) == 0 {
		return nil, nil
	}

	if q.Options.DocFreqCut > 0 {
		var err error
		groups, err = s.filterDocFreq(ctx, groups, len(q.Numbers), q.Options.DocFreqCut, q.Options.DocFreqCutMinRows)
		if err != nil {
			return nil, fmt.Errorf("lexical search: %w", err)
		}
		if len(groups) == 0 {
			return nil, nil
		}
	}

	if q.Options.ANDFirst {
		andHits, err := s.searchGroups(ctx, groups, analysis.MatchExprAND, k)
		if err != nil {
			return nil, fmt.Errorf("lexical search (AND): %w", err)
		}
		if len(andHits) >= k {
			return andHits, nil
		}

		// Fewer than k hits returned: fill up with the OR query (deduped,
		// keeping AND hits first in their bm25 order, then OR hits).
		if len(groups) == 1 {
			return andHits, nil
		}
		orHits, err := s.searchGroups(ctx, groups, analysis.MatchExpr, k)
		if err != nil {
			return nil, fmt.Errorf("lexical search (OR fill): %w", err)
		}

		seen := make(map[int64]bool, len(andHits)+len(orHits))
		for _, h := range andHits {
			seen[h.ID] = true
		}
		out := andHits
		var fill []ScoredID
		for _, h := range orHits {
			if !seen[h.ID] {
				seen[h.ID] = true
				fill = append(fill, h)
				if len(out)+len(fill) == k {
					break
				}
			}
		}
		// The AND and OR bm25 scores come from two queries and are not
		// comparable. Shift the fill below the weakest AND hit so that the
		// scores keep the returned order: callers that re-sort by score
		// (format-2 SearchBM25) must not undo AND-first.
		if len(andHits) > 0 && len(fill) > 0 {
			floor := andHits[len(andHits)-1].Score
			if top := fill[0].Score; top >= floor {
				shift := top - floor + 1e-3
				for i := range fill {
					fill[i].Score -= shift
				}
			}
		}
		return append(out, fill...), nil
	}

	out, err := s.searchGroups(ctx, groups, analysis.MatchExpr, k)
	if err != nil {
		return nil, fmt.Errorf("lexical search: %w", err)
	}
	return out, nil
}

// ScoreIDs scores the query against only the given passage IDs and returns a
// score per matched ID (higher is better). IDs with no match are absent from
// the map. The IN list is chunked to maxInParams placeholders so a large
// candidate set stays below SQLite's host-parameter limit. An empty query or
// empty ID list returns an empty map without running SQL.
func (s *Store) ScoreIDs(ctx context.Context, q LexQuery, ids []int64) (map[int64]float32, error) {
	out := make(map[int64]float32)
	if len(ids) == 0 {
		return out, nil
	}
	groups := q.groups()
	if q.Options.DocFreqCut > 0 {
		var err error
		groups, err = s.filterDocFreq(ctx, groups, len(q.Numbers), q.Options.DocFreqCut, q.Options.DocFreqCutMinRows)
		if err != nil {
			return nil, fmt.Errorf("scoring passage ids: %w", err)
		}
	}
	for _, r := range analysis.Readings(groups) {
		if err := s.scoreExpr(ctx, analysis.MatchExpr(r), ids, out); err != nil {
			return nil, fmt.Errorf("scoring passage ids: %w", err)
		}
	}
	return out, nil
}

// scoreExpr scores ids against one MATCH expression and keeps in out the
// better of the new score and the one already there.
func (s *Store) scoreExpr(ctx context.Context, expr string, ids []int64, out map[int64]float32) error {
	if expr == "" {
		return nil
	}
	for start := 0; start < len(ids); start += maxInParams {
		chunk := ids[start:min(start+maxInParams, len(ids))]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, expr)
		for _, id := range chunk {
			args = append(args, id)
		}
		if err := func() error {
			rows, err := s.reader.QueryContext(ctx,
				fmt.Sprintf(`SELECT rowid, bm25(lex) FROM lex WHERE lex MATCH ? AND rowid IN (%s)`, placeholders), args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id int64
				var bm25 float64
				if err := rows.Scan(&id, &bm25); err != nil {
					return err
				}
				score := float32(-bm25)
				if old, ok := out[id]; !ok || score > old {
					out[id] = score
				}
			}
			return rows.Err()
		}(); err != nil {
			return err
		}
	}
	return nil
}

// TermScore is one query term's share of a passage's lexical score.
type TermScore struct {
	Term  string
	TF    int
	Score float64
}

// ExplainTerms breaks the lexical score of passage id down by query term. Each
// term group (a term with its folded forms) is scored on its own, which is its
// exact contribution because FTS5's bm25 is a sum over the query's phrases;
// TF counts the group's more frequent form among the passage's tokens. The groups are the
// ones Search and ScoreIDs use (after the document frequency cut). Terms that
// do not occur in the passage come last with score 0.
func (s *Store) ExplainTerms(ctx context.Context, q LexQuery, id int64) ([]TermScore, error) {
	ps, err := s.GetMany(ctx, []int64{id})
	if err != nil {
		return nil, fmt.Errorf("explaining terms: %w", err)
	}
	if len(ps) == 0 {
		return nil, nil
	}
	groups := q.groups()
	if q.Options.DocFreqCut > 0 {
		groups, err = s.filterDocFreq(ctx, groups, len(q.Numbers), q.Options.DocFreqCut, q.Options.DocFreqCutMinRows)
		if err != nil {
			return nil, fmt.Errorf("explaining terms: %w", err)
		}
	}
	counts := make(map[string]int)
	for _, tok := range strings.Fields(LexTokens(q.Analyzer, ps[0].Source, ps[0].Text, analysis.Kind(ps[0].Kind))) {
		counts[tok]++
	}
	var out []TermScore
	for _, g := range groups {
		var forms []string
		for _, f := range g {
			if f != "" {
				forms = append(forms, f)
			}
		}
		if len(forms) == 0 {
			continue
		}
		ts := TermScore{Term: forms[0]}
		for _, f := range forms {
			tf := counts[f]
			if start, ok := strings.CutSuffix(f, analysis.PrefixMark); ok {
				for tok, n := range counts {
					if strings.HasPrefix(tok, start) {
						tf += n
					}
				}
			}
			ts.TF = max(ts.TF, tf)
		}
		scores, err := s.scoreGroup(ctx, forms, id)
		if err != nil {
			return nil, fmt.Errorf("explaining terms: %w", err)
		}
		ts.Score = float64(scores)
		out = append(out, ts)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out, nil
}

// QueryWords says how well the words of a query are known to an index.
type QueryWords struct {
	Rows   int64 // passages in the lexical index
	Words  int   // words of the query, stop words not counted
	Found  int   // words of the query that a passage holds
	Rarest int64 // passages that hold the rarest found word (0: none is found)
	// Number is how many passages hold the rarest found number that is not just
	// a year or a count (longNumber, LexQuery.Numbers); 0 without one.
	Number int64
	// Together is how many passages hold all words of a query of two or more,
	// counted up to MaxTogether+1.
	Together int64
}

// MaxTogether is how far QueryWords counts the passages with all words.
const MaxTogether = 1000

// QueryWords looks up the words of a query in the vocabulary of the index.
func (s *Store) QueryWords(ctx context.Context, q LexQuery) (QueryWords, error) {
	rows, err := s.lexRowCount(ctx)
	if err != nil {
		return QueryWords{}, err
	}
	w := QueryWords{Rows: rows}
	groups := q.groups()
	for i, group := range groups {
		var most int64
		for _, form := range group {
			if form == "" {
				continue
			}
			doc, err := s.docFreq(ctx, form)
			if err != nil {
				return QueryWords{}, err
			}
			most = max(most, doc)
		}
		w.Words++
		if most > 0 {
			w.Found++
			if w.Rarest == 0 || most < w.Rarest {
				w.Rarest = most
			}
			if number := i >= len(groups)-len(q.Numbers) || longNumber(group[0]); number && (w.Number == 0 || most < w.Number) {
				w.Number = most
			}
		}
	}
	if w.Words > 1 && w.Found == w.Words {
		err := s.reader.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM lex WHERE lex MATCH ? LIMIT ?)`,
			analysis.MatchExprAND(groups), MaxTogether+1).Scan(&w.Together)
		if err != nil {
			return QueryWords{}, fmt.Errorf("counting passages with all words: %w", err)
		}
	}
	return w, nil
}

// CountAny counts the passages in the lexical index, and those of them that hold
// one of the words, which are as the analyzer writes them.
func (s *Store) CountAny(ctx context.Context, words []string) (rows, with int64, err error) {
	if rows, err = s.lexRowCount(ctx); err != nil {
		return 0, 0, err
	}
	expr := `"` + strings.Join(words, `" OR "`) + `"`
	if err := s.reader.QueryRowContext(ctx, `SELECT count(*) FROM lex WHERE lex MATCH ?`, expr).Scan(&with); err != nil {
		return 0, 0, fmt.Errorf("counting passages with a word: %w", err)
	}
	return rows, with, nil
}

// docFreq is how many passages hold a form. For a prefix it is the sum over
// the words that start with it, so a passage with two of them counts twice.
func (s *Store) docFreq(ctx context.Context, form string) (doc int64, err error) {
	if start, ok := strings.CutSuffix(form, analysis.PrefixMark); ok {
		err = s.reader.QueryRowContext(ctx, `SELECT coalesce(sum(doc), 0) FROM lex_vocab WHERE term >= ? AND term < ?`,
			start, start+string(unicode.MaxRune)).Scan(&doc)
	} else {
		err = s.reader.QueryRowContext(ctx, `SELECT doc FROM lex_vocab WHERE term = ?`, form).Scan(&doc)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("querying term doc frequency for %q: %w", form, err)
	}
	return doc, nil
}

// lexRowCount is the number of passages in the lexical index.
func (s *Store) lexRowCount(ctx context.Context) (int64, error) {
	n := s.lexRows.Load()
	if n <= 0 {
		if err := s.reader.QueryRowContext(ctx, `SELECT count(*) FROM lex`).Scan(&n); err != nil {
			return 0, fmt.Errorf("counting lexical rows: %w", err)
		}
		s.lexRows.Store(n)
	}
	return n, nil
}

// scoreGroup scores one term group (its better reading) against one passage;
// 0 when the passage does not match.
func (s *Store) scoreGroup(ctx context.Context, forms []string, id int64) (float32, error) {
	scores := make(map[int64]float32, 1)
	for _, r := range analysis.Readings([][]string{forms}) {
		if err := s.scoreExpr(ctx, analysis.MatchExpr(r), []int64{id}, scores); err != nil {
			return 0, err
		}
	}
	return scores[id], nil
}

// clearLex empties the lexical index. A plain DELETE leaves the rows in its
// counters (see Worn).
const clearLex = `INSERT INTO lex(lex) VALUES('delete-all')`

// Worn reports whether so many lex rows were deleted since the last Rebuild
// that the scores suffer. FTS5 does not take the rows deleted from a contentless
// table out of its counters: with every file saved again the index looks larger,
// and words that nearly every passage has gain weight against rare ones.
func (s *Store) Worn(ctx context.Context) (bool, error) {
	var block []byte
	var rows int64
	if err := s.reader.QueryRowContext(ctx, `SELECT block, (SELECT count(*) FROM lex) FROM lex_data WHERE id = 1`).Scan(&block, &rows); err != nil {
		return false, fmt.Errorf("reading the counters of the lexical index: %w", err)
	}
	// The block starts with the number of rows as an SQLite varint: seven bits
	// a byte, the first ones first. It never needs the ninth byte.
	var counted int64
	for _, b := range block {
		counted = counted<<7 | int64(b&0x7f)
		if b < 0x80 {
			break
		}
	}
	return counted > rows+rows/4, nil
}

// Rebuild deletes every lex row and re-inserts tokens computed from
// passages.source, text and kind, then records the analyzer identity and
// language in meta, all in one transaction: an interrupted rebuild leaves the
// previous lexical index intact, and readers see either the old or the new
// one. It needs no embedding and no source files (RFC 003 section 4.1 item
// 1): a stored analyzer or language mismatch is repaired from the stored text.
func (s *Store) Rebuild(ctx context.Context, an analysis.Analyzer) error {
	return s.rebuild(ctx, an, false)
}

// Upgrade is Rebuild for an index of another LexIdentity. Of several processes
// that open such an index at once, only the first writes it again.
func (s *Store) Upgrade(ctx context.Context, an analysis.Analyzer) error {
	return s.rebuild(ctx, an, true)
}

func (s *Store) rebuild(ctx context.Context, an analysis.Analyzer, unlessCurrent bool) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("rebuilding lexical index: beginning transaction: %w", err)
	}
	defer tx.Rollback()
	if unlessCurrent {
		var have string
		err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'analyzer'`).Scan(&have)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("rebuilding lexical index: reading its version: %w", err)
		}
		if have == LexIdentity(an) {
			s.lexRows.Store(0)
			return nil
		}
	}
	if _, err := tx.ExecContext(ctx, clearLex); err != nil {
		return fmt.Errorf("rebuilding lexical index: clearing lex: %w", err)
	}
	ins, err := tx.PrepareContext(ctx, `INSERT INTO lex(rowid, tokens) VALUES (?, ?)`)
	if err != nil {
		return fmt.Errorf("rebuilding lexical index: preparing insert: %w", err)
	}
	defer ins.Close()
	// The passages are read through the same transaction, so the scan sees
	// exactly the rows being indexed; SQLite allows the insert into another
	// table while the scan is open.
	rows, err := tx.QueryContext(ctx, `SELECT id, source, kind, text FROM passages ORDER BY id`)
	if err != nil {
		return fmt.Errorf("rebuilding lexical index: reading passages: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var source, kind, text string
		if err := rows.Scan(&id, &source, &kind, &text); err != nil {
			return fmt.Errorf("rebuilding lexical index: scanning passage: %w", err)
		}
		tokens := LexTokens(an, source, text, analysis.Kind(kind))
		if tokens == "" {
			continue
		}
		if _, err := ins.ExecContext(ctx, id, tokens); err != nil {
			return fmt.Errorf("rebuilding lexical index: inserting lex row %d: %w", id, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("rebuilding lexical index: reading passages: %w", err)
	}
	for k, v := range map[string]string{"analyzer": LexIdentity(an), "language": an.Language} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
  ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return fmt.Errorf("rebuilding lexical index: writing meta %q: %w", k, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("rebuilding lexical index: committing: %w", err)
	}
	s.lexRows.Store(0)
	return nil
}

// CountKind counts the passages of a kind, and those of them whose text match
// accepts.
func (s *Store) CountKind(ctx context.Context, kind string, match func(text string) bool) (total, matching int, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT text FROM passages WHERE kind = ?`, kind)
	if err != nil {
		return 0, 0, fmt.Errorf("counting %s passages: %w", kind, err)
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return 0, 0, fmt.Errorf("counting %s passages: %w", kind, err)
		}
		total++
		if match(text) {
			matching++
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("counting %s passages: %w", kind, err)
	}
	return total, matching, nil
}

// Stats reports the number of rows in the lexical index.
func (s *Store) Stats(ctx context.Context) (LexStats, error) {
	var n int
	if err := s.reader.QueryRowContext(ctx, `SELECT count(*) FROM lex`).Scan(&n); err != nil {
		return LexStats{}, fmt.Errorf("counting lexical rows: %w", err)
	}
	s.lexRows.Store(int64(n))
	return LexStats{Rows: n}, nil
}
