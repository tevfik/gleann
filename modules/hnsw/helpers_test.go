package hnsw

import "slices"

// removeVector sets a node's vector to nil (for embedding pruning).
func (g *Graph) removeVector(id int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if node := g.nodes.get(id); node != nil {
		node.Vector = nil
		node.VectorF16 = nil
		g.nbrDistOK = false
	}
}

// storedEmbedding tries to retrieve a stored embedding for an external ID.
func (mg *MmapGraph) storedEmbedding(externalID int64) []float32 {
	idx := mg.internalIndex(externalID)
	if idx < 0 || idx >= int64(len(mg.storedPos)) || mg.storedPos[idx] == 0 || mg.Dimensions == 0 {
		return nil
	}
	pos := mg.storedPos[idx]
	raw := mg.data[pos : pos+int64(mg.Dimensions*mg.bytesPerElement())]
	if mg.VectorDType == VectorDTypeF16 {
		return Float16SliceToFloat32(asUint16s(raw))
	}
	return slices.Clone(asFloat32s(raw))
}

// NewGraphWithDistance creates a new HNSW graph with a custom distance function.
// If distFunc is nil, L2 squared distance is used.
func NewGraphWithDistance(m, efConstruction, dimensions int, distFunc DistanceFunc) *Graph {
	return NewGraphWithOptions(m, efConstruction, dimensions, distFunc, true)
}

// removeNode drops a node from the node table and leaves the edges that point
// at it behind; every traversal skips an ID without a node. No index path
// removes nodes (deleted passages are tombstones outside the graph, RFC 005):
// the tests use it to model a table that lost entries. Whatever removes a
// node has to come through here, because the distances kept next to the
// neighbour lists assume that every listed neighbour exists.
//
// It is a test helper and must be called with the write lock held or before
// the graph is shared.
func (g *Graph) removeNode(id int64) {
	if g.nodes.get(id) != nil {
		g.nodes.remove(id)
		g.nodeCount--
	}
	g.nbrDistOK = false
}

// remove drops the node with the given ID, if there is one. Edges that point
// at it stay behind: every traversal skips an ID without a node.
func (s *nodeStore) remove(id int64) {
	if uint64(id) < uint64(len(s.dense)) {
		if s.dense[id] != nil {
			s.dense[id] = nil
			s.count--
		}
		return
	}
	if _, ok := s.sparse[id]; ok {
		delete(s.sparse, id)
		s.count--
	}
}
