//go:build cgo && faiss

package faiss

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func buildSyntheticFAISSHNSW(fourcc string, metricType int32, levels []int32, offsets []uint64, cumN []int32, neighbors []int32, entry int32, maxLevel int32) []byte {
	var buf bytes.Buffer
	buf.WriteString(fourcc)

	// write_index_header
	_ = binary.Write(&buf, binary.LittleEndian, int32(4)) // d
	_ = binary.Write(&buf, binary.LittleEndian, int64(len(levels)))
	_ = binary.Write(&buf, binary.LittleEndian, int64(0)) // dummy1
	_ = binary.Write(&buf, binary.LittleEndian, int64(0)) // dummy2
	_ = binary.Write(&buf, binary.LittleEndian, uint8(1)) // is_trained
	_ = binary.Write(&buf, binary.LittleEndian, metricType)
	if metricType > 1 {
		_ = binary.Write(&buf, binary.LittleEndian, float32(0)) // metric_arg
	}

	// assign_probas
	_ = binary.Write(&buf, binary.LittleEndian, uint64(2))
	_ = binary.Write(&buf, binary.LittleEndian, float64(0.9))
	_ = binary.Write(&buf, binary.LittleEndian, float64(0.1))

	// cum_nneighbor_per_level
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(cumN)))
	for _, v := range cumN {
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}

	// levels
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(levels)))
	for _, v := range levels {
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}

	// offsets
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(offsets)))
	for _, v := range offsets {
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}

	// neighbors
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(neighbors)))
	for _, v := range neighbors {
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}

	_ = binary.Write(&buf, binary.LittleEndian, entry)
	_ = binary.Write(&buf, binary.LittleEndian, maxLevel)
	_ = binary.Write(&buf, binary.LittleEndian, int32(40)) // efConstruction
	_ = binary.Write(&buf, binary.LittleEndian, int32(16)) // efSearch
	_ = binary.Write(&buf, binary.LittleEndian, int32(5))  // upper_beam
	return buf.Bytes()
}

func TestParseFAISSHNSWTopology_ValidAndErrors(t *testing.T) {
	// Synthetic 3-node graph: level 0 has 2 slots, level 1 has 1 slot. FAISS
	// stores the number of levels of each node: node 1 is on levels 0 and 1.
	cumN := []int32{0, 2, 3}
	levels := []int32{1, 2, 1}
	offsets := []uint64{0, 2, 5, 7}
	neighbors := []int32{
		1, 2, // node 0 L0
		0, 2, 0, // node 1 L0 + L1
		0, -1, // node 2 L0 (one empty slot)
	}
	embs := [][]float32{
		{1, 0, 0, 0},
		{0, 1, 0, 0},
		{0, 0, 1, 0},
	}

	data := buildSyntheticFAISSHNSW("IHNf", 1, levels, offsets, cumN, neighbors, 1, 1)
	topo, err := parseFAISSHNSWTopology(data, embs, 16)
	if err != nil {
		t.Fatalf("parseFAISSHNSWTopology: %v", err)
	}
	if topo.NumNodes != 3 || topo.Dimensions != 4 || topo.EntryPoint != 1 || topo.MaxLevel != 1 {
		t.Fatalf("unexpected topology header: %+v", topo)
	}
	if len(topo.Neighbors[2][0]) != 1 || topo.Neighbors[2][0][0] != 0 {
		t.Fatalf("node 2 L0 should filter -1 slot, got %v", topo.Neighbors[2][0])
	}
	if len(topo.Neighbors[1]) != 2 || len(topo.Neighbors[1][1]) != 1 || topo.Neighbors[1][1][0] != 0 {
		t.Fatalf("node 1 L1 mismatch: %v", topo.Neighbors[1])
	}

	if len(topo.Neighbors[0]) != 1 || topo.NodeLevels[0] != 0 || topo.NodeLevels[1] != 1 {
		t.Fatalf("levels %v, node 0 has %d lists; want [0 1 0] and 1", topo.NodeLevels, len(topo.Neighbors[0]))
	}

	// Damaged contents are an error, not a crash or a graph with loose ends.
	for name, damaged := range map[string][]byte{
		"entry point":  buildSyntheticFAISSHNSW("IHNf", 1, levels, offsets, cumN, neighbors, 9, 1),
		"levels":       buildSyntheticFAISSHNSW("IHNf", 1, []int32{1, 7, 1}, offsets, cumN, neighbors, 1, 1),
		"zero levels":  buildSyntheticFAISSHNSW("IHNf", 1, []int32{0, 2, 1}, offsets, cumN, neighbors, 1, 1),
		"offset":       buildSyntheticFAISSHNSW("IHNf", 1, levels, []uint64{0, 99, 5, 7}, cumN, neighbors, 1, 1),
		"huge offset":  buildSyntheticFAISSHNSW("IHNf", 1, levels, []uint64{0, 1<<64 - 1, 5, 7}, cumN, neighbors, 1, 1),
		"neighbor":     buildSyntheticFAISSHNSW("IHNf", 1, levels, offsets, cumN, []int32{1, 2, 0, 2, 0, 5, -1}, 1, 1),
		"cum neighbor": buildSyntheticFAISSHNSW("IHNf", 1, levels, offsets, []int32{0, -2, 3}, neighbors, 1, 1),
	} {
		if _, err := parseFAISSHNSWTopology(damaged, embs, 16); err == nil {
			t.Errorf("damaged %s was accepted", name)
		}
	}

	// Non-HNSW fourcc rejected.
	bad := buildSyntheticFAISSHNSW("IxFl", 1, levels, offsets, cumN, neighbors, 1, 1)
	if _, err := parseFAISSHNSWTopology(bad, embs, 16); err == nil || !strings.Contains(err.Error(), "unsupported FAISS index type") {
		t.Fatalf("expected non-HNSW error, got %v", err)
	}

	// Truncated buffer rejected.
	if _, err := parseFAISSHNSWTopology(data[:20], embs, 16); err == nil {
		t.Fatalf("expected truncated buffer error")
	}

	// Node count mismatch rejected.
	if _, err := parseFAISSHNSWTopology(data, embs[:2], 16); err == nil || !strings.Contains(err.Error(), "node count mismatch") {
		t.Fatalf("expected node count mismatch error, got %v", err)
	}
}
