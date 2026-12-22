package indexing

import (
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"
)

// setChunkTokens gives a new index a chunk limit in tokens when its embedding
// model reads a short input only and the user chose no chunk size. The default
// size is in words: at 512 words a third or more of the document chunks are
// longer than such a model reads, and vector search cannot find their ends.
func setChunkTokens(cc *gleann.ChunkConfig, model string, emb gleann.EmbeddingComputer) {
	cc.MaxTokens = 0
	if !cc.DefaultSize() {
		return
	}
	if emb != nil {
		model = emb.ModelName()
	}
	if limit, ok := embedding.ShortTokenLimit(model); ok {
		cc.MaxTokens = embedding.ChunkTokens(limit)
	}
}

// useRecordedChunks makes a sync cut files the way the index was built. A
// chunk size the user chose for this run or in config.json wins.
func useRecordedChunks(cc *gleann.ChunkConfig, meta *gleann.IndexMeta) {
	cc.MaxTokens = 0
	if !cc.DefaultSize() || meta.ChunkSize <= 0 {
		return
	}
	cc.ChunkSize, cc.MaxTokens = meta.ChunkSize, meta.ChunkMaxTokens
	if meta.ChunkOverlap != nil && !cc.OverlapSet {
		cc.ChunkOverlap = *meta.ChunkOverlap
	}
}
