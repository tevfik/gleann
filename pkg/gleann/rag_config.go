package gleann

import "encoding/json"

// RAGConfig is the single shared configuration subtree for the retrieval and
// context pipeline. It is persisted under "rag" in ~/.gleann/config.json and
// consumed by the CLI, the REST server, the TUI and the web settings UI.
//
// The defaults are defined once in DefaultRAGConfig. A partial "rag" object in
// config.json is merged onto these defaults by UnmarshalJSON, so absent keys
// keep their defaults while explicit false/0 values override them.
type RAGConfig struct {
	Retrieval RAGRetrievalConfig `json:"retrieval"`
	Graph     RAGGraphConfig     `json:"graph"`
	Rerank    RAGRerankConfig    `json:"rerank"`
	Context   RAGContextConfig   `json:"context"`
	Ingestion RAGIngestionConfig `json:"ingestion"`
}

type RAGRetrievalConfig struct {
	TopK            int              `json:"top_k"`
	HybridAlpha     float64          `json:"hybrid_alpha"`
	Fusion          string           `json:"fusion"`
	AdaptiveAlpha   bool             `json:"adaptive_alpha"`
	BM25F           bool             `json:"bm25f"`
	MinScore        float64          `json:"min_score"`
	OnePerFile      bool             `json:"one_per_file"`
	DocPrior        bool             `json:"doc_prior"`
	DocPriorWeight  float64          `json:"doc_prior_weight"`
	NeighborWindow  int              `json:"neighbor_window"`
	Kind            string           `json:"kind"`
	IncludeTests    bool             `json:"include_tests"`
	MaxBM25Passages int              `json:"max_bm25_passages"`
	FilterLogic     string           `json:"filter_logic"`
	Filters         []MetadataFilter `json:"filters,omitempty"`
	Expand          bool             `json:"expand"`
	ExpandModel     string           `json:"expand_model"`
}

type RAGGraphConfig struct {
	Context          bool    `json:"context"`
	CrossRef         bool    `json:"crossref"`
	CrossRefScanTopK int     `json:"crossref_scan_top_k"`
	CrossRefMaxRefs  int     `json:"crossref_max_refs"`
	CrossRefMaxHops  int     `json:"crossref_max_hops"`
	CrossRefDecay    float64 `json:"crossref_decay"`
	ParentMerge      bool    `json:"parent_merge"`
	MaxSectionChars  int     `json:"max_section_chars"`
	MaxTotalChars    int     `json:"max_total_chars"`
}

type RAGRerankConfig struct {
	Enabled           bool   `json:"enabled"`
	Provider          string `json:"provider"`
	Model             string `json:"model"`
	Pool              int    `json:"pool"`
	SkipIdentifiers   bool   `json:"skip_identifiers"`
	Strict            bool   `json:"strict"`
	MaxChars          int    `json:"max_chars"`
	QueryBiasedWindow bool   `json:"query_biased_window"`
}

type RAGCELFConfig struct {
	Alpha            float64 `json:"alpha"`
	Gamma            float64 `json:"gamma"`
	CrossRefLambda   float64 `json:"crossref_lambda"`
	VectorSimilarity bool    `json:"vector_similarity"`
}

type RAGTreeSearchConfig struct {
	Enabled       bool   `json:"enabled"`
	Mode          string `json:"mode"`
	MaxSections   int    `json:"max_sections"`
	HybridAnchors int    `json:"hybrid_anchors"`
}

type RAGContextConfig struct {
	Mode                 string              `json:"mode"`
	TokenBudget          int                 `json:"token_budget"`
	PreserveTopM         int                 `json:"preserve_top_m"`
	PromptOverheadTokens int                 `json:"prompt_overhead_tokens"`
	CELF                 RAGCELFConfig       `json:"celf"`
	TreeSearch           RAGTreeSearchConfig `json:"tree_search"`
	Trace                bool                `json:"trace"`
}

type RAGIngestionConfig struct {
	SemanticHeadings bool `json:"semantic_headings"`
	EnrichDocContext bool `json:"enrich_doc_context"`
	ChunkSize        int  `json:"chunk_size"`
	ChunkOverlap     int  `json:"chunk_overlap"`
}

// DefaultRAGConfig returns the product defaults for the RAG pipeline.
func DefaultRAGConfig() RAGConfig {
	return RAGConfig{
		Retrieval: RAGRetrievalConfig{
			TopK:           10,
			HybridAlpha:    0.7,
			Fusion:         FusionRRF,
			MinScore:       0,
			DocPriorWeight: defaultDocPriorWeight,
			FilterLogic:    "and",
		},
		Graph: RAGGraphConfig{
			CrossRef:         true,
			CrossRefScanTopK: 5,
			CrossRefMaxRefs:  2,
			CrossRefMaxHops:  2,
			CrossRefDecay:    0.6,
			ParentMerge:      true,
			MaxSectionChars:  6000,
			MaxTotalChars:    24000,
		},
		Rerank: RAGRerankConfig{
			Enabled:  false,
			Provider: "eif",
			Pool:     20,
			Strict:   true,
		},
		Context: RAGContextConfig{
			Mode:                 "auto",
			TokenBudget:          0,
			PreserveTopM:         3,
			PromptOverheadTokens: 16,
			CELF: RAGCELFConfig{
				Alpha:            1.0,
				Gamma:            0.15,
				CrossRefLambda:   0.5,
				VectorSimilarity: true,
			},
			TreeSearch: RAGTreeSearchConfig{Enabled: false, Mode: TreeSearchModeLLM, MaxSections: 5, HybridAnchors: 3},
			Trace:      false,
		},
		Ingestion: RAGIngestionConfig{
			SemanticHeadings: true,
			ChunkSize:        500,
			ChunkOverlap:     50,
		},
	}
}

// UnmarshalJSON merges a partial "rag" object onto DefaultRAGConfig so a
// config that sets only a few keys keeps the documented defaults.
func (c *RAGConfig) UnmarshalJSON(data []byte) error {
	base := DefaultRAGConfig()
	type alias RAGConfig
	tmp := alias(base)
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	*c = RAGConfig(tmp)
	return nil
}

// Validate clamps/validates obvious invalid values. It returns the same config
// for convenient chaining.
func (c RAGConfig) Validate() RAGConfig {
	if c.Retrieval.TopK <= 0 {
		c.Retrieval.TopK = 10
	}
	if c.Retrieval.HybridAlpha < 0 {
		c.Retrieval.HybridAlpha = 0
	}
	if c.Retrieval.HybridAlpha > 1 {
		c.Retrieval.HybridAlpha = 1
	}
	if IsValidFusionMode(c.Retrieval.Fusion) {
		c.Retrieval.Fusion = NormalizeFusionMode(c.Retrieval.Fusion)
	} else {
		c.Retrieval.Fusion = FusionRRF
	}
	if c.Retrieval.DocPriorWeight < 0 {
		c.Retrieval.DocPriorWeight = 0
	}
	if c.Retrieval.DocPriorWeight > maxDocPriorWeight {
		c.Retrieval.DocPriorWeight = maxDocPriorWeight
	}
	if c.Retrieval.NeighborWindow < 0 {
		c.Retrieval.NeighborWindow = 0
	}
	if c.Retrieval.NeighborWindow > maxNeighborWindow {
		c.Retrieval.NeighborWindow = maxNeighborWindow
	}
	if c.Context.TokenBudget < 0 {
		c.Context.TokenBudget = 0
	}
	if c.Context.PreserveTopM < 0 {
		c.Context.PreserveTopM = 0
	}
	if c.Context.TreeSearch.HybridAnchors < 0 {
		c.Context.TreeSearch.HybridAnchors = 0
	}
	if IsValidTreeSearchMode(c.Context.TreeSearch.Mode) {
		c.Context.TreeSearch.Mode = NormalizeTreeSearchMode(c.Context.TreeSearch.Mode)
	} else {
		c.Context.TreeSearch.Mode = TreeSearchModeLLM
	}
	switch c.Context.Mode {
	case "auto", "expand", "budget", "none":
	default:
		c.Context.Mode = "auto"
	}
	if c.Graph.MaxSectionChars <= 0 {
		c.Graph.MaxSectionChars = 6000
	}
	if c.Graph.MaxTotalChars <= 0 {
		c.Graph.MaxTotalChars = 24000
	}
	if c.Graph.CrossRefMaxRefs < 0 {
		c.Graph.CrossRefMaxRefs = 0
	}
	if c.Graph.CrossRefScanTopK <= 0 {
		c.Graph.CrossRefScanTopK = 5
	}
	if c.Ingestion.ChunkSize <= 0 {
		c.Ingestion.ChunkSize = 500
	}
	if c.Ingestion.ChunkOverlap < 0 {
		c.Ingestion.ChunkOverlap = 0
	}
	return c
}

// ApplyTo projects the RAG config onto the runtime Config fields that the
// searcher, reranker and chunker consume. It is called after loading
// config.json and before request-level overrides.
func (c RAGConfig) ApplyTo(cfg *Config) {
	if cfg == nil {
		return
	}
	c = c.Validate()
	cfg.RAG = &c
	sc := &cfg.SearchConfig
	sc.TopK = c.Retrieval.TopK
	sc.HybridAlpha = float32(c.Retrieval.HybridAlpha)
	sc.Fusion = c.Retrieval.Fusion
	sc.AdaptiveAlpha = c.Retrieval.AdaptiveAlpha
	sc.BM25F = c.Retrieval.BM25F
	sc.MinScore = float32(c.Retrieval.MinScore)
	sc.OnePerFile = c.Retrieval.OnePerFile
	sc.DocPrior = c.Retrieval.DocPrior
	sc.DocPriorWeight = float32(c.Retrieval.DocPriorWeight)
	sc.NeighborWindow = c.Retrieval.NeighborWindow
	sc.Kind = c.Retrieval.Kind
	sc.IncludeTests = c.Retrieval.IncludeTests
	sc.MaxBM25Passages = c.Retrieval.MaxBM25Passages
	sc.FilterLogic = c.Retrieval.FilterLogic
	if c.Retrieval.Filters != nil {
		sc.MetadataFilters = c.Retrieval.Filters
	}
	sc.Expand = c.Retrieval.Expand
	sc.ExpandModel = c.Retrieval.ExpandModel

	sc.UseReranker = c.Rerank.Enabled
	sc.RerankPool = c.Rerank.Pool
	sc.RerankSkipIdentifiers = c.Rerank.SkipIdentifiers
	sc.StrictRerank = c.Rerank.Strict
	if c.Rerank.Provider != "" {
		sc.RerankerConfig.Provider = RerankerProvider(c.Rerank.Provider)
	}
	if c.Rerank.Model != "" {
		sc.RerankerConfig.Model = c.Rerank.Model
	}
	if c.Rerank.MaxChars != 0 {
		sc.RerankerConfig.MaxDocChars = c.Rerank.MaxChars
	}
	sc.RerankerConfig.QueryBiasedWindow = c.Rerank.QueryBiasedWindow

	sc.UseGraphContext = c.Graph.Context

	cfg.ChunkConfig.ChunkSize = c.Ingestion.ChunkSize
	cfg.ChunkConfig.ChunkOverlap = c.Ingestion.ChunkOverlap
	cfg.ChunkConfig.EnrichDocContext = c.Ingestion.EnrichDocContext

	cfg.Pipeline.DisableParentMerge = !c.Graph.ParentMerge
	cfg.Pipeline.DisableCrossRef = !c.Graph.CrossRef
	if c.Context.PreserveTopM >= 0 {
		pm := c.Context.PreserveTopM
		cfg.Pipeline.PreserveTopM = &pm
	}
}
