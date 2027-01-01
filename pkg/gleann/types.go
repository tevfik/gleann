// Package gleann provides a lightweight vector database with graph-based
// selective recomputation for dimension-dependent storage reduction (up to
// ~88% with full pruning at 768d; ~78% at 384d) compared to traditional
// vector databases.
package gleann

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// Default host/address constants used across the codebase.
const (
	DefaultOllamaHost   = "http://localhost:11434"
	DefaultServerAddr   = "127.0.0.1:8081"
	DefaultLlamaCPPHost = "http://localhost:8787"
)

// GraphContextInfo holds graph-derived context for a search result.
// When graph-augmented search is enabled, each result is enriched with
// symbols declared in the same file and their caller/callee relationships.
type GraphContextInfo struct {
	// Symbols declared in the same source file as the search result.
	Symbols []SymbolNeighbors `json:"symbols,omitempty"`
	// DocumentContext holds Folder, Document Name, Summary, etc.
	DocumentContext *DocumentContextData `json:"document_context,omitempty"`
	// SectionContext is the chunk-specific document location.
	SectionContext *SectionContext `json:"section_context,omitempty"`
	// RelatedSections are document sections that explain this file/symbol
	// (max 1-2, with their locator), from doc_explains.
	RelatedSections []SymbolDocRef `json:"related_sections,omitempty"`
}

// SectionContext is the document-graph location and locator of one passage's
// section. The structural fields come from doc_nodes; the locator fields
// identify the passage itself.
type SectionContext struct {
	Source      string `json:"source"`
	SectionID   string `json:"section_id,omitempty"`
	SectionPath string `json:"section_path,omitempty"`
	ChunkNo     int    `json:"chunk_no,omitempty"`
	PassagePID  string `json:"passage_pid,omitempty"`
	NodeID      string `json:"node_id,omitempty"`
	Title       string `json:"title,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Breadcrumb  string `json:"breadcrumb,omitempty"`
	Level       int    `json:"level,omitempty"`
	StartChar   int64  `json:"start_char,omitempty"`
	EndChar     int64  `json:"end_char,omitempty"`
}

// DocumentContextData holds hierarchical graph metadata about a document.
type DocumentContextData struct {
	VPath      string   `json:"vpath"`
	RPath      string   `json:"rpath"`
	Name       string   `json:"name"`
	Summary    string   `json:"summary"`
	FolderName string   `json:"folder_name,omitempty"`
	Breadcrumb string   `json:"breadcrumb,omitempty"`
	Headings   []string `json:"headings,omitempty"`
}

// SymbolNeighbors holds a symbol and its direct callers/callees from the code graph.
type SymbolNeighbors struct {
	FQN     string   `json:"fqn"`
	Kind    string   `json:"kind"`
	Callers []string `json:"callers,omitempty"`
	Callees []string `json:"callees,omitempty"`
}

// SearchResult represents a single search result with score and metadata.
type SearchResult struct {
	ID           int64             `json:"id"`
	Text         string            `json:"text"`
	Score        float32           `json:"score"`
	Metadata     map[string]any    `json:"metadata,omitempty"`
	GraphContext *GraphContextInfo `json:"graph_context,omitempty"`
	// The raw relevance behind Score, which is relative to the index (a fusion of ranks): the vector distance (lower
	// is closer; comparable between indexes of one embedding model) and the BM25 score, when the search had them.
	// FuseAcrossIndexes ranks the results of several indexes together by them.
	VectorDistance *float32 `json:"vector_distance,omitempty"`
	BM25Score      *float32 `json:"bm25_score,omitempty"`
	// Reranked is set when Score comes from a cross-encoder. Such scores are
	// comparable between indexes, so FuseAcrossIndexes keeps them.
	Reranked bool `json:"reranked,omitempty"`
	// Copies is how many further passages have the same text. They are left out
	// of the results; AlsoIn names their files, up to ten.
	Copies int      `json:"copies,omitempty"`
	AlsoIn []string `json:"also_in,omitempty"`
	// SimilarIn names up to ten files with another version of this passage:
	// nearly the same text, left out of the results.
	SimilarIn []string `json:"similar_in,omitempty"`

	// pid is the stable passage identity (format 2 only), kept unexported so
	// equal-score results can be ordered by it without changing the API
	// output (RFC 003 section 3.4, IDX-06).
	pid string
	// demoted: a test or vendored passage, ranked lower on purpose.
	demoted bool
	// keywords: found by a query whose words all occur in few passages (queryFusion).
	keywords bool
	// words: what the words of the query are worth in this result (fillWords).
	words *resultWords
	// tableRow is how much of the query one row of this table holds (rankTables).
	tableRow float32
	// table is the whole table that this is a part of (noteWholeTables).
	table *wholeTable
	// wholeName: this is a contact whose whole name the query holds (rankTables).
	wholeName bool
	// dated: this one was placed by the date of its document, which holds this part of
	// the words of the query (inOrder).
	dated *float64
	// place is the place among the items that RankAcrossIndexes ranks.
	place int
}

// Item represents a text item to be indexed.
type Item struct {
	Text     string         `json:"text"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// Passage represents a stored text passage with its offset information.
type Passage struct {
	ID       int64          `json:"id"`
	Text     string         `json:"text"`
	Metadata map[string]any `json:"metadata,omitempty"`
	// PID is the stable passage identity of a format-2 index (RFC 003 section
	// 3.4); empty for format 1. Equal-score results are ordered by it.
	PID string `json:"pid,omitempty"`
}

// IndexMeta stores metadata about a built index.
type IndexMeta struct {
	Name           string            `json:"name"`
	Backend        string            `json:"backend"`
	EmbeddingModel string            `json:"embedding_model"`
	Dimensions     int               `json:"dimensions"`
	NumPassages    int               `json:"num_passages"`
	SourceDir      string            `json:"source_dir,omitempty"`
	AutoWatch      bool              `json:"auto_watch,omitempty"`
	Mode           string            `json:"mode,omitempty"` // file kinds of a build with a mode: "code" or "docs" (empty: all)
	Tags           []string          `json:"tags,omitempty"`
	Description    string            `json:"description,omitempty"`
	MCPExposed     *bool             `json:"mcp_exposed,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	Version        string            `json:"version"`
	GleannVersion  string            `json:"gleann_version,omitempty"`
	PluginVersions map[string]string `json:"plugin_versions,omitempty"`

	// Text put before passages and queries when they were embedded (EmbeddingPrefixes); searches and updates of
	// the index use these. Empty for indexes built before prefixes were recorded.
	PassagePrefix string `json:"passage_prefix,omitempty"`
	QueryPrefix   string `json:"query_prefix,omitempty"`
	// NamesEmbedded: the vectors of documents were computed with the name of the file before the text
	// (store.PassageName). Updates of an index built without them go on without.
	NamesEmbedded bool `json:"names_embedded,omitempty"`

	// Dated: every passage has the date of its document (MetaDate), if one is known, so searches can be limited to a
	// time and ordered by it. An index built before passages had dates has it only for the files that were indexed since.
	Dated bool `json:"dated,omitempty"`

	// EmbeddingEngine is the embedding provider that computed the vectors ("eif", "llamacpp", "openai", "ollama",
	// ...). Two engines running the same model do not always produce the same vector space, so an incremental
	// sync that adds passages with an engine of another family (EngineFamily) warns; searching does not. Empty for
	// indexes built before it was recorded: no warning.
	EmbeddingEngine string `json:"embedding_engine,omitempty"`
	// EmbeddingEngineRev tags numerics of that engine for the index's model that changed over releases (GemmaDenseRev),
	// so an index built with older numerics can be told from one built with the current ones. Empty otherwise.
	EmbeddingEngineRev string `json:"embedding_engine_rev,omitempty"`

	// Staged / Two-phase indexing status
	LexicalOnly    bool `json:"lexical_only,omitempty"`
	VectorReady    bool `json:"vector_ready,omitempty"`
	SignaturesOnly bool `json:"signatures_only,omitempty"`

	// ChunkSize, ChunkOverlap and ChunkMaxTokens are the ChunkConfig the sources were cut with, so that a sync cuts
	// changed files the same way. All absent in an index of an earlier release: a sync then follows the
	// configuration and cuts by words.
	ChunkSize      int  `json:"chunk_size,omitempty"`
	ChunkOverlap   *int `json:"chunk_overlap,omitempty"`
	ChunkMaxTokens int  `json:"chunk_max_tokens,omitempty"`

	// StoreFormat is the passage-store format of the index (RFC 003 section
	// 6.3): absent or 1 = bbolt, 2 = the SQLite record store <name>.db. It is
	// also stored in the database's own meta table; doctor cross-checks the
	// field against the files on disk.
	StoreFormat int `json:"store_format,omitempty"`

	// VectorGeneration mirrors the store's vector_generation meta key after
	// each vector publication (RFC 003 section 3.4). doctor cross-checks the
	// two: a mismatch means a crash landed between the publication's database
	// commit and this metadata write, and a repair republishes the vectors.
	VectorGeneration int `json:"vector_generation,omitempty"`

	// VectorSlots mirrors the store's vector_slots meta key: the high-water
	// mark of the vec_slot space (RFC 005 section 3.1). Slots below it that no
	// passage holds are dead; a slot is never reused. VectorMainGeneration
	// mirrors vector_main_generation, which changes only when the main vector
	// file is replaced (readers re-map it only then).
	VectorSlots          int64 `json:"vector_slots,omitempty"`
	VectorMainGeneration int   `json:"vector_main_generation,omitempty"`

	// VectorDType records the storage data type of stored embeddings ("f32" or "f16").
	VectorDType string `json:"vector_dtype,omitempty"`

	// HasGraph is true when the index's SQLite database holds a code graph
	// (or document hierarchy). It lets a sync tell "this index never had a
	// graph" from "the database that held the graph was lost" after
	// <name>.db disappeared, so the graph can be rebuilt from the sources.
	HasGraph bool `json:"has_graph,omitempty"`
}

// CurrentVersion is optionally set by the entrypoint (e.g. cmd/gleann/main.go).
var CurrentVersion = "dev"

// readBuildInfo is debug.ReadBuildInfo; tests replace it to exercise the
// module-version and VCS-revision fallbacks of GetGleannVersion.
var readBuildInfo = debug.ReadBuildInfo

// GetGleannVersion returns CurrentVersion or reads VCS build info.
func GetGleannVersion() string {
	if CurrentVersion != "" && CurrentVersion != "dev" {
		return CurrentVersion
	}
	if info, ok := readBuildInfo(); ok {
		if info.Main.Version != "" && info.Main.Version != "(devel)" {
			return info.Main.Version
		}
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return "git-" + s.Value[:7]
			}
		}
	}
	if CurrentVersion != "" {
		return CurrentVersion
	}
	return "dev"
}

// IsMCPExposed returns true if this index is allowed to be accessed by MCP agents.
// Defaults to true when unspecified (nil) for backward compatibility.
func (m IndexMeta) IsMCPExposed() bool {
	if m.MCPExposed == nil {
		return true
	}
	return *m.MCPExposed
}

// NormalizeTag is the one rule for a tag as stored and as matched: trimmed,
// without a leading "@" (case is kept for display; matching ignores it).
func NormalizeTag(tag string) string {
	return strings.TrimPrefix(strings.TrimSpace(tag), "@")
}

// NormalizeTags normalises every tag (NormalizeTag) and drops empty ones. A
// nil list stays nil; an empty one stays empty (not nil).
func NormalizeTags(tags []string) []string {
	if tags == nil {
		return nil
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = NormalizeTag(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// HasTag returns true if this index contains the specified tag (case-insensitive).
// A legacy stored "@x" tag matches "x".
func (m IndexMeta) HasTag(tag string) bool {
	tag = strings.ToLower(NormalizeTag(tag))
	for _, t := range m.Tags {
		if strings.EqualFold(NormalizeTag(t), tag) {
			return true
		}
	}
	return false
}

// HasAnyTag returns true if this index contains at least one of the specified tags.
func (m IndexMeta) HasAnyTag(tags []string) bool {
	for _, tag := range tags {
		if m.HasTag(tag) {
			return true
		}
	}
	return false
}

// MarshalJSON implements custom JSON marshaling for IndexMeta.
func (m IndexMeta) MarshalJSON() ([]byte, error) {
	type Alias IndexMeta
	return json.Marshal(&struct {
		Alias
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}{
		Alias:     (Alias)(m),
		CreatedAt: m.CreatedAt.Format(time.RFC3339),
		UpdatedAt: m.UpdatedAt.Format(time.RFC3339),
	})
}

// LlamaCPPConfig holds settings for the embedded / downloaded local engine.
type LlamaCPPConfig struct {
	AutoDownload    bool   `json:"auto_download"`     // Whether to automatically download missing models from HF
	ModelStorageDir string `json:"model_storage_dir"` // Directory to store models (default: ~/.gleann/models)
	RerankerHFRepo  string `json:"reranker_hf_repo"`  // e.g. "BARTOWSKI/bge-reranker-v2-m3-GGUF"
	RerankerHFFile  string `json:"reranker_hf_file"`  // e.g. "bge-reranker-v2-m3-q4_k_m.gguf"
	LLMHFRepo       string `json:"llm_hf_repo"`       // e.g. "Qwen/Qwen2.5-Coder-1.5B-Instruct-GGUF"
	LLMHFFile       string `json:"llm_hf_file"`       // e.g. "qwen2.5-coder-1.5b-instruct-q4_k_m.gguf"
}

// Config holds configuration for building and searching indexes.
type Config struct {
	// IndexDir is the directory where indexes are stored.
	IndexDir string `json:"index_dir"`

	// StorageMode selects how vector indexes keep their vectors: "store"
	// (default; fast search) or "recompute" (no vectors on disk, re-embedded on
	// every search; slow). Empty means the default. Applies to new builds;
	// convert an existing index with `gleann index storage`.
	StorageMode string `json:"storage_mode,omitempty"`

	// Auth controls API authentication: "" or "on" (default) requires a bearer
	// token on every non-public route; "off" disables it and is only accepted
	// when the server binds to a loopback address.
	Auth string `json:"auth,omitempty"`

	// ProxyMode selects how POST /v1/chat/completions reaches the LLM: "" (default) rebuilds the
	// conversation through gleann's own chat client; "passthrough" forwards the client's request unchanged
	// (every field, the upstream's streamed reply byte for byte) after adding the retrieved context to it, for
	// clients that rely on fields of their LLM server (e.g. a reasoning stream and timing metrics).
	// GLEANN_PROXY_MODE overrides it.
	ProxyMode string `json:"proxy_mode,omitempty"`

	// ProxyContextIntro replaces the sentence that opens the retrieved context in pass-through proxy mode
	// ("Use the following context, retrieved from the user's documents, to answer. ..."), for example to
	// write it in the users' language or to name the documents. Unset, the intro follows the language of the
	// user's question (Turkish and English are recognised, else a generic English one is used). gleann always
	// appends an instruction to answer in the language of the question. GLEANN_PROXY_CONTEXT_INTRO overrides it.
	ProxyContextIntro string `json:"proxy_context_intro,omitempty"`

	// ProxyResponseHeaders lists extra upstream response headers that pass-through mode copies to the client,
	// besides Content-Type, Cache-Control and X-Request-Id (names are case-insensitive). Hop-by-hop headers,
	// Set-Cookie, Content-Length, Access-Control-* and WWW-Authenticate are refused (see
	// CheckProxyResponseHeader). GLEANN_PROXY_RESPONSE_HEADERS (comma-separated) overrides it.
	ProxyResponseHeaders []string `json:"proxy_response_headers,omitempty"`

	// ProxyUpstreams lists other LLM servers (base URLs such as http://10.0.0.20:8080) that a pass-through request
	// may choose with the X-Gleann-Upstream header, for example when several machines each serve a model. The
	// configured LLM server is always allowed. A request to one of these servers carries no API key. Entries are
	// matched exactly after canonicalisation (see CanonicalUpstream). GLEANN_PROXY_UPSTREAMS (comma-separated)
	// replaces the list.
	ProxyUpstreams []string `json:"proxy_upstreams,omitempty"`

	// PluginStartTimeout is how long gleann waits for a document reader plugin it starts to become healthy,
	// a Go duration such as "30s" or "4m" (default 30s). Raise it on a slow device whose reader needs minutes
	// to start. Invalid, zero and negative values mean the default. GLEANN_PLUGIN_START_TIMEOUT overrides it.
	PluginStartTimeout string `json:"plugin_start_timeout,omitempty"`

	// AudioLanguage is the language of the speech in audio files, a code such as "tr" or "en". It is sent to the
	// audio transcription plugin with every file, because automatic detection can pick a wrong language for short
	// clips (Turkish heard as Hungarian). Empty or "auto" leaves it to the plugin. GLEANN_AUDIO_LANGUAGE overrides it.
	AudioLanguage string `json:"audio_language,omitempty"`

	// EmbeddingQueryTimeout is how long a search waits for its query embedding, a Go duration such as "10s"
	// (default 10s). When it passes, the search answers from BM25 and the embedder counts as down for a
	// cool-down (the first embedding of a searcher only falls back). The in-process providers have no
	// deadline. Invalid, zero and negative values mean the default. GLEANN_EMBEDDING_QUERY_TIMEOUT overrides it.
	EmbeddingQueryTimeout string `json:"embedding_query_timeout,omitempty"`

	// ProxyCover turns on "cover" for multi-index pass-through answers by default (X-Gleann-Cover per request
	// overrides it): an index whose best passage is close to the overall best keeps that passage in the
	// context. The thresholds (0 = built-in default): ProxyCoverMargin is the largest vector distance gap to
	// the overall best, ProxyCoverShare the smallest fraction of the best BM25 score (0-1), ProxyCoverFloor the
	// smallest BM25 score.
	ProxyCover       bool    `json:"proxy_cover,omitempty"`
	ProxyCoverMargin float32 `json:"proxy_cover_margin,omitempty"`
	ProxyCoverShare  float32 `json:"proxy_cover_share,omitempty"`
	ProxyCoverFloor  float32 `json:"proxy_cover_floor,omitempty"`

	// CORSOrigins lists browser origins allowed to call the API cross-origin.
	// Empty (default) means same-origin only.
	CORSOrigins []string `json:"cors_origins,omitempty"`

	// AllowedRoots lists the directories the REST server may index or read
	// from on a client's request (index-path, update docs_root, watch). Empty
	// means the user's home directory. GLEANN_ALLOWED_ROOTS overrides it. The
	// CLI is not restricted.
	AllowedRoots []string `json:"allowed_roots,omitempty"`

	// Backend is the vector backend: "auto" (flat for small indexes, HNSW for
	// large ones), "hnsw", "flat", "diskann", or in a build with FAISS "faiss"
	// and "faiss-hybrid".
	Backend string `json:"backend"`

	// EmbeddingModel is the model to use for embedding computation.
	EmbeddingModel string `json:"embedding_model"`

	// CodeEmbeddingProvider optionally overrides EmbeddingProvider for source code indexing.
	CodeEmbeddingProvider string `json:"code_embedding_provider,omitempty"`

	// CodeEmbeddingModel is the optional specialized model for source code indexing.
	CodeEmbeddingModel string `json:"code_embedding_model,omitempty"`

	// DocEmbeddingProvider optionally overrides EmbeddingProvider for documentation indexing.
	DocEmbeddingProvider string `json:"doc_embedding_provider,omitempty"`

	// DocEmbeddingModel is the optional specialized model for documentation indexing.
	DocEmbeddingModel string `json:"doc_embedding_model,omitempty"`

	// EmbedderResolver dynamically provides an EmbeddingComputer per index model.
	EmbedderResolver EmbedderResolver `json:"-"`

	// EmbeddingProvider specifies the embedding provider ("ollama", "openai", "sentence-transformers", "llamacpp", "eif").
	EmbeddingProvider string `json:"embedding_provider"`

	// BatchSize is the number of items to embed in a single request (0 = auto).
	BatchSize int `json:"batch_size,omitempty"`

	// Concurrency is the number of concurrent embedding requests (0 = auto).
	Concurrency int `json:"concurrency,omitempty"`

	// OllamaHost is the Ollama server address.
	OllamaHost string `json:"ollama_host,omitempty"`

	// OllamaAPIKey is an optional API key sent as "Authorization: Bearer <key>"
	// on Ollama requests (Ollama behind an auth proxy / hosted Ollama).
	// Falls back to the OLLAMA_API_KEY environment variable when empty.
	OllamaAPIKey string `json:"ollama_api_key,omitempty"`

	// OpenAIBaseURL is the OpenAI API base URL.
	OpenAIBaseURL string `json:"openai_base_url,omitempty"`

	// OpenAIAPIKey is the OpenAI API key.
	OpenAIAPIKey string `json:"openai_api_key,omitempty"`

	// AnthropicAPIKey is the Anthropic API key (ANTHROPIC_API_KEY env fallback).
	AnthropicAPIKey string `json:"anthropic_api_key,omitempty"`

	// Default chat settings applied when a request or command does not override them.
	SystemPrompt  string   `json:"system_prompt,omitempty"`
	Temperature   *float64 `json:"temperature,omitempty"`
	RepeatPenalty float64  `json:"repeat_penalty,omitempty"`
	MaxTokens     int      `json:"max_tokens,omitempty"`

	// EmbeddingBaseURL is a separate OpenAI-compatible server for embeddings.
	// When set (or GLEANN_EMBEDDING_BASE_URL), the openai embedding provider
	// uses it instead of OpenAIBaseURL, so chat and embeddings can live on
	// different servers. Empty = OpenAIBaseURL, as before.
	EmbeddingBaseURL string `json:"embedding_base_url,omitempty"`

	// EmbeddingAPIKey is the API key for EmbeddingBaseURL
	// (GLEANN_EMBEDDING_API_KEY overrides it). It is a secret.
	EmbeddingAPIKey string `json:"embedding_api_key,omitempty"`

	// EmbeddingBatchSize overrides BatchSize for embedding requests
	// (0 = BatchSize, else the provider default).
	EmbeddingBatchSize int `json:"embedding_batch_size,omitempty"`

	// EmbeddingConcurrency overrides Concurrency for embedding requests
	// (0 = Concurrency, else the provider default).
	EmbeddingConcurrency int `json:"embedding_concurrency,omitempty"`

	// EmbeddingMaxChars is the character cut applied to every text before it
	// is embedded. nil or -1 = the provider default (a token-limit estimate
	// per model; none for eif, which tokenizes itself); 0 = no cut, the whole
	// text goes to the embedder, which truncates by tokens itself; a positive
	// value caps the text at that many bytes.
	EmbeddingMaxChars *int `json:"embedding_max_chars,omitempty"`

	// EmbeddedEmbedding is set (by UseEmbeddedEmbeddingServer) while the
	// embeddings come from the llama-server gleann started itself: its URL in
	// OpenAIBaseURL then wins over embedding_base_url and its environment
	// variable. Never persisted.
	EmbeddedEmbedding bool `json:"-"`

	// BuildPromptTemplate is prepended to text during indexing (e.g., "passage: ").
	BuildPromptTemplate string `json:"build_prompt_template,omitempty"`

	// QueryPromptTemplate is prepended to queries during search (e.g., "query: ").
	QueryPromptTemplate string `json:"query_prompt_template,omitempty"`

	// UseMmap, when set, chooses memory-mapped search (true) or loading the
	// vector index into RAM (false) for every backend. Unset (the default),
	// the per-backend keys decide; both default to memory-mapped.
	// --no-mmap and GLEANN_MMAP=0|1 set it.
	UseMmap *bool `json:"use_mmap,omitempty"`

	// SearcherCacheBudget is the memory budget in bytes for cached searchers
	// (0 = disabled, evict by count only). Configurable via environment variable
	// GLEANN_SEARCHER_CACHE_BUDGET (e.g. "500MB", "2GB", "104857600").
	SearcherCacheBudget int64 `json:"searcher_cache_budget,omitempty"`

	// HNSW-specific parameters
	HNSWConfig HNSWConfig `json:"hnsw_config,omitempty"`

	// FAISS-specific parameters (used when Backend is "faiss" or "faiss-hybrid").
	FAISSConfig FAISSConfig `json:"faiss_config,omitempty"`

	// DiskANN-specific parameters (used when Backend is "diskann").
	DiskANNConfig DiskANNConfig `json:"diskann_config,omitempty"`

	// Search parameters
	SearchConfig SearchConfig `json:"search_config,omitempty"`

	// Pipeline feature switches (legacy projection of RAG; prefer RAG)
	Pipeline PipelineConfig `json:"pipeline,omitempty"`

	// RAG is the shared retrieval/context pipeline config (config.json "rag").
	RAG *RAGConfig `json:"rag,omitempty"`

	// Chunk parameters
	ChunkConfig ChunkConfig `json:"chunk_config,omitempty"`

	// Local Native Engine (llama.cpp) settings
	LlamaCPPConfig LlamaCPPConfig `json:"llamacpp_config,omitempty"`

	// LLM settings
	LLMProvider string `json:"llm_provider,omitempty"` // ollama, openai, anthropic
	LLMModel    string `json:"llm_model,omitempty"`    // e.g. nemotron-3-nano:4b, gpt-4o

	// Server features (also configurable via env vars, which take precedence)
	TranslateQuestions   *bool  `json:"translate_questions,omitempty"`     // Chats translate a question in another language than the index for the search (default: true)
	A2AEnabled           *bool  `json:"a2a_enabled,omitempty"`             // Enable A2A protocol (default: true)
	A2ABaseURL           string `json:"a2a_base_url,omitempty"`            // A2A Agent Card base URL
	MultimodalModel      string `json:"multimodal_model,omitempty"`        // Multimodal Ollama model (e.g. gemma4)
	Timezone             string `json:"timezone,omitempty"`                // Local timezone for reports and logs (e.g. "Europe/Istanbul")
	RateLimit            int    `json:"rate_limit,omitempty"`              // Sustained requests/sec per IP (default: 60)
	RateBurst            int    `json:"rate_burst,omitempty"`              // Burst capacity per IP (default: 120)
	BlockCharLimit       int    `json:"block_char_limit,omitempty"`        // Default memory block character limit
	TaskEvictionAgeHours int    `json:"task_eviction_age_hours,omitempty"` // Hours before finished tasks are evicted (default: 24)
}

// DistanceMetric specifies the distance function for vector comparison.
type DistanceMetric string

const (
	// DistanceL2 is squared Euclidean distance (default).
	DistanceL2 DistanceMetric = "l2"
	// DistanceCosine is cosine distance (1 - cosine_similarity).
	DistanceCosine DistanceMetric = "cosine"
	// DistanceIP is inner product distance (negative dot product).
	DistanceIP DistanceMetric = "ip"
)

// HNSWConfig holds HNSW-specific parameters.
type HNSWConfig struct {
	// M is the number of connections per node (default: 32).
	M int `json:"m"`

	// EfConstruction is the size of the dynamic candidate list during construction (default: 200).
	EfConstruction int `json:"ef_construction"`

	// EfSearch is the size of the dynamic candidate list during search (default: 128).
	EfSearch int `json:"ef_search"`

	// UseMmap enables zero-copy memory-mapped search instead of loading the index into RAM (default: true).
	// Deprecated: configure top-level Config.UseMmap instead.
	UseMmap bool `json:"use_mmap,omitempty"`

	// MaxLevel is the maximum level of the HNSW graph (auto-computed if 0).
	MaxLevel int `json:"max_level,omitempty"`

	// DistanceMetric is the distance function ("l2", "cosine", "ip"). Default: "l2".
	DistanceMetric DistanceMetric `json:"distance_metric,omitempty"`

	// UseHeuristic enables heuristic neighbor selection (Algorithm 4) for better
	// diversity in neighbor connections. Default: true.
	UseHeuristic bool `json:"use_heuristic"`

	// PruneEmbeddings enables storage-saving embedding pruning, i.e. recompute mode: vectors are not stored and are re-embedded on every search (default: false = vectors stored; see StorageMode).
	PruneEmbeddings bool `json:"prune_embeddings"`

	// PruneKeepFraction is the fraction of embeddings to keep (default: 0.0 = keep none).
	PruneKeepFraction float64 `json:"prune_keep_fraction"`

	// VectorDType specifies the storage format of stored embeddings: "f32" (default) or "f16".
	VectorDType string `json:"vector_dtype,omitempty"`
}

// FAISSConfig holds FAISS-specific parameters for the CGo backend.
type FAISSConfig struct {
	// IndexType selects the FAISS index structure.
	//   "hnsw"      — HNSW flat (default, full precision).
	//   "hnsw_pq"   — HNSW with Product Quantization (compressed storage, slight recall loss).
	//   "hnsw_sq8"  — HNSW with Scalar Quantization to 8-bit (4x compression, minimal recall loss).
	//   "ivf_flat"  — IVF (Inverted File) with flat quantizer. Partitioned search for large datasets.
	//   "ivf_pq"    — IVF with Product Quantization. Best for 100K+ vectors with memory constraints.
	//   "ivf_sq8"   — IVF with Scalar Quantization. Good balance of speed, accuracy, and memory.
	IndexType string `json:"index_type,omitempty"`

	// PQSubDim is the PQ sub-vector dimension. Each code occupies PQSubDim bytes.
	// Used when IndexType is "hnsw_pq" or "ivf_pq". Default: 16.
	PQSubDim int `json:"pq_sub_dim,omitempty"`

	// NList is the number of Voronoi cells (partitions) for IVF indexes.
	// Higher values = more partitions = faster search but slower build.
	// Default: sqrt(N) where N is the number of vectors.
	NList int `json:"nlist,omitempty"`

	// NProbe is the number of partitions to search at query time.
	// Higher values = better recall but slower search.
	// Default: min(NList, 10).
	NProbe int `json:"nprobe,omitempty"`
}

// NeedsTrain reports whether the FAISS index type requires an explicit
// training step before adding vectors. Flat HNSW does not; PQ, SQ, and IVF do.
func (fc FAISSConfig) NeedsTrain() bool {
	switch fc.IndexType {
	case "hnsw_pq", "hnsw_sq8", "ivf_flat", "ivf_pq", "ivf_sq8":
		return true
	default:
		return false
	}
}

// IsIVF reports whether the index type uses Inverted File partitioning.
func (fc FAISSConfig) IsIVF() bool {
	switch fc.IndexType {
	case "ivf_flat", "ivf_pq", "ivf_sq8":
		return true
	default:
		return false
	}
}

// DiskANNConfig holds DiskANN (Vamana) backend parameters.
type DiskANNConfig struct {
	// R is the max out-degree per node. Default: 64.
	R int `json:"r,omitempty"`

	// L is the candidate list size during build. Default: 100.
	L int `json:"l,omitempty"`

	// Alpha controls the robust prune diversity (1.0=greedy, >1.0=diverse). Default: 1.2.
	Alpha float64 `json:"alpha,omitempty"`

	// PQDim is the number of PQ sub-quantizers. Default: auto (dims/4).
	PQDim int `json:"pq_dim,omitempty"`

	// PQCentroids is centroids per sub-quantizer (≤256). Default: 256.
	PQCentroids int `json:"pq_centroids,omitempty"`

	// SearchL is the candidate list size during search. Default: 0 = auto,
	// 100 up to 25K vectors and growing with the square root of the index
	// size beyond (the diskann backend resolves it); positive values are used as is.
	SearchL int `json:"search_l,omitempty"`

	// SearchPQRerank is how many PQ candidates to rerank with exact
	// distances. Default: 0 = all SearchL candidates.
	SearchPQRerank int `json:"search_pq_rerank,omitempty"`

	// DistanceMetric selects distance function ("l2" or "cosine"). Default: "l2".
	DistanceMetric string `json:"distance_metric,omitempty"`

	// UseMmap enables memory-mapped raw vector access (default: true).
	// Deprecated: configure top-level Config.UseMmap instead.
	UseMmap bool `json:"use_mmap,omitempty"`
}

// PipelineConfig holds feature switches for the retrieval/context pipeline.
// They let experiments enable or disable individual stages without code edits.
type PipelineConfig struct {
	// DisableParentMerge turns off parent-section auto-merging in ExpandDocumentSections.
	DisableParentMerge bool `json:"disable_parent_merge,omitempty"`
	// DisableCrossRef turns off deterministic cross-reference following.
	DisableCrossRef bool `json:"disable_crossref,omitempty"`
	// PreserveTopM controls how many top-scoring base results are reserved before
	// first pass CELF selection. nil = default 3; 0 disables; positive N preserves N.
	PreserveTopM *int `json:"preserve_top_m,omitempty"`
}

// SearchConfig holds search-specific parameters.
type SearchConfig struct {
	// TopK is the number of results to return (default: 10).
	TopK int `json:"top_k"`

	// UseReranker enables reranking of results.
	UseReranker bool `json:"use_reranker"`

	// RerankerConfig configures the reranker when UseReranker is true.
	RerankerConfig RerankerConfig `json:"reranker_config,omitempty"`

	// CustomReranker provides a per-request reranker instance without mutating shared searchers.
	CustomReranker Reranker `json:"-"`

	// OnRerankWarning receives a message when the reranker of this search
	// failed or could not score every candidate (see WithRerankWarnings).
	OnRerankWarning func(string) `json:"-"`

	// HybridAlpha is the weight for vector vs BM25 (0.0 = BM25 only, 1.0 = vector only).
	// Between the two it is an upper bound: see AdaptiveAlpha.
	HybridAlpha float32 `json:"hybrid_alpha"`

	// Fusion selects the hybrid score fusion algorithm: "" / "rrf" (default) or
	// "convex" ("cc" alias).
	Fusion string `json:"fusion,omitempty"`

	// AdaptiveAlpha also lowers HybridAlpha for queries with years, amounts, quoted
	// phrases and the like. Identifiers and rare words lower it in any case, when
	// 0 < HybridAlpha < 1.
	AdaptiveAlpha bool `json:"adaptive_alpha,omitempty"`

	// MinScore is the minimum score threshold for results.
	MinScore float32 `json:"min_score"`

	// MetadataFilters is a list of metadata filter conditions.
	MetadataFilters []MetadataFilter `json:"metadata_filters,omitempty"`

	// FilterLogic is "and" or "or" for combining filters (default: "and").
	FilterLogic string `json:"filter_logic,omitempty"`

	// DateFrom and DateTo keep the passages of documents dated in that time, both
	// ends included (MetaDate). Each is a year, a month, a day or a minute:
	// "2026", "2026-11", "2026-11-03", "2026-11-03T09:30"; "" leaves the end open.
	DateFrom string `json:"date_from,omitempty"`
	DateTo   string `json:"date_to,omitempty"`

	// Order is OrderNewest or OrderOldest to get the documents that hold the words
	// of the query by their dates instead of the best first; "" is the best first.
	Order string `json:"order,omitempty"`
	// Asked is the question that the query was made from, when it is not the query
	// itself (SearchPlan): the language of a question is read from it.
	Asked string `json:"-"`

	// FillTime lets more than TopK short passages in when DateFrom or DateTo limit the
	// search (WithFilledTime).
	FillTime bool `json:"-"`

	// WholeTables notes on the parts of a long table the whole of it (WithWholeTables).
	WholeTables bool `json:"-"`

	// UseGraphContext enables graph-augmented search: each result is enriched
	// with symbols from the same file and their caller/callee relationships.
	UseGraphContext bool `json:"use_graph_context,omitempty"`

	// MaxBM25Passages limits how many passages are loaded for BM25 scoring.
	// When the corpus exceeds this number, only the first MaxBM25Passages are
	// indexed for BM25. Set to 0 for no limit (default: 0).
	// Recommended: 50000–100000 for systems with limited RAM.
	MaxBM25Passages int `json:"max_bm25_passages,omitempty"`

	// IncludeTests when false (default) demotes test passages in search results.
	// When true, test passages are scored equally without demotion penalty.
	IncludeTests bool `json:"include_tests,omitempty"`

	// Kind filters results by "code" or "docs". Empty or "all" includes both.
	Kind string `json:"kind,omitempty"`

	// OnePerFile keeps only the best-scoring chunk of each file, so several
	// chunks of one file do not use up top-k slots other files could fill.
	OnePerFile bool `json:"one_per_file,omitempty"`

	// DocPrior enables opt-in document-level prior fusion and title/source/year
	// boosting for multi-document corpora. Default false preserves existing ranking.
	DocPrior bool `json:"doc_prior,omitempty"`

	// DocPriorWeight is the weight w in (1-w)*passage + w*docPrior when DocPrior
	// is enabled. Zero uses the default (0.15); values are clamped to [0, 0.5].
	DocPriorWeight float32 `json:"doc_prior_weight,omitempty"`

	// DocTitleBoost caps the additive boost from query-token matches against
	// document title/source/year metadata when DocPrior is enabled. Zero uses the
	// default (0.15); negative values disable title boosting.
	DocTitleBoost float32 `json:"doc_title_boost,omitempty"`

	// Status, when set, receives how the search was answered (WithSearchStatus).
	Status *SearchStatus `json:"-"`

	// SeparateCopies returns every passage with the same text as a result of
	// its own (WithSeparateCopies).
	SeparateCopies bool `json:"-"`

	// RerankPool is the number of stage-1 candidates sent to the reranker.
	// Zero means the reranker's preferred pool (20 for the built-in engine),
	// else max(4*top-k, 50).
	RerankPool int `json:"rerank_pool,omitempty"`

	// RerankSkipIdentifiers leaves identifier-like queries ("LeannSearcher",
	// "parse_args", "pkg.Func") in first-stage order. Passage rerankers are
	// trained on natural-language questions and demote exact symbol hits.
	RerankSkipIdentifiers bool `json:"rerank_skip_identifiers,omitempty"`

	// StrictRerank makes a reranker error fail the search instead of silently
	// falling back to first-stage order.
	StrictRerank bool `json:"strict_rerank,omitempty"`

	// Expand adds an LLM-written hypothetical code snippet to
	// natural-language queries before retrieval (HyDE), or translates the query
	// when the index does not know its language. Needs an expander.
	Expand bool `json:"expand,omitempty"`

	// ExpandModel is the LLM that writes the snippet or translation ("" = the chat model).
	// Use a capable model: on the gleann benchmark qwen3.5:9b raised
	// question MRR by 0.14 end to end, llama3.2:3b by only 0.03.
	ExpandModel string `json:"expand_model,omitempty"`

	// Expander is a per-request query expander (see WithQueryExpander).
	Expander QueryExpander `json:"-"`

	// Translator translates a query when the index does not know its language,
	// also without Expand (see WithQueryTranslator).
	Translator QueryTranslator `json:"-"`
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	return Config{
		IndexDir:          ".",
		Backend:           defaultBackend(),
		EmbeddingModel:    "bge-m3",
		EmbeddingProvider: "ollama",
		OllamaHost:        DefaultOllamaHost,
		HNSWConfig: HNSWConfig{
			M:                 32,
			EfConstruction:    200,
			EfSearch:          128,
			UseMmap:           true,
			UseHeuristic:      true,
			PruneEmbeddings:   false,
			PruneKeepFraction: 0.0,
		},
		DiskANNConfig: DiskANNConfig{
			R:              64,
			L:              100,
			Alpha:          1.2,
			PQCentroids:    256,
			DistanceMetric: "l2",
			UseMmap:        true,
		},
		SearchConfig: SearchConfig{
			TopK:        10,
			HybridAlpha: 0.7,
			// Passage rerankers demote exact symbol hits; on the gleann
			// benchmark the gate turned a significant symbol-query loss
			// (MRR -0.05) into no change.
			RerankSkipIdentifiers: true,
		},
		ChunkConfig: DefaultChunkConfig(),
		LlamaCPPConfig: LlamaCPPConfig{
			AutoDownload:    false,
			ModelStorageDir: "~/.gleann/models",
			RerankerHFRepo:  "BARTOWSKI/bge-reranker-v2-m3-GGUF",
			RerankerHFFile:  "bge-reranker-v2-m3-q4_k_m.gguf",
			LLMHFRepo:       "Qwen/Qwen2.5-Coder-1.5B-Instruct-GGUF",
			LLMHFFile:       "qwen2.5-coder-1.5b-instruct-q4_k_m.gguf",
		},
	}
}

// withIndexDefaults fills the index-structure settings a caller left at
// their zero value: the backend, the HNSW graph and the DiskANN parameters.
// A zero HNSWConfig used to build with plain neighbour selection (the
// heuristic is a bool, so zero means off) and to search with ef equal to the
// number of results, which gave a much poorer index than DefaultConfig.
//
// An HNSWConfig that is entirely zero gets the DefaultConfig values; one the
// caller set in part keeps its choices (an explicit use_heuristic false
// stays false) and only zero M, efConstruction and efSearch are filled. The
// same holds for DiskANNConfig. Search settings (top-k, hybrid alpha) are
// not touched: hybrid alpha 0 is a valid choice (lexical only).
func withIndexDefaults(c Config) Config {
	def := DefaultConfig()
	if c.Backend == "" {
		c.Backend = def.Backend
	}
	if c.HNSWConfig == (HNSWConfig{}) {
		c.HNSWConfig = def.HNSWConfig
	} else {
		if c.HNSWConfig.M <= 0 {
			c.HNSWConfig.M = def.HNSWConfig.M
		}
		if c.HNSWConfig.EfConstruction <= 0 {
			c.HNSWConfig.EfConstruction = def.HNSWConfig.EfConstruction
		}
		if c.HNSWConfig.EfSearch <= 0 {
			c.HNSWConfig.EfSearch = def.HNSWConfig.EfSearch
		}
	}
	if c.DiskANNConfig == (DiskANNConfig{}) {
		c.DiskANNConfig = def.DiskANNConfig
	}
	return c
}

// MmapFromEnv returns the choice made with GLEANN_MMAP; ok is false when it is unset or not a boolean.
func MmapFromEnv() (on, ok bool) { return parseEnvBool(os.Getenv("GLEANN_MMAP")) }

// A2AEnabledFromEnv returns the choice made with GLEANN_A2A_ENABLED; ok is false when it is unset or not a boolean.
func A2AEnabledFromEnv() (on, ok bool) { return parseEnvBool(os.Getenv("GLEANN_A2A_ENABLED")) }

func parseEnvBool(v string) (on, ok bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "off", "no":
		return false, true
	case "1", "true", "on", "yes":
		return true, true
	}
	return false, false
}

// SearcherCacheBudgetFromEnv returns GLEANN_SEARCHER_CACHE_BUDGET in bytes; ok is false when it is unset or invalid.
func SearcherCacheBudgetFromEnv() (budget int64, ok bool) {
	v := os.Getenv("GLEANN_SEARCHER_CACHE_BUDGET")
	if v == "" {
		return 0, false
	}
	b, err := ParseByteSize(v)
	return b, err == nil
}

// MmapEnabled reports whether memory-mapping is enabled for vector indexes (default: true).
// Top-level UseMmap takes precedence when set. When UseMmap is nil, it falls back
// to the backend-specific setting (HNSWConfig.UseMmap or DiskANNConfig.UseMmap).
func (c Config) MmapEnabled() bool {
	// An explicit choice (use_mmap in config.json, --no-mmap, GLEANN_MMAP)
	// applies to every backend.
	if c.UseMmap != nil {
		return *c.UseMmap
	}
	// Unset: the per-backend keys decide (both default to true), so saved
	// configs that set hnsw_config.use_mmap or diskann_config.use_mmap keep
	// working.
	switch c.Backend {
	case "diskann":
		return c.DiskANNConfig.UseMmap
	default:
		return c.HNSWConfig.UseMmap
	}
}

// ParseByteSize parses a human-readable size string (e.g. "500MB", "2GB", "1048576", "512MiB") into bytes.
// If s is empty or "0", it returns 0, nil.
func ParseByteSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	multiplier := int64(1)
	upper := strings.ToUpper(s)
	switch {
	case strings.HasSuffix(upper, "GIB"):
		multiplier = 1024 * 1024 * 1024
		s = s[:len(s)-3]
	case strings.HasSuffix(upper, "GB") || strings.HasSuffix(upper, "G"):
		multiplier = 1024 * 1024 * 1024
		if strings.HasSuffix(upper, "GB") {
			s = s[:len(s)-2]
		} else {
			s = s[:len(s)-1]
		}
	case strings.HasSuffix(upper, "MIB"):
		multiplier = 1024 * 1024
		s = s[:len(s)-3]
	case strings.HasSuffix(upper, "MB") || strings.HasSuffix(upper, "M"):
		multiplier = 1024 * 1024
		if strings.HasSuffix(upper, "MB") {
			s = s[:len(s)-2]
		} else {
			s = s[:len(s)-1]
		}
	case strings.HasSuffix(upper, "KIB"):
		multiplier = 1024
		s = s[:len(s)-3]
	case strings.HasSuffix(upper, "KB") || strings.HasSuffix(upper, "K"):
		multiplier = 1024
		if strings.HasSuffix(upper, "KB") {
			s = s[:len(s)-2]
		} else {
			s = s[:len(s)-1]
		}
	case strings.HasSuffix(upper, "B"):
		s = s[:len(s)-1]
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid byte size %q: %w", s, err)
	}
	if n < 0 {
		return 0, fmt.Errorf("invalid negative byte size: %s", s)
	}
	return n * multiplier, nil
}

// ChunkConfig holds text chunking parameters.
type ChunkConfig struct {
	// ChunkSize is the maximum size of a chunk: words for documents, characters for code.
	ChunkSize int `json:"chunk_size"`

	// ChunkOverlap is the overlap between chunks, in the same unit.
	ChunkOverlap int `json:"chunk_overlap"`

	// SizeSet says the user asked for ChunkSize even though it may equal a default (--chunk-size). See
	// DefaultSize.
	SizeSet bool `json:"-"`

	// OverlapSet says the same of ChunkOverlap (--chunk-overlap).
	OverlapSet bool `json:"-"`

	// MaxTokens, when positive, limits document chunks by estimated tokens instead of ChunkSize. The indexing
	// pipeline sets it for embedding models that read a short input only, unless a chunk size was chosen.
	MaxTokens int `json:"-"`

	// SplitByParagraph enables paragraph-level splitting.
	SplitByParagraph bool `json:"split_by_paragraph"`

	// SignaturesOnly restricts code chunking to function/struct/class signatures and docstrings.
	SignaturesOnly bool `json:"signatures_only,omitempty"`
}

// DefaultSize reports whether ChunkSize is a default rather than the user's choice: 512, or the 500 a "rag" object
// in config.json brings along for keys it does not name.
func (c ChunkConfig) DefaultSize() bool {
	return !c.SizeSet && (c.ChunkSize <= 0 || c.ChunkSize == defaultChunkSize || c.ChunkSize == defaultRAGChunkSize)
}

const (
	defaultChunkSize    = 512
	defaultRAGChunkSize = 500
)

// DefaultChunkConfig returns default chunking parameters.
func DefaultChunkConfig() ChunkConfig {
	return ChunkConfig{
		ChunkSize:    defaultChunkSize,
		ChunkOverlap: 50,
	}
}

// ── Memory Engine types ───────────────────────────────────────────────────────
//
// These types form the generic Knowledge Graph / Memory Engine API that allows
// external AI agents (e.g. Cursor, Claude, custom agents) to inject, query, and manage graph
// knowledge without coupling to gleann's internal RAG pipeline.

// MemoryGraphNode is a generic, labeled property node stored in the Entity
// table of the Memory Engine's SQLite schema.
type MemoryGraphNode struct {
	// ID is the user-supplied primary key (e.g. a UUID or stable slug).
	ID string `json:"id"`

	// Type classifies the node (e.g. "requirement", "code_symbol", "concept").
	Type string `json:"type"`

	// Content is the natural-language text used to generate the vector
	// embedding. Leave empty if no vector representation is needed.
	Content string `json:"content,omitempty"`

	// Attributes holds arbitrary key-value metadata persisted as a JSON
	// string in the memory database so the schema stays generic.
	Attributes map[string]any `json:"attributes,omitempty"`
}

// MemoryGraphEdge is a directed, typed relationship between two MemoryGraphNodes.
type MemoryGraphEdge struct {
	// From is the source node ID.
	From string `json:"from"`

	// To is the destination node ID.
	To string `json:"to"`

	// RelationType is the semantic label for the relationship
	// (e.g. "DEPENDS_ON", "IMPLEMENTS", "RELATED_TO").
	RelationType string `json:"relation_type"`

	// Weight is the numeric strength of the edge. Decoding JSON without a
	// weight gives 1.0; an explicit 0 stays 0.
	Weight float64 `json:"weight"`

	// Attributes holds arbitrary edge metadata, persisted as JSON.
	Attributes map[string]any `json:"attributes,omitempty"`
}

// UnmarshalJSON decodes an edge, with weight 1.0 when the field is missing.
func (e *MemoryGraphEdge) UnmarshalJSON(data []byte) error {
	type plain MemoryGraphEdge
	p := plain{Weight: 1}
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*e = MemoryGraphEdge(p)
	return nil
}

// GraphInjectionPayload is a bulk write request that carries nodes and edges
// in a single atomic operation for the Memory Engine ingestion endpoint.
type GraphInjectionPayload struct {
	Nodes []MemoryGraphNode `json:"nodes"`
	Edges []MemoryGraphEdge `json:"edges"`
}

// AttributesToJSON marshals a map[string]any to a compact JSON string suitable
// for storage in the memory database's attributes column.
// An empty or nil map is serialized as "{}".
func AttributesToJSON(attrs map[string]any) (string, error) {
	if len(attrs) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(attrs)
	if err != nil {
		return "", fmt.Errorf("marshal attributes: %w", err)
	}
	return string(b), nil
}

// JSONToAttributes unmarshals a JSON string retrieved from storage back into
// a map[string]any. Returns nil for empty or "{}" inputs.
func JSONToAttributes(s string) (map[string]any, error) {
	if s == "" || s == "{}" {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, fmt.Errorf("unmarshal attributes: %w", err)
	}
	return m, nil
}
