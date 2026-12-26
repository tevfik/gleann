package hnsw

import (
	"context"
	"fmt"
	"slices"
	"sync"
)

// MmapSearcher implements BackendSearcher directly on a memory-mapped graph.
type MmapSearcher struct {
	config    Config
	mmapGraph *MmapGraph
	mu        sync.RWMutex

	// searchPool holds the *searchScratch of finished searches, see Graph.
	searchPool sync.Pool
}

func (s *MmapSearcher) Load(ctx context.Context, indexData []byte, meta IndexMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	mg, err := OpenMmapGraphFromData(indexData)
	if err != nil {
		return err
	}
	if s.mmapGraph != nil {
		_ = s.mmapGraph.Close()
	}
	s.mmapGraph = mg
	return nil
}

// LoadFromFile allows mmapping the index directly bypassing bytes parameter.
func (s *MmapSearcher) LoadFromFile(ctx context.Context, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	mg, err := OpenMmapGraph(path)
	if err != nil {
		return err
	}
	if s.mmapGraph != nil {
		_ = s.mmapGraph.Close()
	}
	s.mmapGraph = mg
	return nil
}

func (s *MmapSearcher) Search(ctx context.Context, query []float32, topK int) ([]int64, []float32, error) {
	// Search using stored embeddings (when stored, e.g. keepFraction=1.0 or unpruned).
	return s.SearchWithRecompute(ctx, query, topK, func(ctx context.Context, ids []int64) ([][]float32, error) {
		return make([][]float32, len(ids)), nil
	})
}

// VectorDistances computes the distance from the query vector to each of the
// given passage IDs using the memory-mapped stored embeddings on the fly.
func (s *MmapSearcher) VectorDistances(ctx context.Context, query []float32, ids []int64) ([]float32, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.mmapGraph == nil {
		return nil, fmt.Errorf("no index loaded")
	}
	if len(query) != s.mmapGraph.Dimensions {
		return nil, fmt.Errorf("query has %d dimensions, index has %d", len(query), s.mmapGraph.Dimensions)
	}
	metric := s.config.HNSWConfig.DistanceMetric
	out := make([]float32, len(ids))
	for i, id := range ids {
		dist, ok := s.mmapGraph.DistanceToStoredEmbedding(query, id, metric)
		if !ok {
			return nil, fmt.Errorf("hnsw: passage %d has pruned embeddings", id)
		}
		out[i] = dist
	}
	return out, nil
}

func (s *MmapSearcher) SearchWithRecompute(ctx context.Context, query []float32, topK int, recompute EmbeddingRecomputer) ([]int64, []float32, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.mmapGraph == nil {
		return nil, nil, fmt.Errorf("mmap graph not loaded")
	}

	distFunc := GetDistanceFunc(string(s.config.HNSWConfig.DistanceMetric))
	ef := s.config.HNSWConfig.EfSearch
	if ef <= 0 {
		ef = 128
	}
	if ef < topK {
		ef = topK
	}

	// Embedding failures are recorded and returned: skipping the node would
	// give a silently degraded result (E-04).
	var recomputeErr error
	recomputeBatch := func(ids []int64) [][]float32 {
		if recomputeErr != nil {
			return make([][]float32, len(ids))
		}
		vecs, err := recompute(ctx, ids)
		if err == nil && len(vecs) != len(ids) {
			err = fmt.Errorf("embedder returned %d vectors for %d nodes", len(vecs), len(ids))
		}
		if err != nil {
			recomputeErr = fmt.Errorf("recompute embeddings: %w", err)
			return make([][]float32, len(ids))
		}
		return vecs
	}

	candidates := s.searchZeroCopy(query, topK, ef, distFunc, recomputeBatch)
	if recomputeErr != nil {
		return nil, nil, recomputeErr
	}

	ids := make([]int64, len(candidates))
	distances := make([]float32, len(candidates))
	for i, c := range candidates {
		// Convert internal index to external ID!
		ids[i] = s.mmapGraph.GetExternalID(c.ID)
		distances[i] = c.Distance
	}

	return ids, distances, nil
}

// searchZeroCopy is Graph.Search on the mapped file. Nodes are internal
// indices. Stored vectors are measured in place; the others are recomputed, all
// missing neighbours of a step in one call, and kept for this search.
func (s *MmapSearcher) searchZeroCopy(query []float32, topK, ef int, distFunc DistanceFunc, recompute func([]int64) [][]float32) []Candidate {
	mg := s.mmapGraph
	epIdx := mg.internalIndex(mg.EntryPoint)
	if epIdx < 0 {
		return nil
	}

	sc, _ := s.searchPool.Get().(*searchScratch)
	if sc == nil {
		sc = new(searchScratch)
	}
	defer s.searchPool.Put(sc)

	metric := storedMetric(s.config.HNSWConfig.DistanceMetric)
	var recomputed map[int64][]float32
	distanceTo := func(idx int64) (float32, bool) {
		if dist, ok := mg.storedDistance(query, idx, metric); ok {
			return dist, true
		}
		vec, ok := recomputed[idx]
		if !ok {
			return 0, false
		}
		return distFunc(query, vec), true
	}
	// fetch recomputes the nodes of idxs that are neither stored nor known.
	fetch := func(idxs []int64) {
		var missing, extIDs []int64
		for _, idx := range idxs {
			if mg.storedPos[idx] != 0 && len(query) == mg.Dimensions {
				continue
			}
			if _, ok := recomputed[idx]; ok {
				continue
			}
			missing = append(missing, idx)
			extIDs = append(extIDs, mg.GetExternalID(idx))
		}
		if len(missing) == 0 {
			return
		}
		vecs := recompute(extIDs)
		if recomputed == nil {
			recomputed = make(map[int64][]float32, len(missing))
		}
		for i, idx := range missing {
			if vecs[i] != nil {
				recomputed[idx] = vecs[i]
			}
		}
	}

	fetch([]int64{epIdx})
	epDist, ok := distanceTo(epIdx)

	// Traverse top down
	for lc := mg.MaxLevel; ok && lc > 0; lc-- {
		if lc > mg.GetNodeLevel(epIdx) {
			continue
		}
		for changed := true; changed; {
			changed = false
			sc.freshIDs = mg.appendNeighbors(sc.freshIDs[:0], epIdx, lc)
			fetch(sc.freshIDs)
			for _, nIdx := range sc.freshIDs {
				if nDist, ok := distanceTo(nIdx); ok && nDist < epDist {
					epIdx, epDist, changed = nIdx, nDist, true
				}
			}
		}
	}
	if !ok {
		return nil
	}

	// Search level 0
	visited := &sc.visited
	visited.reset(int(mg.numIDs))
	visited.visit(epIdx)

	candidates, results := &sc.candidates, &sc.results
	candidates.items = append(candidates.items[:0], Candidate{ID: epIdx, Distance: epDist})
	candidates.isMin = true
	results.items = append(results.items[:0], Candidate{ID: epIdx, Distance: epDist})
	results.isMin = false

	for candidates.Len() > 0 {
		current := candidates.Pop()
		if results.Len() >= ef && current.Distance > results.Peek().Distance {
			break
		}

		// Keep the neighbours not seen yet, over the list they came from.
		fresh := mg.appendNeighbors(sc.freshIDs[:0], current.ID, 0)
		sc.freshIDs = fresh
		n := 0
		for _, nIdx := range fresh {
			if !visited.visit(nIdx) {
				fresh[n] = nIdx
				n++
			}
		}
		fresh = fresh[:n]
		fetch(fresh)

		for i, nIdx := range fresh {
			if j := i + prefetchAhead; j < len(fresh) {
				mg.prefetchStored(fresh[j])
			}
			dist, ok := distanceTo(nIdx)
			if !ok {
				continue
			}
			if results.Len() < ef || dist < results.Peek().Distance {
				candidates.Push(Candidate{ID: nIdx, Distance: dist})
				results.Push(Candidate{ID: nIdx, Distance: dist})
				if results.Len() > ef {
					results.Pop()
				}
			}
		}
	}

	slices.SortFunc(results.items, byDistance)
	return slices.Clone(results.items[:min(topK, results.Len())])
}

func (s *MmapSearcher) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mmapGraph != nil {
		err := s.mmapGraph.Close()
		s.mmapGraph = nil
		return err
	}
	return nil
}
