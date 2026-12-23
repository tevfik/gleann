package gleann

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/tevfik/gleann/internal/store"
)

// IndexHealth is the result of checking an index's passage store against its
// metadata and its vector file.
//
// The check exists because older versions edited indexes in place: removing a
// file's passages left permanent gaps in the passage IDs, while the vector
// backends address a vector by its position, so vectors ended up attached to
// the wrong passages and searches returned the wrong text. Nothing reported
// it, and an index in that state stays wrong until it is rebuilt.
type IndexHealth struct {
	Name string
	// Passages is how many passages the store holds; MaxID the highest ID.
	Passages int
	MaxID    int64
	// Dense reports whether the IDs are exactly 0..Passages-1.
	Dense bool
	// DeadSlots is how many vector slots below the high-water mark no passage
	// holds (removed or replaced passages, RFC 005); DeltaEntries is how many
	// vectors the delta file holds. Both are 0 for an index without them.
	DeadSlots    int64
	DeltaEntries int
	// MetaPassages is the count recorded in the index metadata.
	MetaPassages int
	// Problems describes everything found wrong, one line each.
	Problems []string
	// Repairable is true when the passage store is intact, so the vector index
	// can be rebuilt from it (see LeannBuilder.Compact). It is false when the
	// store itself is missing or unreadable: the index has to be rebuilt from
	// the source files.
	Repairable bool
}

// NeedsRepair reports whether anything is wrong with the index.
func (h *IndexHealth) NeedsRepair() bool { return len(h.Problems) > 0 }

// VectorsUnfinished reports whether the index should have vectors and has
// none: its build stopped (or is still running) between storing the passages
// and publishing the vectors. Until then only keyword search works. An index
// built without vectors on purpose records no embedding model.
func (m *IndexMeta) VectorsUnfinished() bool {
	return m.LexicalOnly && !m.VectorReady && m.EmbeddingModel != "" && m.NumPassages > 0
}

// CheckIndexHealth inspects the index called name under indexDir. It only reads.
func CheckIndexHealth(indexDir, name string) (*IndexHealth, error) {
	if err := checkPathName(name); err != nil {
		return nil, err
	}
	meta, err := GetIndexMeta(indexDir, name)
	if err != nil {
		return nil, err
	}
	h := &IndexHealth{Name: name, MetaPassages: meta.NumPassages, Repairable: true}
	basePath := filepath.Join(indexDir, name, name)

	if DetectStoreFormat(basePath) == StoreOld {
		// Only `gleann index migrate` reads the old format.
		h.Repairable = false
		h.Problems = append(h.Problems, (&OldFormatError{Name: name}).Error())
		return h, nil
	}
	checkHealthFormat2(h, meta, basePath)
	return h, nil
}

// checkHealthFormat2 fills h for a format-2 index (RFC 003 sections 3.4 and
// 6.3): the vector-slot span replaces the bbolt ID span, and the format
// recorded in meta.json is cross-checked against the files on disk and the
// database's own meta table. It also reports an interrupted vector
// publication (the pending keys) and a generation mismatch between meta.json
// and the database; the next open's recovery or a repair resolves both.
func checkHealthFormat2(h *IndexHealth, meta *IndexMeta, basePath string) {
	if meta.StoreFormat != 2 {
		h.Problems = append(h.Problems, "the index files are store format 2 but meta.json does not record store_format 2; repair the index to restore the field")
	}
	// Stat before opening: store.Open would create a missing database, and a
	// health check must not write.
	if _, err := os.Stat(basePath + ".db"); err != nil {
		h.Repairable = false
		h.Problems = append(h.Problems, "the passage store is missing; rebuild the index from its source files")
		return
	}
	st, err := store.OpenReadOnly(basePath + ".db")
	if err != nil {
		h.Repairable = false
		h.Problems = append(h.Problems, fmt.Sprintf("the passage store cannot be read (%v); rebuild the index from its source files", err))
		return
	}
	defer st.Close()
	ctx := context.Background()
	if f, err := st.Meta(ctx, "store_format"); err == nil && f != "2" {
		h.Repairable = false
		h.Problems = append(h.Problems, fmt.Sprintf("the passage store cannot be read: store meta records format %q, expected 2", f))
		return
	}
	// An interrupted vector publication leaves pending keys behind. The next
	// open for search or write rolls it forward (recoverVectorPublication);
	// doctor reports the state it sees, with the repair that also resolves it.
	if pf, err := st.Meta(ctx, "pending_vector_file"); err == nil && pf != "" {
		h.Problems = append(h.Problems, fmt.Sprintf(
			"a vector publication is pending (%s): a crash interrupted it; reopen the index for search to roll it forward, or repair it with: gleann index repair %s",
			pf, h.Name))
	}
	// The published generation is mirrored in meta.json after each
	// publication; a mismatch means a crash landed between the database
	// finish and the metadata write (RFC 003 section 3.4).
	dbGen := 0
	if v, err := st.Meta(ctx, "vector_generation"); err == nil && v != "" {
		dbGen, _ = strconv.Atoi(v)
	}
	if meta.VectorGeneration != dbGen {
		h.Problems = append(h.Problems, fmt.Sprintf(
			"meta.json records vector generation %d but the store records %d: a crash interrupted a vector publication; repair the index with: gleann index repair %s",
			meta.VectorGeneration, dbGen, h.Name))
	}
	count, maxSlot, slotless, err := st.SlotSpan(ctx)
	if err != nil {
		h.Repairable = false
		h.Problems = append(h.Problems, fmt.Sprintf("the passage store cannot be read (%v); rebuild the index from its source files", err))
		return
	}
	h.Passages, h.MaxID = count, maxSlot
	if meta.VectorsUnfinished() && count > 0 {
		h.Problems = append(h.Problems, fmt.Sprintf(
			"it has no vectors, only keyword search works: a build with %s stopped before they were computed, or is still running", meta.EmbeddingModel))
	}
	// Slots are never reused (RFC 005), so after an incremental update they
	// are sparse: the rule is that every passage has a slot below the
	// high-water mark. An index that never recorded the mark (built before
	// incremental updates) must still be dense.
	vslots, _ := currentVectorSlots(ctx, st)
	if vslots > 0 {
		h.Dense = slotless == 0 && maxSlot < vslots
	} else {
		h.Dense = slotless == 0 && int64(count) == maxSlot+1
	}

	if vslots > 0 {
		h.DeadSlots = max(0, vslots-int64(count-slotless))
	}
	// The delta must be readable and hold vectors of the index's dimensions;
	// a missing delta is an index that never had one.
	if d, derr := readVectorDelta(basePath + suffixDelta); derr != nil {
		h.Problems = append(h.Problems, fmt.Sprintf("the delta vector file cannot be read (%v); repair the index with: gleann index repair %s", derr, h.Name))
	} else if d != nil {
		h.DeltaEntries = d.Len()
		if d.Len() > 0 && meta.Dimensions > 0 && d.dims != meta.Dimensions {
			h.Problems = append(h.Problems, fmt.Sprintf("the delta vector file holds %d-dimensional vectors, the index %d; repair the index with: gleann index repair %s", d.dims, meta.Dimensions, h.Name))
		}
	}

	if h.Passages != meta.NumPassages {
		h.Problems = append(h.Problems, fmt.Sprintf("the metadata records %d passages but the store holds %d", meta.NumPassages, h.Passages))
	}
	// Vectors are only addressed by slot when there is a vector index.
	if meta.VectorReady && h.Passages > 0 {
		if !h.Dense {
			h.Problems = append(h.Problems, fmt.Sprintf(
				"vector slots are inconsistent (%d passages, highest slot %d, %d without a slot, vector_slots %d): vectors may be attached to the wrong passages, so searches can return the wrong text",
				h.Passages, h.MaxID, slotless, vslots))
		}
		// The vector file must be openable, not merely present: os.Stat
		// succeeds on a directory, and a stat error that is not "missing"
		// (permissions, I/O) is as fatal to the searcher as absence. Report it
		// the way the delta file above is reported, so repair is suggested.
		mainPath := basePath + suffixMain
		if info, statErr := os.Stat(mainPath); errors.Is(statErr, fs.ErrNotExist) {
			h.Problems = append(h.Problems, "the vector index file is missing")
		} else if statErr != nil {
			h.Problems = append(h.Problems, fmt.Sprintf("the vector index file cannot be read (%v); repair the index with: gleann index repair %s", statErr, h.Name))
		} else if !info.Mode().IsRegular() {
			h.Problems = append(h.Problems, fmt.Sprintf("the vector index file cannot be read (mode %s is not a regular file); repair the index with: gleann index repair %s", info.Mode(), h.Name))
		} else if f, openErr := os.Open(mainPath); openErr != nil {
			h.Problems = append(h.Problems, fmt.Sprintf("the vector index file cannot be read (%v); repair the index with: gleann index repair %s", openErr, h.Name))
		} else {
			_ = f.Close()
		}
	}
}
