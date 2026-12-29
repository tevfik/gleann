package gleann

import "context"

// preselectFilterIDs answers a metadata filter from the format-2 record store
// (WP-2.5). It first asks the filter indexes (preselectIndexed), whose cost
// follows the number of matches. When they cannot answer, it compiles the
// filters to a SQL WHERE clause over the passages
// table, reads the matching rows (id, vec_slot, source, kind, meta — never text)
// up to filterPreselectCap+1 and verifies each against the authoritative filter
// engine. The returned map is therefore EXACT: it maps each matching passage's
// searcher ID (vec_slot, or the negative rowid for a slotless one) to its lex
// rowid, so the caller can score the matches directly without a second
// retrieval. An empty map proves that no passage matches.
//
// The second return value reports whether pre-selection ran at all. It is false
// for a passage store that is not the SQLite store (tests), for filters the compiler cannot express (numeric
// comparisons, ext/extension resolution, chunk_index), when the filter matches
// more than filterPreselectCap rows (not selective — the widen loop's result
// stands), and on any store error; the caller then keeps the loop's results.
func (s *LeannSearcher) preselectFilterIDs(ctx context.Context, engine *MetadataFilterEngine) (map[int64]int64, bool) {
	return s.preselectFilterIDsLimit(ctx, engine, filterPreselectCap, true)
}

// processRaw is the internal HTTP logic for ProcessStructured.
func (m *PluginManager) processRaw(plugin *Plugin, filePath string) (map[string]any, error) {
	return m.processRawOpts(plugin, filePath, ProcessOptions{})
}
