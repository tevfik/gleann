//go:build cgo && faiss

package faiss

import (
	"encoding/binary"
	"fmt"

	"github.com/tevfik/gleann/modules/hnsw"
)

// parseFAISSHNSWTopology parses the HNSW graph topology directly from the
// standard FAISS serialized index format produced by faiss_write_index.
// Reading the wire format avoids casting opaque FaissIndex* handles to C++
// structs, which segfaults whenever local headers and libfaiss.so disagree on
// struct layout (e.g. MaybeOwnedVector vs std::vector).
func parseFAISSHNSWTopology(data []byte, embeddings [][]float32, m int) (hnsw.GraphTopology, error) {
	if len(data) < 4 {
		return hnsw.GraphTopology{}, fmt.Errorf("faiss wire buffer too short: %d bytes", len(data))
	}
	fourcc := string(data[:4])
	switch fourcc {
	case "IHNf", "IHNp", "IHNs", "IHNc", "IHNx", "IH2f":
	default:
		return hnsw.GraphTopology{}, fmt.Errorf("unsupported FAISS index type %q; expected an HNSW index", fourcc)
	}

	pos := 4
	need := func(n int) error {
		if n < 0 || pos > len(data)-n {
			return fmt.Errorf("truncated FAISS HNSW wire buffer at offset %d (need %d, have %d)", pos, n, len(data)-pos)
		}
		return nil
	}
	readU8 := func() (uint8, error) {
		if err := need(1); err != nil {
			return 0, err
		}
		v := data[pos]
		pos++
		return v, nil
	}
	readI32 := func() (int32, error) {
		if err := need(4); err != nil {
			return 0, err
		}
		v := int32(binary.LittleEndian.Uint32(data[pos : pos+4]))
		pos += 4
		return v, nil
	}
	readI64 := func() (int64, error) {
		if err := need(8); err != nil {
			return 0, err
		}
		v := int64(binary.LittleEndian.Uint64(data[pos : pos+8]))
		pos += 8
		return v, nil
	}
	readU64 := func() (uint64, error) {
		if err := need(8); err != nil {
			return 0, err
		}
		v := binary.LittleEndian.Uint64(data[pos : pos+8])
		pos += 8
		return v, nil
	}
	readCount := func(elemSize int) (int, error) {
		cnt, err := readU64()
		if err != nil {
			return 0, err
		}
		maxElems := uint64(len(data)-pos) / uint64(elemSize)
		if cnt > maxElems {
			return 0, fmt.Errorf("FAISS wire vector count %d exceeds remaining %d bytes (elem size %d)", cnt, len(data)-pos, elemSize)
		}
		return int(cnt), nil
	}

	// write_index_header
	if _, err := readI32(); err != nil { // d
		return hnsw.GraphTopology{}, err
	}
	if _, err := readI64(); err != nil { // ntotal
		return hnsw.GraphTopology{}, err
	}
	if _, err := readI64(); err != nil { // dummy1
		return hnsw.GraphTopology{}, err
	}
	if _, err := readI64(); err != nil { // dummy2
		return hnsw.GraphTopology{}, err
	}
	if _, err := readU8(); err != nil { // is_trained
		return hnsw.GraphTopology{}, err
	}
	metricType, err := readI32()
	if err != nil {
		return hnsw.GraphTopology{}, err
	}
	if metricType > 1 {
		if _, err := readI32(); err != nil { // metric_arg (float32)
			return hnsw.GraphTopology{}, err
		}
	}

	// write_HNSW:
	// assign_probas (double[]), cum_nneighbor_per_level (int32[]),
	// levels (int32[]), offsets (size_t/uint64[]), neighbors (int32[]),
	// entry_point (int32), max_level (int32),
	// efConstruction (int32), efSearch (int32), upper_beam (int32).
	probasCnt, err := readCount(8)
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("assign_probas: %w", err)
	}
	pos += probasCnt * 8

	cumCnt, err := readCount(4)
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("cum_nneighbor_per_level: %w", err)
	}
	cumN := make([]int32, cumCnt)
	for i := range cumN {
		cumN[i], _ = readI32()
	}

	levelsCnt, err := readCount(4)
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("levels: %w", err)
	}
	levels := make([]int32, levelsCnt)
	for i := range levels {
		levels[i], _ = readI32()
	}

	offsetsCnt, err := readCount(8)
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("offsets: %w", err)
	}
	offsets := make([]uint64, offsetsCnt)
	for i := range offsets {
		offsets[i], _ = readU64()
	}

	nbrCnt, err := readCount(4)
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("neighbors: %w", err)
	}
	neighbors := make([]int32, nbrCnt)
	for i := range neighbors {
		neighbors[i], _ = readI32()
	}

	entryPoint, err := readI32()
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("entry_point: %w", err)
	}
	maxLevel, err := readI32()
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("max_level: %w", err)
	}
	// efConstruction, efSearch, upper_beam follow in FAISS write_HNSW; tolerate
	// older/newer trailing fields cleanly as long as the topology above parsed.
	if len(data)-pos >= 12 {
		pos += 12
	}

	n := len(levels)
	if n == 0 {
		return hnsw.GraphTopology{}, fmt.Errorf("empty graph")
	}
	if n != len(embeddings) {
		return hnsw.GraphTopology{}, fmt.Errorf("node count mismatch: FAISS has %d, embeddings has %d", n, len(embeddings))
	}
	if len(offsets) < n {
		return hnsw.GraphTopology{}, fmt.Errorf("offsets length %d smaller than node count %d", len(offsets), n)
	}

	if entryPoint < 0 || int(entryPoint) >= n {
		return hnsw.GraphTopology{}, fmt.Errorf("entry point %d is not one of %d nodes", entryPoint, n)
	}

	dim := len(embeddings[0])
	nodeLevels := make([]int, n)
	allNeighbors := make([][][]int64, n)

	for i := 0; i < n; i++ {
		// FAISS stores how many levels a node is on, so its top level is one less.
		nodeLevel := int(levels[i]) - 1
		if nodeLevel < 0 || nodeLevel+1 >= len(cumN) {
			return hnsw.GraphTopology{}, fmt.Errorf("node %d is on %d levels, the index has at most %d", i, levels[i], len(cumN)-1)
		}
		nodeLevels[i] = nodeLevel
		nodeBase := offsets[i]

		perLevel := make([][]int64, nodeLevel+1)
		for l := 0; l <= nodeLevel; l++ {
			begin := nodeBase + uint64(cumN[l])
			end := nodeBase + uint64(cumN[l+1])
			if begin > end || end > uint64(len(neighbors)) {
				return hnsw.GraphTopology{}, fmt.Errorf("neighbors %d to %d of node %d are outside the list of %d", begin, end, i, len(neighbors))
			}
			var nbrs []int64
			for j := begin; j < end; j++ {
				if nbr := neighbors[j]; nbr >= 0 { // -1 is a free slot
					if int(nbr) >= n {
						return hnsw.GraphTopology{}, fmt.Errorf("node %d links to node %d of %d", i, nbr, n)
					}
					nbrs = append(nbrs, int64(nbr))
				}
			}
			perLevel[l] = nbrs
		}
		allNeighbors[i] = perLevel
	}

	return hnsw.GraphTopology{
		NumNodes:   n,
		Dimensions: dim,
		M:          m,
		MaxLevel:   int(maxLevel),
		EntryPoint: int64(entryPoint),
		NodeLevels: nodeLevels,
		Embeddings: embeddings,
		Neighbors:  allNeighbors,
	}, nil
}
