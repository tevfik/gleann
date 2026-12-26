package hnsw

import (
	"context"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

// insertBatch is how many nodes InsertAll places at a time. It is part of what
// a build produces: another size gives another graph.
const insertBatch = 256

// InsertAll adds vectors under the IDs startID, startID+1, ... using every
// processor. The graph depends on the vectors and their order only, never on
// the number of processors or their timing.
//
// Nodes are placed in batches of insertBatch. First all nodes of a batch look
// for their neighbours at the same time, in the graph as the batches before
// left it; the earlier nodes of their own batch, which that graph lacks, are
// measured one by one. Then the links are written, each neighbour's list by one
// goroutine in the order of the new nodes.
//
// It returns early when ctx ends; the graph then holds the batches done.
func (g *Graph) InsertAll(ctx context.Context, startID int64, vectors [][]float32) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.insertAll(ctx, startID, vectors, runtime.GOMAXPROCS(0))
}

func (g *Graph) insertAll(ctx context.Context, startID int64, vectors [][]float32, workers int) error {
	workers = max(1, min(workers, insertBatch))
	scratch := make([]insertScratch, workers)
	batch := make([]*pendingNode, 0, insertBatch)
	flush := func() {
		g.insertPending(batch, scratch)
		batch = batch[:0]
	}
	for i, vec := range vectors {
		if len(batch) == insertBatch || len(batch) == 0 {
			flush()
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		id, level := startID+int64(i), g.randomLevel()
		if level > g.maxLevel || g.nodes.get(id) != nil {
			// A node that becomes the entry point, or replaces another one,
			// changes the graph under the searches of its batch.
			flush()
			g.insert(id, vec, level)
			continue
		}
		batch = append(batch, &pendingNode{node: g.newNode(id, vec, level)})
	}
	flush()
	return nil
}

// pendingNode is a node of the current batch and the neighbours found for it,
// by level.
type pendingNode struct {
	node      *Node
	neighbors [][]Candidate
}

func (g *Graph) levelMax(level int) int {
	if level == 0 {
		return g.mMax0
	}
	return g.mMax
}

// insertPending adds the nodes of a batch, none of which rises above the entry
// point. It uses one goroutine per scratch.
func (g *Graph) insertPending(batch []*pendingNode, scratch []insertScratch) {
	if len(batch) == 0 {
		return
	}
	// The nodes are in the table while the searches run, without links in
	// either direction: no search reaches them.
	for _, p := range batch {
		g.nodes.put(p.node.ID, p.node)
		g.nodeCount++
	}
	var next atomic.Int64
	parallel(scratch, func(_ int, ins *insertScratch) {
		for i := int(next.Add(1)) - 1; i < len(batch); i = int(next.Add(1)) - 1 {
			g.findNeighbors(ins, batch, i)
		}
	})
	for _, p := range batch {
		for level, neighbors := range p.neighbors {
			g.setNeighbors(p.node, level, g.levelMax(level), neighbors)
		}
	}
	parallel(scratch, func(w int, ins *insertScratch) {
		for _, p := range batch {
			for level, neighbors := range p.neighbors {
				for _, c := range neighbors {
					if uint64(c.ID)%uint64(len(scratch)) == uint64(w) {
						g.linkBack(ins, c, p.node.ID, level, g.levelMax(level))
					}
				}
			}
		}
	})
}

// parallel runs f once per scratch, each in its own goroutine.
func parallel(scratch []insertScratch, f func(w int, ins *insertScratch)) {
	if len(scratch) == 1 {
		f(0, &scratch[0])
		return
	}
	var wg sync.WaitGroup
	for w := range scratch {
		wg.Go(func() { f(w, &scratch[w]) })
	}
	wg.Wait()
}

// findNeighbors selects the neighbours of batch[i] at each of its levels. It
// reads the graph and writes only batch[i].neighbors and the scratch.
func (g *Graph) findNeighbors(ins *insertScratch, batch []*pendingNode, i int) {
	p := batch[i]
	vec, sc := p.node.Vector, &ins.search

	// The nodes before this one in the batch, closest first.
	ins.peers = ins.peers[:0]
	for _, o := range batch[:i] {
		ins.peers = append(ins.peers, peer{Candidate{ID: o.node.ID, Distance: g.vectorNodeDist(vec, o.node)}, o.node.Level})
	}
	slices.SortFunc(ins.peers, func(a, b peer) int { return byDistance(a.Candidate, b.Candidate) })

	ep := g.entryPoint
	epNode := g.nodes.get(ep)
	if g.maxLevel > p.node.Level {
		epDist := g.vectorNodeDist(vec, epNode)
		for level := g.maxLevel; level > p.node.Level; level-- {
			if level <= epNode.Level {
				ep, epNode, epDist = g.descend(sc, vec, ep, epNode, epDist, level)
			}
		}
	}
	p.neighbors = make([][]Candidate, p.node.Level+1)
	for level := p.node.Level; level >= 0; level-- {
		found := g.searchLevel(sc, vec, ep, g.efConstruction, level)
		ep = found[0].ID
		ins.merged = mergePeers(ins.merged[:0], found, ins.peers, level, g.efConstruction)
		p.neighbors[level] = slices.Clone(g.selectNeighbors(ins, ins.merged, g.m, level))
	}
}

// peer is a node of the same batch as a candidate.
type peer struct {
	Candidate
	level int
}

// mergePeers appends to dst the closest limit of the candidates found in the
// graph and the peers that reach level; both lists are sorted, and so is the
// result.
func mergePeers(dst, found []Candidate, peers []peer, level, limit int) []Candidate {
	for len(dst) < limit {
		for len(peers) > 0 && peers[0].level < level {
			peers = peers[1:]
		}
		switch {
		case len(found) == 0 && len(peers) == 0:
			return dst
		case len(peers) == 0 || len(found) > 0 && found[0].Distance <= peers[0].Distance:
			dst, found = append(dst, found[0]), found[1:]
		default:
			dst, peers = append(dst, peers[0].Candidate), peers[1:]
		}
	}
	return dst
}
