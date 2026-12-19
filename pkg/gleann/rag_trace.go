package gleann

// RAGTrace is the lightweight context-stage trace returned when
// ChatConfig.Trace (rag.context.trace) is enabled.
type RAGTrace struct {
	TraceVersion     int                   `json:"trace_version"`
	Strategy         string                `json:"strategy"`
	InputResults     int                   `json:"input_results"`
	OutputResults    int                   `json:"output_results"`
	ContextChars     int                   `json:"context_chars"`
	ContextTokens    int                   `json:"context_tokens"`
	InputTokens      int                   `json:"input_tokens"`
	OutputTokens     int                   `json:"output_tokens"`
	ElapsedMs        int64                 `json:"elapsed_ms"`
	RetrievalMs      int64                 `json:"retrieval_ms"`
	ContextMs        int64                 `json:"context_ms"`
	LLMMs            int64                 `json:"llm_ms"`
	RerankerApplied  bool                  `json:"reranker_applied"`
	RerankerProvider string                `json:"reranker_provider,omitempty"`
	RerankerModel    string                `json:"reranker_model,omitempty"`
	Budget           *BudgetedSelectReport `json:"budget,omitempty"`
}
