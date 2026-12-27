package backends

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"

	"github.com/tevfik/gleann/modules/flat"
	"github.com/tevfik/gleann/modules/hnsw"
	"github.com/tevfik/gleann/modules/vecmath"
	"github.com/tevfik/gleann/pkg/gleann"
)

func init() {
	gleann.RegisterBackend(flatFactory{})
	gleann.RegisterBackend(autoFactory{})
}

// flatFactory is the "flat" backend: a scan of 4-bit codes instead of a graph.
// It takes the metric, the vector type and the pruning of the HNSW settings.
type flatFactory struct{}

func (flatFactory) Name() string { return "flat" }

func (flatFactory) NewBuilder(config gleann.Config) gleann.BackendBuilder {
	return flatBuilder{flatOptions(config)}
}

func (flatFactory) NewSearcher(config gleann.Config) gleann.BackendSearcher {
	if config.MmapEnabled() {
		return &flatFileSearcher{}
	}
	return &flatSearcher{}
}

func flatOptions(config gleann.Config) flat.Options {
	return flat.Options{
		Metric:  string(config.HNSWConfig.DistanceMetric),
		Float16: config.HNSWConfig.VectorDType == hnsw.VectorDTypeF16,
		Prune:   config.HNSWConfig.PruneEmbeddings,
	}
}

type flatBuilder struct{ options flat.Options }

func (b flatBuilder) Build(ctx context.Context, embeddings [][]float32) ([]byte, error) {
	return flat.Build(ctx, embeddings, b.options)
}

// AddVectors builds the index anew, which is one pass over the vectors.
func (b flatBuilder) AddVectors(ctx context.Context, indexData []byte, embeddings [][]float32, startID int64) ([]byte, error) {
	x, err := flat.Open(indexData)
	if err != nil {
		return nil, err
	}
	if startID != int64(x.Len()) {
		return nil, fmt.Errorf("flat index: new vectors must start at ID %d, not %d", x.Len(), startID)
	}
	all := make([][]float32, x.Len(), x.Len()+len(embeddings))
	for i := range all {
		if all[i], err = x.Vector(int64(i)); err != nil {
			return nil, fmt.Errorf("flat index: %w", err)
		}
	}
	return flat.Build(ctx, append(all, embeddings...), b.options)
}

type flatSearcher struct{ x *flat.Index }

func (s *flatSearcher) Load(_ context.Context, indexData []byte, _ gleann.IndexMeta) (err error) {
	s.x, err = flat.Open(indexData)
	return err
}

func (s *flatSearcher) index() (*flat.Index, error) {
	if s.x == nil {
		return nil, fmt.Errorf("flat index not loaded")
	}
	return s.x, nil
}

func (s *flatSearcher) Search(_ context.Context, query []float32, topK int) ([]int64, []float32, error) {
	x, err := s.index()
	if err != nil {
		return nil, nil, err
	}
	return split(x.Search(query, topK))
}

func (s *flatSearcher) SearchWithRecompute(ctx context.Context, query []float32, topK int, recompute gleann.EmbeddingRecomputer) ([]int64, []float32, error) {
	x, err := s.index()
	if err != nil {
		return nil, nil, err
	}
	if x.HasVectors() || recompute == nil {
		return split(x.Search(query, topK))
	}
	return split(x.SearchComputing(ctx, query, topK, recompute))
}

func split(found []flat.Candidate, err error) ([]int64, []float32, error) {
	if err != nil {
		return nil, nil, fmt.Errorf("flat index: %w", err)
	}
	ids, distances := make([]int64, len(found)), make([]float32, len(found))
	for i, c := range found {
		ids[i], distances[i] = c.ID, c.Distance
	}
	return ids, distances, nil
}

func (s *flatSearcher) VectorDistances(_ context.Context, query []float32, ids []int64) ([]float32, error) {
	x, err := s.index()
	if err != nil {
		return nil, err
	}
	out := make([]float32, len(ids))
	for i, id := range ids {
		if out[i], err = x.Distance(query, id); err != nil {
			return nil, fmt.Errorf("flat index: %w", err)
		}
	}
	return out, nil
}

func (s *flatSearcher) ExtractVectors(_ context.Context, ids []int64) ([][]float32, error) {
	x, err := s.index()
	if err != nil {
		return nil, err
	}
	out := make([][]float32, len(ids))
	for i, id := range ids {
		if out[i], err = x.Vector(id); err != nil {
			return nil, fmt.Errorf("flat index: %w", err)
		}
	}
	return out, nil
}

func (s *flatSearcher) Close() error {
	if s.x == nil {
		return nil
	}
	x := s.x
	s.x = nil
	return x.Close()
}

// flatFileSearcher can also map the file.
type flatFileSearcher struct{ flatSearcher }

func (s *flatFileSearcher) LoadFromFile(_ context.Context, path string) (err error) {
	s.x, err = flat.OpenFile(path)
	return err
}

// autoFactory is the "auto" backend: flat for small indexes, HNSW for large
// ones. It decides anew whenever the vector file is written, so an index that
// grows changes over by itself; the file says what it is.
type autoFactory struct{}

func (autoFactory) Name() string { return "auto" }

// autoFlatMax is the number of vectors up to which "auto" builds a flat index.
// Without SIMD the scan is about 20 times slower, a walk of the graph 4 times.
func autoFlatMax() int {
	if vecmath.Enabled() {
		return 200_000
	}
	return 20_000
}

func (autoFactory) NewBuilder(config gleann.Config) gleann.BackendBuilder { return autoBuilder{config} }

type autoBuilder struct{ config gleann.Config }

func (b autoBuilder) Build(ctx context.Context, embeddings [][]float32) ([]byte, error) {
	var f gleann.BackendFactory = &hnswFactoryAdapter{}
	// A pruned HNSW index computes thousands of vectors for a search, a pruned
	// flat one some fifty, whatever its size.
	if len(embeddings) <= autoFlatMax() || b.config.HNSWConfig.PruneEmbeddings {
		f = flatFactory{}
	}
	return f.NewBuilder(b.config).Build(ctx, embeddings)
}

func (b autoBuilder) AddVectors(ctx context.Context, indexData []byte, embeddings [][]float32, startID int64) ([]byte, error) {
	return factoryOf(indexData).NewBuilder(b.config).AddVectors(ctx, indexData, embeddings, startID)
}

// factoryOf tells the backend of an index file from its first bytes.
func factoryOf(head []byte) gleann.BackendFactory {
	if len(head) >= 4 && binary.LittleEndian.Uint32(head) == flat.Magic {
		return flatFactory{}
	}
	return &hnswFactoryAdapter{}
}

func (autoFactory) NewSearcher(config gleann.Config) gleann.BackendSearcher {
	if config.MmapEnabled() {
		return &autoFileSearcher{autoSearcher{config: config}}
	}
	return &autoSearcher{config: config}
}

// autoSearcher is the searcher of whichever backend wrote the file.
type autoSearcher struct {
	config gleann.Config
	indexSearcher
}

// indexSearcher is what both backends offer.
type indexSearcher interface {
	gleann.BackendSearcher
	gleann.VectorIDScorer
	gleann.VectorExtractor
}

func (s *autoSearcher) open(head []byte) error {
	inner, ok := factoryOf(head).NewSearcher(s.config).(indexSearcher)
	if !ok {
		return fmt.Errorf("auto backend: unexpected searcher %T", inner)
	}
	s.indexSearcher = inner
	return nil
}

func (s *autoSearcher) Load(ctx context.Context, indexData []byte, meta gleann.IndexMeta) error {
	if err := s.open(indexData); err != nil {
		return err
	}
	return s.indexSearcher.Load(ctx, indexData, meta)
}

func (s *autoSearcher) Close() error {
	if s.indexSearcher == nil {
		return nil
	}
	return s.indexSearcher.Close()
}

type autoFileSearcher struct{ autoSearcher }

func (s *autoFileSearcher) LoadFromFile(ctx context.Context, path string) error {
	head := make([]byte, 4)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	_, err = io.ReadFull(f, head)
	f.Close()
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if err := s.open(head); err != nil {
		return err
	}
	m, ok := s.indexSearcher.(gleann.MmapBackendSearcher)
	if !ok {
		return fmt.Errorf("auto backend: %T cannot map a file", s.indexSearcher)
	}
	return m.LoadFromFile(ctx, path)
}
