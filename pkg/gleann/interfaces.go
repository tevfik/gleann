package gleann

import (
	"context"

	"github.com/tevfik/gleann/modules/chunking"
)

// BackendBuilder is the interface that backend builders must implement.
// It mirrors Python LEANN's BackendBuilder ABC.
type BackendBuilder interface {
	// Build constructs the index from the given embeddings and returns
	// the serialized index data.
	Build(ctx context.Context, embeddings [][]float32) ([]byte, error)

	// AddVectors adds new vectors to an existing index.
	AddVectors(ctx context.Context, indexData []byte, embeddings [][]float32, startID int64) ([]byte, error)
}

// BackendSearcher is the interface that backend searchers must implement.
// It mirrors Python LEANN's BackendSearcher ABC.
type BackendSearcher interface {
	// Load loads the index from serialized data.
	Load(ctx context.Context, indexData []byte, meta IndexMeta) error

	// Search performs a vector search and returns (ids, distances).
	Search(ctx context.Context, query []float32, topK int) ([]int64, []float32, error)

	// SearchWithRecompute performs search with on-the-fly embedding recomputation.
	// This is LEANN's core innovation — instead of storing all embeddings,
	// only recompute those needed during the graph traversal.
	SearchWithRecompute(ctx context.Context, query []float32, topK int, recompute EmbeddingRecomputer) ([]int64, []float32, error)

	// Close releases any resources held by the searcher.
	Close() error
}

// MmapBackendSearcher is an optional interface for searchers that support
// zero-copy memory mapping directly from a file path.
type MmapBackendSearcher interface {
	BackendSearcher

	// LoadFromFile memory maps the index file directly, avoiding loading bytes into RAM.
	LoadFromFile(ctx context.Context, path string) error
}

// VectorIDScorer is an optional interface for backends that can compute the
// distance from a query vector to explicit passage IDs (vector slots) without a
// top-k retrieval. Filtered search uses it to score a SQL pre-selected set
// directly when the widen-until-k loop cannot fill k (WP-2.5). Backends that
// prune embeddings or memory-map them cannot answer it and return an error, so
// the caller falls back to lexical scoring.
type VectorIDScorer interface {
	VectorDistances(ctx context.Context, query []float32, ids []int64) ([]float32, error)
}

// VectorExtractor is an optional interface for backends that still hold the
// stored vectors of an index they loaded: a merge or compaction rebuilds the
// main vector file from them without embedding a single text (RFC 005
// section 3.4). A backend that pruned its embeddings or cannot read them back
// returns an error, and the update then takes the full re-embedding path.
type VectorExtractor interface {
	ExtractVectors(ctx context.Context, ids []int64) ([][]float32, error)
}

// EmbeddingRecomputer is a function that recomputes embeddings for given passage IDs.
// This is the core of LEANN's storage optimization — embeddings are not stored
// but recomputed on-demand during search.
type EmbeddingRecomputer func(ctx context.Context, ids []int64) ([][]float32, error)

// BackendFactory creates BackendBuilder and BackendSearcher instances.
type BackendFactory interface {
	// Name returns the backend name (e.g., "hnsw", "ivf").
	Name() string

	// NewBuilder creates a new BackendBuilder with the given config.
	NewBuilder(config Config) BackendBuilder

	// NewSearcher creates a new BackendSearcher with the given config.
	NewSearcher(config Config) BackendSearcher
}

// EmbeddingComputer computes embeddings for text passages.
type EmbeddingComputer interface {
	// Compute computes embeddings for the given texts.
	Compute(ctx context.Context, texts []string) ([][]float32, error)

	// ComputeSingle computes embedding for a single text.
	ComputeSingle(ctx context.Context, text string) ([]float32, error)

	// Dimensions returns the embedding dimensions.
	Dimensions() int

	// ModelName returns the model name.
	ModelName() string
}

// EmbedderResolver dynamically resolves or instantiates an EmbeddingComputer
// for a specified model path/name and dimension.
type EmbedderResolver interface {
	ResolveEmbedder(ctx context.Context, modelName string, dims int) (EmbeddingComputer, error)
}

// EmbedderResolverFunc allows using a plain function as an EmbedderResolver.
type EmbedderResolverFunc func(ctx context.Context, modelName string, dims int) (EmbeddingComputer, error)

// ResolveEmbedder implements EmbedderResolver.
func (f EmbedderResolverFunc) ResolveEmbedder(ctx context.Context, modelName string, dims int) (EmbeddingComputer, error) {
	return f(ctx, modelName, dims)
}

// EmbeddingServer manages an in-process embedding computation service.
// In Python LEANN, this is done via ZMQ subprocess.
// In gleann-go, this is done via goroutines and channels.
type EmbeddingServer interface {
	// Start starts the embedding server.
	Start(ctx context.Context) error

	// Stop stops the embedding server.
	Stop() error

	// ComputeEmbeddings sends a request to compute embeddings for given IDs.
	ComputeEmbeddings(ctx context.Context, ids []int64) ([][]float32, error)

	// IsRunning returns whether the server is running.
	IsRunning() bool
}

// Chunker splits text into smaller chunks for indexing.
type Chunker interface {
	// Chunk splits the given text into chunks.
	Chunk(text string) []string

	ChunkWithMetadata(text string, metadata map[string]any) []chunking.Chunk
}

// Scorer provides scoring for search results (e.g., BM25).
type Scorer interface {
	// Score scores the query against the given passages.
	Score(query string, passages []Passage) []float32

	// AddDocuments adds documents to the scorer's index.
	AddDocuments(passages []Passage)
}

// TopKScorer is an optional interface for scorers that support querying top K directly across all indexed documents.
type TopKScorer interface {
	Scorer
	TopK(query string, k int) ([]int64, []float32)
}

// PersistedScorer is a scorer whose index lives on disk rather than in RAM.
// Searcher.Load skips the passage scan and AddDocuments build for it (the
// index is already persisted), and MaxBM25Passages does not apply. This is the
// seam the persisted FTS5 lexical leg uses (RFC 003 sections 3.1 and 8 step 3).
type PersistedScorer interface {
	Scorer
	Persisted() bool
}

// Reranker re-scores search results using a cross-encoder or similar model
// for higher-quality ranking than bi-encoder embeddings alone.
type Reranker interface {
	// Rerank takes a query and candidate results, returns them re-scored.
	// The returned results are sorted by the new score (descending).
	Rerank(ctx context.Context, query string, results []SearchResult, topN int) ([]SearchResult, error)
}

// Callee holds a single symbol FQN returned from a graph traversal.
type Callee struct {
	FQN    string `json:"fqn"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	File   string `json:"file,omitempty"`
	Line   int64  `json:"line,omitempty"`
	IsTest bool   `json:"is_test,omitempty"`
}

// SymbolInfo holds detailed information for a symbol.
type SymbolInfo struct {
	FQN    string  `json:"fqn"`
	Kind   string  `json:"kind"`
	File   string  `json:"file"`
	Name   string  `json:"name"`
	Line   int64   `json:"line"`
	Weight float64 `json:"weight"`
	IsTest bool    `json:"is_test,omitempty"`
}

// ImpactResult holds the blast radius analysis for a symbol change.
type ImpactResult struct {
	Symbol            string   `json:"symbol"`                 // The symbol being changed
	DirectCallers     []string `json:"direct_callers"`         // Symbols that directly call this (production)
	TestCallers       []string `json:"test_callers,omitempty"` // Test symbols that call this
	TransitiveCallers []string `json:"transitive_callers"`     // Symbols reachable via transitive callers
	AffectedFiles     []string `json:"affected_files"`         // Files containing affected symbols
	Depth             int      `json:"depth"`                  // Max traversal depth used
}

// GraphEdge represents a single edge in a graph traversal result.
type GraphEdge struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Relation   string `json:"relation"`    // CALLS, IMPLEMENTS, REFERENCES
	TargetKind string `json:"target_kind"` // function, method, type, etc.
	Confidence string `json:"confidence"`  // extracted, inferred, ambiguous
}

// PathStep represents one hop in a shortest-path result.
type PathStep struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"`
}

// GraphStats holds basic graph statistics.
type GraphStats struct {
	Files           int `json:"files"`
	Symbols         int `json:"symbols"`
	CallEdges       int `json:"call_edges"`
	DeclareEdges    int `json:"declare_edges"`
	ImplementsEdges int `json:"implements_edges"`
	// Health reports how the graph was built (extractor version, resolver
	// mode, tree-sitter, build time, dirty files, edges by confidence). It is
	// optional: Stats() leaves it nil (it stays counters-only), and health-
	// aware callers fetch the record (graphstore.GraphHealth) and set it. A
	// legacy graph without a record yields a non-nil, stale record.
	Health *GraphHealth `json:"health,omitempty"`
}

// DocumentHeadingItem represents a heading node in a document table of contents.
type DocumentHeadingItem struct {
	ID       string                `json:"id"`
	Title    string                `json:"title"`
	Level    int                   `json:"level"`
	Summary  string                `json:"summary,omitempty"`
	Tokens   int                   `json:"tokens,omitempty"`
	Children []DocumentHeadingItem `json:"children,omitempty"`
}

// DocumentTOCInfo represents hierarchical table of contents and metadata for a document.
type DocumentTOCInfo struct {
	VPath      string                `json:"vpath"`
	RPath      string                `json:"rpath,omitempty"`
	Title      string                `json:"title"`
	Summary    string                `json:"summary,omitempty"`
	Folder     string                `json:"folder,omitempty"`
	Headings   []DocumentHeadingItem `json:"headings"`
	TotalNodes int                   `json:"total_nodes"`
}

// Direction selects which side of the CALLS graph a resolved seed symbol sits on.
// The values mirror graphstore.Direction; DirectionBoth is the query-side union
// used by surfaces that answer callers and callees together (MCP neighbors).
const (
	DirectionCallees = 0
	DirectionCallers = 1
	DirectionBoth    = 2
)

// GraphDB represents a graph database backend capable of querying AST and document relationships.
type GraphDB interface {
	Callees(callerFQN string) ([]Callee, error)
	Callers(calleeFQN string) ([]Callee, error)
	SymbolsInFile(filePath string) ([]Callee, error)
	DocumentSymbols(docPath string) ([]SymbolInfo, error)
	DocumentContext(vpath string) (*DocumentContextData, error)
	DocumentTOC(vpath string) (*DocumentTOCInfo, error)
	ListDocuments() ([]DocumentTOCInfo, error)
	FullDocument(vpath string) (string, error)
	Impact(fqn string, maxDepth int) (*ImpactResult, error)
	Neighbors(fqn string, maxDepth int) ([]GraphEdge, error)
	ShortestPath(fromFQN, toFQN string) ([]PathStep, error)
	SymbolSearch(pattern string) ([]Callee, error)
	Stats() (*GraphStats, error)
	Close()
}

// SectionContextQuerier is an optional extension of GraphDB implemented by
// backends that resolve a passage's section location from doc_nodes.
type SectionContextQuerier interface {
	SectionContextForPassage(source, sectionID, sectionNodeID string) (*SectionContext, error)
}

// SymbolDocRef identifies a document chunk that explains a code symbol via the
// document-code graph (EXPLAINS).
type SymbolDocRef struct {
	RPath   string `json:"rpath"`
	Title   string `json:"title,omitempty"`
	ChunkID string `json:"chunk_id"`
	Snippet string `json:"snippet,omitempty"`
}

// SymbolDocQuerier is an optional extension of GraphDB implemented by graph
// backends that support reverse lookup from a symbol FQN to the document chunks
// explaining it.
type SymbolDocQuerier interface {
	SymbolDocuments(fqn string) ([]SymbolDocRef, error)
}

// MemoryService provides the core operations of gleann's generic Knowledge Graph API:
// bulk injection (upsert), entity deletion, edge deletion, and sub-graph traversal.
type MemoryService interface {
	InjectEntities(ctx context.Context, payload GraphInjectionPayload) error
	DeleteEntity(ctx context.Context, id string) error
	DeleteEdge(ctx context.Context, fromID, toID, relationType string) error
	Traverse(ctx context.Context, startID string, depth int) ([]MemoryGraphNode, []MemoryGraphEdge, error)
}

// VectorSyncer abstracts vector-index write operations for the Memory Engine.
type VectorSyncer interface {
	AddContent(ctx context.Context, nodeID, content string, attrs map[string]any) error
	DeleteContent(ctx context.Context, nodeID string) error
}

// VectorContent is one entity for VectorBatchSyncer.AddContents.
type VectorContent struct {
	NodeID  string
	Content string
	Attrs   map[string]any
}

// VectorBatchSyncer is an optional extension of VectorSyncer: a syncer that
// writes several entities in ONE index publication. The Memory Engine calls it
// once per inject request when the configured syncer implements it (RFC 005:
// each publication bumps vector_generation, so one per entity makes every
// cached searcher reload the delta) and falls back to AddContent per entity
// otherwise, so existing VectorSyncer implementations keep working.
type VectorBatchSyncer interface {
	AddContents(ctx context.Context, contents []VectorContent) error
}
