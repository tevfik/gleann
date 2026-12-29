package diskann

import "sort"

// greedySearch is the query search on the in-memory graph (Search): a beam
// search from the medoid that returns up to L nearest candidates sorted by
// distance.
//
// It always expands the closest candidate not expanded yet and stops when the
// L closest are all expanded (DiskANN's GreedySearch). Until v1.20.1 Search
// used the walk of buildCandidates, which can skip a close candidate that
// sorts in behind the position it has reached and so miss the nearest node
// (TestGreedySearchExpandsClosestCandidate). The build keeps that walk, for
// the reason given there.
func (g *VamanaGraph) greedySearch(query []float32, l int) []Candidate {
	if g.medoid < 0 || len(g.nodes) == 0 {
		return nil
	}
	if l < 1 {
		l = 1
	}

	visited := make(map[int64]bool, 4*l)
	visited[g.medoid] = true

	// beam is sorted by distance and holds at most l candidates; expanded[i]
	// belongs to beam[i].
	beam := make([]Candidate, 1, l+1)
	expanded := make([]bool, 1, l+1)
	beam[0] = Candidate{ID: g.medoid, Distance: g.distFunc(query, g.nodes[g.medoid])}

	var nIDs []int64
	for {
		next := -1
		for i := range beam {
			if !expanded[i] {
				next = i
				break
			}
		}
		if next < 0 {
			break // the l closest candidates are all expanded
		}
		expanded[next] = true
		current := beam[next].ID

		g.lockNode(current)
		nIDs = append(nIDs[:0], g.neighbors[current]...)
		g.unlockNode(current)

		for _, nID := range nIDs {
			if visited[nID] {
				continue
			}
			visited[nID] = true

			dist := g.distFunc(query, g.nodes[nID])
			if len(beam) == l && dist >= beam[l-1].Distance {
				continue // not among the l closest
			}
			// Insert in distance order, after equal distances.
			pos := sort.Search(len(beam), func(i int) bool { return beam[i].Distance > dist })
			beam = append(beam, Candidate{})
			expanded = append(expanded, false)
			copy(beam[pos+1:], beam[pos:])
			copy(expanded[pos+1:], expanded[pos:])
			beam[pos] = Candidate{ID: nID, Distance: dist}
			expanded[pos] = false
			if len(beam) > l {
				beam, expanded = beam[:l], expanded[:l]
			}
		}
	}
	return beam
}

// Search performs greedy search on the built graph.
func (g *VamanaGraph) Search(query []float32, topK, l int) []Candidate {
	if topK <= 0 {
		return nil
	}
	g.mu.RLock()
	defer g.mu.RUnlock()

	if l < topK {
		l = topK
	}
	candidates := g.greedySearch(query, l)
	if len(candidates) > topK {
		candidates = candidates[:topK]
	}
	return candidates
}

// Size returns the number of nodes.
func (g *VamanaGraph) Size() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return len(g.nodes)
}

// GetVector returns the vector for a node.
func (g *VamanaGraph) GetVector(id int64) []float32 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if id < 0 || int(id) >= len(g.nodes) {
		return nil
	}
	return g.nodes[id]
}

// AllNodeIDs returns all node IDs in insertion order.
func (g *VamanaGraph) AllNodeIDs() []int64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	ids := make([]int64, len(g.nodeOrder))
	copy(ids, g.nodeOrder)
	return ids
}
