package server

import (
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/memsync"
	"github.com/tevfik/gleann/pkg/gleann"
)

// memoryVectorsIndex is the index that mirrors the memory entities of name.
func memoryVectorsIndex(name string) string { return name + "_memory_vectors" }

// initMemorySyncer configures the VectorSyncer factory on the memoryPool so
// that Memory Engine entity writes are automatically reflected in the HNSW+BM25
// vector index. Reads config and embedder dynamically so live reloads apply.
func (s *Server) initMemorySyncer(_ gleann.Config, _ *embedding.Computer) {
	if s.memoryPool == nil {
		return
	}
	s.memoryPool.syncerFactory = func(name string) gleann.VectorSyncer {
		cfg, emb := s.cfgAndEmbedder()
		if emb == nil || cfg.EmbeddingModel == "" {
			return nil
		}
		builder, err := gleann.NewBuilder(cfg, emb)
		if err != nil {
			return nil
		}
		return memsync.NewLeannSyncer(builder, memoryVectorsIndex(name), emb)
	}
}
