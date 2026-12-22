// Package diskann implements a pure Go DiskANN (Vamana) index for
// disk-resident approximate nearest neighbor search on billion-scale datasets.
//
// Key design: graph topology + PQ codes reside in RAM (~100 bytes/vector),
// while raw embeddings live on disk (mmap) and are fetched only for final
// reranking. This gives 8-16x RAM reduction compared to in-memory HNSW.
//
// Algorithm reference: Subramanya et al., "DiskANN: Fast Accurate Billion-point
// Nearest Neighbor Search on a Single Node", NeurIPS 2019.
package diskann

import (
	"context"
	"math"
	"time"
)

// DistanceFunc computes distance between two vectors.
// Lower values = more similar.
type DistanceFunc func(a, b []float32) float32

// DistanceMetric selects the distance function.
type DistanceMetric string

const (
	DistanceL2     DistanceMetric = "l2"
	DistanceCosine DistanceMetric = "cosine"
)

// DiskANNConfig holds build and search parameters.
type DiskANNConfig struct {
	// R is the max out-degree per node (analogous to HNSW M).
	// Default: 64.
	R int `json:"r"`

	// L is the candidate list size during build (analogous to efConstruction).
	// Default: 100.
	L int `json:"l"`

	// Alpha controls the robust prune diversity parameter.
	// α=1.0 = pure distance, α>1.0 = more diversity. Default: 1.2.
	Alpha float64 `json:"alpha"`

	// PQDim is the number of PQ sub-quantizer dimensions.
	// Each sub-quantizer encodes (dims/PQDim) dimensions into 1 byte.
	// Default: 0 (auto = dims/4, clamped to [1, dims]).
	PQDim int `json:"pq_dim"`

	// PQCentroids is the number of centroids per sub-quantizer.
	// Must be ≤ 256 (stored as uint8). Default: 256.
	PQCentroids int `json:"pq_centroids"`

	// SearchL is the candidate list size during search. Default: 0 = auto,
	// scaled with the index size at search time (see ResolveSearchL). A
	// positive value is used as is.
	SearchL int `json:"search_l"`

	// SearchPQRerank is how many PQ candidates to rerank with full vectors.
	// Default: 0 = all SearchL candidates (see DefaultRerankK).
	SearchPQRerank int `json:"search_pq_rerank"`

	// DistanceMetric selects distance function. Default: "l2".
	DistanceMetric DistanceMetric `json:"distance_metric,omitempty"`

	// UseMmap enables memory-mapped search for raw vectors.
	UseMmap bool `json:"use_mmap,omitempty"`
}

// Defaults fills zero-valued fields with sensible defaults.
func (c *DiskANNConfig) Defaults(dims int) {
	if c.R <= 0 {
		c.R = 64
	}
	if c.L <= 0 {
		c.L = 100
	}
	if c.Alpha <= 0 {
		c.Alpha = 1.2
	}
	if c.PQDim <= 0 {
		target := dims / 4
		if target < 1 {
			target = 1
		}
		// Pick the largest divisor of dims <= target so dims%PQDim == 0 holds.
		chosen := 1
		for m := target; m >= 1; m-- {
			if dims > 0 && dims%m == 0 {
				chosen = m
				break
			}
		}
		c.PQDim = chosen
	}
	if c.PQDim > dims {
		c.PQDim = dims
	}
	if c.PQCentroids <= 0 || c.PQCentroids > 256 {
		c.PQCentroids = 256
	}
	// SearchL stays 0 (auto): ResolveSearchL needs the vector count, which
	// is only known once an index is loaded.
}

// Search list size scaling, see ResolveSearchL.
const (
	baseSearchL   = 100
	autoSearchLN  = 25000 // vectors up to which the base list size holds
	maxAutoSearch = 512
)

// ResolveSearchL returns the beam width to search with: a configured
// (positive) searchL as is, else baseSearchL for indexes up to 25K vectors
// and baseSearchL*sqrt(n/25K) beyond, capped at 512. A fixed 100 left
// recall@10 near 0.93 at 100K x 768 (0.968 at 128, 0.990 at 256, bench/vectordb)
// while 10K x 384 already reached 0.998.
func ResolveSearchL(configured, numVectors int) int {
	if configured > 0 {
		return configured
	}
	if numVectors <= autoSearchLN {
		return baseSearchL
	}
	l := int(math.Round(baseSearchL * math.Sqrt(float64(numVectors)/autoSearchLN)))
	return min(l, maxAutoSearch)
}

// Config is a minimal standalone config (mirrors gleann.Config pattern).
type Config struct {
	IndexDir      string        `json:"index_dir"`
	Backend       string        `json:"backend"`
	DiskANNConfig DiskANNConfig `json:"diskann_config,omitempty"`
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	return Config{
		IndexDir: ".",
		Backend:  "diskann",
		DiskANNConfig: DiskANNConfig{
			R:              64,
			L:              100,
			Alpha:          1.2,
			PQCentroids:    256,
			DistanceMetric: DistanceL2,
			UseMmap:        true,
		},
	}
}

// IndexMeta stores metadata about a built index.
type IndexMeta struct {
	Name           string    `json:"name"`
	Backend        string    `json:"backend"`
	EmbeddingModel string    `json:"embedding_model"`
	Dimensions     int       `json:"dimensions"`
	NumPassages    int       `json:"num_passages"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Version        string    `json:"version"`
}

// EmbeddingRecomputer retrieves embeddings for given IDs from storage.
type EmbeddingRecomputer func(ctx context.Context, ids []int64) ([][]float32, error)

// BackendBuilder constructs and serializes an index.
type BackendBuilder interface {
	Build(ctx context.Context, embeddings [][]float32) ([]byte, error)
	AddVectors(ctx context.Context, indexData []byte, embeddings [][]float32, startID int64) ([]byte, error)
}

// BackendSearcher loads and queries an index.
type BackendSearcher interface {
	Load(ctx context.Context, indexData []byte, meta IndexMeta) error
	Search(ctx context.Context, query []float32, topK int) ([]int64, []float32, error)
	SearchWithRecompute(ctx context.Context, query []float32, topK int, recompute EmbeddingRecomputer) ([]int64, []float32, error)
	Close() error
}

// Candidate is a (id, distance) pair.
type Candidate struct {
	ID       int64
	Distance float32
}
