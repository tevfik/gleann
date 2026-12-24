package memory

import "fmt"

// View is the part of a memory store that one client may use: the blocks for
// which keep is true. Everything else behaves as if it did not exist. A View
// made with a nil keep is the whole store.
type View struct {
	m    *Manager
	keep func(*Block) bool
}

// View returns the blocks for which keep is true (nil: all of them).
func (m *Manager) View(keep func(*Block) bool) View { return View{m, keep} }

func keepBlocks(blocks []Block, keep func(*Block) bool) []Block {
	if keep == nil {
		return blocks
	}
	var out []Block
	for i := range blocks {
		if keep(&blocks[i]) {
			out = append(out, blocks[i])
		}
	}
	return out
}

// List is Manager.ListScoped; an empty scope lists every scope.
func (v View) List(scope string, tier Tier) ([]Block, error) {
	blocks, err := v.m.ListScoped(scope, tier)
	return keepBlocks(blocks, v.keep), err
}

// Search is Manager.SearchScoped. Only visible blocks are ranked, so the
// scores tell nothing about the others.
func (v View) Search(scope, query string) ([]Block, error) {
	if v.keep == nil {
		return v.m.SearchScoped(scope, query)
	}
	blocks, err := v.List(scope, "")
	if err != nil {
		return nil, err
	}
	return rankBlocks(blocks, query), nil
}

// Failures is Manager.FailuresForScoped, or ListFailuresScoped when nothing
// narrows it.
func (v View) Failures(scope, command string, paths, symbols []string) ([]Block, error) {
	var blocks []Block
	var err error
	if command != "" || len(paths) > 0 || len(symbols) > 0 {
		blocks, err = v.m.FailuresForScoped(scope, command, paths, symbols)
	} else {
		blocks, err = v.m.ListFailuresScoped(scope)
	}
	return keepBlocks(blocks, v.keep), err
}

// Context is Manager.BuildTaskContextFor. The summaries of earlier
// conversations carry no scope, so a restricted view leaves them out.
func (v View) Context(scope, command string, paths, symbols []string) (*ContextWindow, error) {
	return v.m.buildTaskContext(scope, command, paths, symbols, v.keep)
}

// Forget is Manager.Forget, or ForgetAll with all set.
func (v View) Forget(idOrQuery string, all bool) (int, error) {
	return v.m.forget(idOrQuery, all, v.keep)
}

// Clear removes the visible blocks of a tier (all tiers when it is empty).
func (v View) Clear(tier Tier) (int, error) {
	if v.keep == nil {
		if tier == "" {
			return v.m.ClearAll()
		}
		return v.m.Clear(tier)
	}
	return v.deleteWhere(tier, v.keep)
}

// Compact is Manager.Compact for the visible blocks.
func (v View) Compact(minValidity float64) (int, error) {
	if v.keep == nil {
		return v.m.Compact(minValidity)
	}
	if minValidity <= 0 {
		minValidity = 0.2
	}
	return v.deleteWhere("", func(b *Block) bool { return v.keep(b) && b.ValidityScore() < minValidity })
}

func (v View) deleteWhere(tier Tier, match func(*Block) bool) (int, error) {
	v.m.mu.Lock()
	defer v.m.mu.Unlock()
	blocks, err := v.m.store.List(tier)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, b := range keepBlocks(blocks, match) {
		if err := v.m.store.Delete(b.ID); err != nil {
			return n, fmt.Errorf("deleting block %s: %w", b.ID, err)
		}
		n++
	}
	return n, nil
}

// Stats is Manager.Stats. A restricted view counts its own blocks and leaves
// out the size of the database, which all share.
func (v View) Stats() (*Stats, error) {
	if v.keep == nil {
		return v.m.Stats()
	}
	blocks, err := v.List("", "")
	if err != nil {
		return nil, err
	}
	st := &Stats{TotalCount: len(blocks)}
	for _, b := range blocks {
		switch b.Tier {
		case TierShort:
			st.ShortTermCount++
		case TierMedium:
			st.MediumTermCount++
		case TierLong:
			st.LongTermCount++
		}
	}
	return st, nil
}
