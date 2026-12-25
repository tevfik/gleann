package graphstore

import (
	"fmt"
	"strings"
)

// CallerCounts returns the number of direct callers of each reference that has
// any, with the references resolved as ResolveSymbols does for callers. It is
// for many references at once, such as the candidates of a search: those that
// are no FQN share one scan of the symbols, where ResolveSymbols needs several
// scans for each of them.
func (g *SQLite) CallerCounts(refs []string) (map[string]int, error) {
	counts := make(map[string]int)
	open := make(map[string]*refMatch)
	for _, ref := range refs {
		q := strings.TrimSpace(ref)
		if q == "" || open[q] != nil {
			continue
		}
		open[q] = &refMatch{}
	}

	// Step 1: the reference is an FQN.
	exact, err := g.reader.PrepareContext(readCtx(), `SELECT id FROM symbols WHERE fqn = ?`)
	if err != nil {
		return nil, fmt.Errorf("counting callers: %w", err)
	}
	defer exact.Close()
	bases := make(map[string][]*refMatch)
	rest := 0
	for q, m := range open {
		rows, err := exact.QueryContext(readCtx(), q)
		if err != nil {
			return nil, fmt.Errorf("counting callers: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("counting callers: %w", err)
			}
			m.exact = append(m.exact, id)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("counting callers: %w", err)
		}
		if len(m.exact) == 0 {
			rest++
			bases[baseName(q)] = append(bases[baseName(q)], m)
		}
	}
	if rest > 0 {
		if err := g.matchSuffixes(open, bases); err != nil {
			return nil, err
		}
	}

	callers, err := g.reader.PrepareContext(readCtx(), `SELECT DISTINCT s.fqn FROM graph_edges e JOIN symbols s ON s.id = e.src
 WHERE e.kind = `+labelCalls+` AND e.dst = ?`)
	if err != nil {
		return nil, fmt.Errorf("counting callers: %w", err)
	}
	defer callers.Close()
	// count is the size of the union of the callers of ids.
	count := func(ids []int64) (int, error) {
		seen := make(map[string]struct{})
		for _, id := range ids {
			rows, err := callers.QueryContext(readCtx(), id)
			if err != nil {
				return 0, fmt.Errorf("counting callers: %w", err)
			}
			for rows.Next() {
				var fqn string
				if err := rows.Scan(&fqn); err != nil {
					rows.Close()
					return 0, fmt.Errorf("counting callers: %w", err)
				}
				seen[fqn] = struct{}{}
			}
			if err := rows.Close(); err != nil {
				return 0, fmt.Errorf("counting callers: %w", err)
			}
		}
		return len(seen), nil
	}
	for q, m := range open {
		steps := [][]int64{m.exact}
		if len(m.exact) == 0 {
			steps = nil
			if strings.ContainsAny(q, ".:/") {
				steps = append(steps, m.path, m.member)
			}
		}
		// The first step that names a declared symbol decides.
		n, decided := 0, false
		for _, ids := range steps {
			if len(ids) > 0 {
				if n, err = count(ids); err != nil {
					return nil, err
				}
				decided = true
				break
			}
		}
		if !decided {
			if n, err = count(m.named); err != nil {
				return nil, err
			}
			if n == 0 && len(m.member) == 1 {
				if n, err = count(m.member); err != nil {
					return nil, err
				}
			}
		}
		if n > 0 {
			counts[q] = n
		}
	}
	for _, ref := range refs {
		if q := strings.TrimSpace(ref); q != ref && counts[q] > 0 {
			counts[ref] = counts[q]
		}
	}
	return counts, nil
}

// refMatch holds the symbols a reference may name, one list for each step of
// ResolveSymbols: the FQN itself, an FQN that ends in it after "/", after "."
// or "::", and a symbol with its base name.
type refMatch struct {
	exact, path, member, named []int64
}

// matchSuffixes reads all symbols once and adds them to the references they
// match.
func (g *SQLite) matchSuffixes(open map[string]*refMatch, bases map[string][]*refMatch) error {
	rows, err := g.reader.QueryContext(readCtx(), `SELECT id, fqn, name FROM symbols`)
	if err != nil {
		return fmt.Errorf("counting callers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var fqn, name string
		if err := rows.Scan(&id, &fqn, &name); err != nil {
			return fmt.Errorf("counting callers: %w", err)
		}
		for i := 0; i < len(fqn); i++ {
			switch {
			case fqn[i] == '/':
				if m := open[fqn[i+1:]]; m != nil {
					m.path = append(m.path, id)
				}
			case fqn[i] == '.' || fqn[i] == ':' && i > 0 && fqn[i-1] == ':':
				if m := open[fqn[i+1:]]; m != nil {
					m.member = append(m.member, id)
				}
			}
		}
		for _, m := range bases[name] {
			m.named = append(m.named, id)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("counting callers: %w", err)
	}
	return nil
}
