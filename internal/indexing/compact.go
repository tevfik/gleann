package indexing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// CompactOptions configures zero-reembed stored-vector compaction.
type CompactOptions struct {
	Config    gleann.Config
	Name      string
	CheckOnly bool
}

// CompactResult summarizes what Compact found and performed.
type CompactResult struct {
	Name      string                      `json:"name"`
	Before    *gleann.VectorFragmentation `json:"before"`
	Compacted bool                        `json:"compacted"`
	Stats     gleann.UpdateStats          `json:"stats"`
	Elapsed   time.Duration               `json:"elapsed_ns"`
	ElapsedMS int64                       `json:"elapsed_ms"`
}

// Compact merges an index's delta vector file into a dense main vector file and
// reclaims dead vector slots using stored vectors only (zero embedder calls,
// offline-safe, non-blocking for concurrent search readers).
func Compact(ctx context.Context, opts CompactOptions) (*CompactResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Name == "" {
		return nil, errors.New("index name required")
	}
	cfg := opts.Config
	name := opts.Name

	if !opts.CheckOnly {
		unlock, err := lockIndex(ctx, cfg.IndexDir, name)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}

	start := time.Now()
	frag, err := gleann.InspectVectorFragmentation(ctx, cfg.IndexDir, name)
	if err != nil {
		return nil, err
	}
	res := &CompactResult{
		Name:      name,
		Before:    frag,
		Elapsed:   time.Since(start),
		ElapsedMS: time.Since(start).Milliseconds(),
	}
	if opts.CheckOnly || frag.LexicalOnly {
		return res, nil
	}
	if frag.NotExtractable != "" {
		return res, fmt.Errorf("%w: %s (run 'gleann index repair %s')", gleann.ErrVectorsNotStored, frag.NotExtractable, name)
	}
	if !frag.NeedsCompact {
		return res, nil
	}

	builder, err := gleann.NewBuilder(cfg, nil)
	if err != nil {
		return res, fmt.Errorf("creating builder: %w", err)
	}
	st, err := builder.CompactVectors(ctx, name)
	res.Stats = st
	res.Elapsed = time.Since(start)
	res.ElapsedMS = res.Elapsed.Milliseconds()
	if err != nil {
		return res, err
	}
	res.Compacted = st.Mode == gleann.UpdateMerge
	return res, nil
}
