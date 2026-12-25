package indexing

import (
	"fmt"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// SymbolHint explains an empty answer about symbol: the graph has no symbol of
// that name (with similar ones, if any), or the short name stands for one or
// several others. It is empty for the full name of a symbol.
func SymbolHint(symbol string, db gleann.GraphDB) string {
	const show = 5
	list := func(syms []gleann.Callee) string {
		var b strings.Builder
		for i, s := range syms {
			if i == show {
				b.WriteString("\n  - ...")
				break
			}
			fmt.Fprintf(&b, "\n  - %s (%s)", s.FQN, s.Kind)
		}
		return b.String()
	}
	named, err := gleann.SymbolsNamed(db, symbol)
	if err != nil {
		return ""
	}
	switch len(named) {
	case 0:
		hint := fmt.Sprintf("No symbol named %q is declared in this graph.", symbol)
		similar, err := db.SymbolSearch(symbol)
		if err != nil || len(similar) == 0 {
			similar = gleann.SimilarSymbols(db, symbol)
		}
		if len(similar) > 0 {
			hint += " Did you mean one of these symbols?" + list(similar)
		}
		return hint
	case 1:
		if named[0].FQN == strings.TrimSpace(symbol) {
			return ""
		}
		return fmt.Sprintf("%q is %s (%s); the graph has nothing of the kind for it.", symbol, named[0].FQN, named[0].Kind)
	}
	return fmt.Sprintf("%q is the name of several symbols. Did you mean one of these symbols?", symbol) + list(named)
}
