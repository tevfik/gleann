package server

// openAPISchemasSearch returns search-related component schemas.
func openAPISchemasSearch() map[string]any {
	return map[string]any{
		"SearchRequest": map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"query":                map[string]any{"type": "string", "description": "Search query text"},
				"top_k":                map[string]any{"type": "integer", "default": 10, "description": "Number of results to return"},
				"hybrid_alpha":         map[string]any{"type": "number", "format": "float", "default": 0.7, "description": "Weight for vector vs BM25 (1.0 = pure vector, 0.0 = pure BM25)"},
				"min_score":            map[string]any{"type": "number", "format": "float", "description": "Minimum score threshold"},
				"ef_search":            map[string]any{"type": "integer", "description": "Accepted but currently ignored; the configured ef_search applies"},
				"recompute_embeddings": map[string]any{"type": "boolean", "default": false, "description": "Accepted but currently ignored; the storage mode of the index decides"},
				"rerank":               map[string]any{"type": "boolean", "default": false, "description": "Enable reranking of results"},
				"rerank_model":         map[string]any{"type": "string", "description": "Reranker model name (default: bge-reranker-v2-m3)"},
				"rerank_pool":          map[string]any{"type": "integer", "description": "Candidates sent to the reranker"},
				"reranker_config":      map[string]any{"type": "object", "description": "Reranker settings for this request only: base_url (a /v1/rerank server such as llama-server --reranking; always uses the llamacpp engine; a URL other than the configured one needs the admin scope, else 400) and max_doc_chars (cut each candidate to this many characters; 0 = default, -1 = no cut)", "properties": map[string]any{"base_url": map[string]any{"type": "string"}, "max_doc_chars": map[string]any{"type": "integer"}}},
				"expand":               map[string]any{"type": "boolean", "description": "HyDE query expansion: an LLM sketches code for the question, or translates a question in another language than the index, and the search uses it (+1-3 s, better for natural-language questions)"},
				"graph_context":        map[string]any{"type": "boolean", "default": false, "description": "Include code graph context (callers/callees) in results"},
				"metadata_filters": map[string]any{
					"type":        "array",
					"items":       metadataFilterSchema(),
					"description": "Metadata filters for narrowing results",
				},
				"filter_logic":     map[string]any{"type": "string", "enum": []string{"and", "or"}, "default": "and"},
				"include_tests":    map[string]any{"type": "boolean", "default": false, "description": "Keep test code at its full score (by default it is demoted)"},
				"kind":             map[string]any{"type": "string", "enum": []string{"all", "code", "docs"}, "default": "all", "description": "Filter by content type"},
				"one_per_file":     map[string]any{"type": "boolean", "default": false, "description": "Return at most one result per source file (widens retrieval first to keep the survivors relevant)"},
				"date_from":        map[string]any{"type": "string", "description": "Only documents dated from this time on: a year, month, day or minute (2026, 2026-11, 2026-11-03, 2026-11-03T09:30). The date of a document is the one stated for it (mail sent, event start, invoice issued), else the one in its file name, else the one in the properties of a PDF, an Office file, a photo or a recording, else when the file was last written"},
				"date_to":          map[string]any{"type": "string", "description": "Only documents dated up to this time, in the same forms; a year or a month includes all of it"},
				"order":            map[string]any{"type": "string", "enum": []string{"newest", "oldest"}, "description": "Return the documents that hold the words of the query by their dates instead of the best first; the query may then be empty, to list documents by date"},
				"doc_prior":        map[string]any{"type": "boolean", "default": false, "description": "Enable opt-in document-level prior fusion and title/source/year boost"},
				"doc_prior_weight": map[string]any{"type": "number", "format": "float", "default": 0.15, "minimum": 0, "maximum": 0.5, "description": "Blend weight for document-level prior fusion when doc_prior is true"},
				"fusion":           map[string]any{"type": "string", "enum": []string{"rrf", "convex", "cc"}, "default": "rrf", "description": "Hybrid score fusion algorithm: rrf (default) or convex (alias: cc)"},
				"adaptive_alpha":   map[string]any{"type": "boolean", "default": false, "description": "Lower the vector weight also for queries with years, amounts, quoted phrases or several numbers or acronyms (identifiers and rare words always lower it)"},
			},
		},
		"SearchResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"results": map[string]any{
					"type":  "array",
					"items": refSchema("SearchResult"),
				},
				"count":    map[string]any{"type": "integer"},
				"query_ms": map[string]any{"type": "integer", "format": "int64"},
				"warnings": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Problems that make the results less reliable: index damage, a lexical fallback, a query in another language than the index, a reranker that failed or skipped candidates"},
			},
		},
		"SearchResult": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text":            map[string]any{"type": "string"},
				"score":           map[string]any{"type": "number", "format": "float"},
				"id":              map[string]any{"type": "integer", "format": "int64", "description": "Passage ID (vec_slot of the passage listing)"},
				"vector_distance": map[string]any{"type": "number", "format": "float", "description": "Raw vector distance (lower is closer), when the search weighed vectors"},
				"bm25_score":      map[string]any{"type": "number", "format": "float", "description": "Raw BM25 score, when the search had one"},
				"copies":          map[string]any{"type": "integer", "description": "How many further passages have the same text; they are left out"},
				"also_in":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Files of those passages, up to ten"},
				"similar_in":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Files with another version of the passage (nearly the same text), up to ten; they are left out"},
				"reranked":        map[string]any{"type": "boolean", "description": "True when score comes from the reranker"},
				"metadata":        map[string]any{"type": "object", "additionalProperties": true},
				"graph_context":   map[string]any{"type": "object", "additionalProperties": true},
			},
		},
		"AskRequest": map[string]any{
			"type":     "object",
			"required": []string{"question"},
			"properties": map[string]any{
				"question":             map[string]any{"type": "string", "description": "Question to answer using RAG"},
				"top_k":                map[string]any{"type": "integer", "default": 10},
				"llm_model":            map[string]any{"type": "string", "description": "LLM model name for answer generation"},
				"llm_provider":         map[string]any{"type": "string", "description": "LLM provider (ollama, openai, anthropic, eif)"},
				"system_prompt":        map[string]any{"type": "string", "description": "Custom system prompt for the LLM (overrides default). Use to set a role or behavior."},
				"role":                 map[string]any{"type": "string", "description": "Named role (e.g. 'code', 'shell', 'explain'). Resolves to a system prompt from the role registry."},
				"conversation_id":      map[string]any{"type": "string", "description": "Continue an existing conversation by ID. Restores message history."},
				"stream":               map[string]any{"type": "boolean", "default": false, "description": "Enable SSE streaming. When true, response is text/event-stream with `data: {\"token\": \"...\"}` events (and status, sources/warnings/citations, conversation_id and error events), ending with `data: [DONE]`"},
				"images":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Base64-encoded images for a multimodal model"},
				"format":               map[string]any{"description": "Output format passed to the LLM: \"json\" or a JSON schema object"},
				"vision_rag":           map[string]any{"type": "boolean", "default": false, "description": "Enable Deep Vision RAG. When true, dynamically extracts specific page images from PDF context and passes them to the VLM during generation."},
				"cite":                 map[string]any{"type": "boolean", "default": false, "description": "Link each answer sentence to the source passage it is closest to (embedding similarity, no prompt change) and return them in `citations` (with stream=true in the event after the last token)."},
				"expand":               map[string]any{"type": "boolean", "description": "HyDE query expansion for the retrieval step (see the search endpoint). Omit to use the saved setting; false also keeps a question in another language than the index untranslated"},
				"tree_search":          map[string]any{"type": "boolean", "description": "Two-stage hybrid + LLM TOC tree navigation for long structured documents. Omit to inherit rag.context.tree_search.enabled; true/false overrides for this request."},
				"temperature":          map[string]any{"type": "number", "format": "float", "description": "Per-request chat temperature override"},
				"rerank":               map[string]any{"type": "boolean", "description": "Per-request reranker override (omit = inherit saved setting)"},
				"rerank_model":         map[string]any{"type": "string", "description": "Per-request reranker model (catalog id or GGUF path)"},
				"rerank_pool":          map[string]any{"type": "integer", "description": "Stage-1 candidate count sent to the reranker"},
				"reranker_config":      map[string]any{"type": "object", "description": "Per-request reranker settings (base_url, max_doc_chars), as in SearchRequest", "properties": map[string]any{"base_url": map[string]any{"type": "string"}, "max_doc_chars": map[string]any{"type": "integer"}}},
				"strict_rerank":        map[string]any{"type": "boolean", "default": false, "description": "Fail the request when reranking errors instead of falling back to first-stage ranking"},
				"context_budget":       map[string]any{"type": "integer", "description": "CELF-knapsack context token budget for this request (> 0 enables budgeted selection)"},
				"context_mode":         map[string]any{"type": "string", "enum": []string{"auto", "expand", "budget", "none"}, "description": "Per-request RAG context-stage mode override (rag.context.mode)"},
				"disable_parent_merge": map[string]any{"type": "boolean", "description": "Ablation: disable parent-section auto-merging for this request"},
				"disable_crossref":     map[string]any{"type": "boolean", "description": "Ablation: disable deterministic cross-reference expansion for this request"},
				"preserve_top_m":       map[string]any{"type": "integer", "description": "Ablation: reserve top-M results before CELF selection (0 disables)"},
			},
		},
		"AskResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"answer": map[string]any{"type": "string"},
				"sources": map[string]any{
					"type":        "array",
					"description": "The passages given to the LLM as context, in prompt order: citation [n] refers to sources[n-1].",
					"items":       refSchema("SearchResult"),
				},
				"citations": map[string]any{
					"type":        "object",
					"description": "Present when cite=true.",
					"properties": map[string]any{
						"sentences": map[string]any{"type": "array", "items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"text": map[string]any{"type": "string"},
								"refs": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "1-based indexes into sources"},
							},
						}},
						"used":     map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
						"coverage": map[string]any{"type": "number", "description": "Share of sentences linked to a source"},
					},
				},
				"query_ms":             map[string]any{"type": "integer", "format": "int64"},
				"warnings":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"budget_report":        map[string]any{"type": "object", "additionalProperties": true, "description": "CELF selection report (present when budgeted context selection ran)"},
				"trace":                map[string]any{"type": "object", "additionalProperties": true, "description": "RAG pipeline trace (present when rag.context.trace is enabled)"},
				"retrieval_path":       map[string]any{"type": "string", "description": "tree or hybrid (present when tree search ran)"},
				"tree_fallback_reason": map[string]any{"type": "string", "description": "Why tree search fell back to hybrid, when applicable"},
			},
		},
		"MultiSearchRequest": map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"query":            map[string]any{"type": "string", "description": "Search query text"},
				"target":           map[string]any{"description": "Target index name or list of target names for client isolation"},
				"targets":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Explicit list of target index names"},
				"index":            map[string]any{"type": "string", "description": "Single target index name"},
				"indexes":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Index names or @tag collections to search (omit for every index exposed to MCP and allowed by GLEANN_TAGS)"},
				"project":          map[string]any{"type": "string", "description": "Project target index shorthand"},
				"top_k":            map[string]any{"type": "integer", "default": 10},
				"hybrid_alpha":     map[string]any{"type": "number", "format": "float", "default": 0.7},
				"min_score":        map[string]any{"type": "number", "format": "float"},
				"rerank":           map[string]any{"type": "boolean", "default": false},
				"rerank_model":     map[string]any{"type": "string"},
				"reranker_config":  map[string]any{"type": "object", "description": "Reranker settings for this request only: base_url (a /v1/rerank server such as llama-server --reranking; always uses the llamacpp engine; a URL other than the configured one needs the admin scope, else 400) and max_doc_chars (cut each candidate to this many characters; 0 = default, -1 = no cut)", "properties": map[string]any{"base_url": map[string]any{"type": "string"}, "max_doc_chars": map[string]any{"type": "integer"}}},
				"metadata_filters": map[string]any{"type": "array", "items": metadataFilterSchema()},
				"filter_logic":     map[string]any{"type": "string", "enum": []string{"and", "or"}, "default": "and"},
				"include_tests":    map[string]any{"type": "boolean", "default": false, "description": "Keep test code at its full score (by default it is demoted)"},
				"kind":             map[string]any{"type": "string", "enum": []string{"all", "code", "docs"}, "default": "all", "description": "Filter by content type"},
				"one_per_file":     map[string]any{"type": "boolean", "default": false, "description": "Return at most one result per source file (widens retrieval first to keep the survivors relevant)"},
				"date_from":        map[string]any{"type": "string", "description": "Only documents dated from this time on: a year, month, day or minute (2026, 2026-11, 2026-11-03, 2026-11-03T09:30). The date of a document is the one stated for it (mail sent, event start, invoice issued), else the one in its file name, else the one in the properties of a PDF, an Office file, a photo or a recording, else when the file was last written"},
				"date_to":          map[string]any{"type": "string", "description": "Only documents dated up to this time, in the same forms; a year or a month includes all of it"},
				"order":            map[string]any{"type": "string", "enum": []string{"newest", "oldest"}, "description": "Return the documents that hold the words of the query by their dates instead of the best first; the query may then be empty, to list documents by date"},
				"doc_prior":        map[string]any{"type": "boolean", "default": false, "description": "Enable opt-in document-level prior fusion and title/source/year boost"},
				"doc_prior_weight": map[string]any{"type": "number", "format": "float", "default": 0.15, "minimum": 0, "maximum": 0.5, "description": "Blend weight for document-level prior fusion when doc_prior is true"},
				"fusion":           map[string]any{"type": "string", "enum": []string{"rrf", "convex", "cc"}, "default": "rrf", "description": "Hybrid score fusion algorithm: rrf (default) or convex (alias: cc)"},
				"adaptive_alpha":   map[string]any{"type": "boolean", "default": false, "description": "Lower the vector weight also for queries with years, amounts, quoted phrases or several numbers or acronyms (identifiers and rare words always lower it)"},
			},
		},
		"MultiSearchResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"results": map[string]any{
					"type":  "array",
					"items": refSchema("MultiSearchResult"),
				},
				"count":    map[string]any{"type": "integer"},
				"query_ms": map[string]any{"type": "integer", "format": "int64"},
				"warnings": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Reranker problems (failed, or skipped candidates). A lexical fallback or index damage is not reported here"},
			},
		},
		"MultiSearchResult": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"index":           map[string]any{"type": "string", "description": "Source index name"},
				"text":            map[string]any{"type": "string"},
				"score":           map[string]any{"type": "number", "format": "float"},
				"id":              map[string]any{"type": "integer", "format": "int64", "description": "Passage ID (vec_slot of the passage listing)"},
				"vector_distance": map[string]any{"type": "number", "format": "float", "description": "Raw vector distance (lower is closer), when the search weighed vectors"},
				"bm25_score":      map[string]any{"type": "number", "format": "float", "description": "Raw BM25 score, when the search had one"},
				"copies":          map[string]any{"type": "integer", "description": "How many further passages have the same text; they are left out"},
				"also_in":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Files of those passages, up to ten"},
				"similar_in":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Files with another version of the passage (nearly the same text), up to ten; they are left out"},
				"reranked":        map[string]any{"type": "boolean", "description": "True when score comes from the reranker"},
				"metadata":        map[string]any{"type": "object", "additionalProperties": true},
				"graph_context":   map[string]any{"type": "object", "additionalProperties": true},
			},
		},
	}
}

// openAPISchemasIndex returns index-building component schemas.
func openAPISchemasIndex() map[string]any {
	return map[string]any{
		// IndexInfo is the subset of gleann.IndexMeta clients rely on; the JSON may
		// carry further bookkeeping fields.
		"IndexInfo": map[string]any{
			"type":                 "object",
			"additionalProperties": true,
			"properties": map[string]any{
				"name":             map[string]any{"type": "string"},
				"backend":          map[string]any{"type": "string"},
				"embedding_model":  map[string]any{"type": "string"},
				"embedding_engine": map[string]any{"type": "string"},
				"dimensions":       map[string]any{"type": "integer"},
				"num_passages":     map[string]any{"type": "integer"},
				"source_dir":       map[string]any{"type": "string"},
				"auto_watch":       map[string]any{"type": "boolean"},
				"tags":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"description":      map[string]any{"type": "string"},
				"mcp_exposed":      map[string]any{"type": "boolean", "description": "Absent means exposed"},
				"lexical_only":     map[string]any{"type": "boolean"},
				"vector_ready":     map[string]any{"type": "boolean"},
				"has_graph":        map[string]any{"type": "boolean"},
				"store_format":     map[string]any{"type": "integer"},
				"created_at":       map[string]any{"type": "string", "format": "date-time"},
				"updated_at":       map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"BuildRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"texts": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Raw text strings to index",
				},
				"items": map[string]any{
					"type":        "array",
					"items":       refSchema("BuildItem"),
					"description": "Structured items with text and metadata",
				},
				"metadata": map[string]any{
					"type":                 "object",
					"additionalProperties": true,
					"description":          "Metadata given to every entry of `texts` (not to `items`)",
				},
				"backend": map[string]any{
					"type":        "string",
					"enum":        []string{"auto", "hnsw", "flat", "diskann", "faiss", "faiss-hybrid"},
					"description": "Vector search backend (default: the configured one)",
				},
				"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tags stored with the index. Under GLEANN_TAGS a new index needs an allowed tag"},
				"description": map[string]any{"type": "string", "description": "Description stored with the index"},
				"mcp_exposed": map[string]any{"type": "boolean", "description": "Whether MCP clients may use the index"},
			},
		},
		"BuildItem": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text":     map[string]any{"type": "string"},
				"metadata": map[string]any{"type": "object", "additionalProperties": true},
			},
		},
		"StoredPassage": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          map[string]any{"type": "integer", "format": "int64", "description": "Internal passage ID (the listing's sort key)"},
				"pid":         map[string]any{"type": "string", "description": "Stable passage ID across rebuilds"},
				"source":      map[string]any{"type": "string", "description": "Source file of the passage"},
				"chunk_index": map[string]any{"type": "integer", "description": "Position of the passage within its source"},
				"vec_slot":    map[string]any{"type": "integer", "format": "int64", "nullable": true, "description": "Position in the vector file, the ID search results carry; null for a lexical-only passage"},
				"kind":        map[string]any{"type": "string", "enum": []string{"code", "prose"}},
				"text":        map[string]any{"type": "string"},
				"metadata":    map[string]any{"type": "object", "additionalProperties": true, "description": "The passage metadata (section_id, section_title, section_path, lang, ...)"},
			},
		},
		"PassageListResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"passages": map[string]any{
					"type":  "array",
					"items": refSchema("StoredPassage"),
				},
				"count":  map[string]any{"type": "integer", "description": "Number of passages in this page"},
				"limit":  map[string]any{"type": "integer", "description": "Effective page size"},
				"offset": map[string]any{"type": "integer"},
			},
		},
		"IndexSection": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"source":           map[string]any{"type": "string"},
				"section_id":       map[string]any{"type": "string"},
				"title":            map[string]any{"type": "string", "description": "section_title, falling back to heading/title"},
				"path":             map[string]any{"type": "string", "description": "Heading breadcrumb, e.g. \"Introduction > Details\""},
				"summary":          map[string]any{"type": "string"},
				"level":            map[string]any{"type": "integer", "description": "Heading level the chunker stored (1 for #); 0 when unknown"},
				"passage_count":    map[string]any{"type": "integer"},
				"first_chunk":      map[string]any{"type": "integer", "description": "First chunk_no of the section within its source"},
				"last_chunk":       map[string]any{"type": "integer"},
				"first_passage_id": map[string]any{"type": "integer", "format": "int64"},
				"last_passage_id":  map[string]any{"type": "integer", "format": "int64"},
			},
		},
		"SectionListResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"sections": map[string]any{
					"type":  "array",
					"items": refSchema("IndexSection"),
				},
				"count":  map[string]any{"type": "integer", "description": "Number of sections in this page"},
				"limit":  map[string]any{"type": "integer", "description": "Effective page size"},
				"offset": map[string]any{"type": "integer"},
			},
		},
	}
}

// openAPISchemasGraph returns graph-related component schemas.
func openAPISchemasGraph() map[string]any {
	return map[string]any{
		"GraphQueryRequest": map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"query":     map[string]any{"type": "string", "enum": []string{"callees", "callers", "symbols_in_file", "impact", "toc"}, "description": "Query type"},
				"symbol":    map[string]any{"type": "string", "description": "Fully qualified symbol name (for callees/callers/impact)"},
				"file":      map[string]any{"type": "string", "description": "File path (for symbols_in_file and toc)"},
				"cypher":    map[string]any{"type": "string", "description": "Removed: type cypher is answered with 400 \"raw Cypher was removed\""},
				"max_depth": map[string]any{"type": "integer", "default": 5, "description": "Max traversal depth for impact analysis"},
			},
		},
		"GraphQueryResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"results": map[string]any{
					"type":  "array",
					"items": refSchema("GraphNode"),
				},
				"count":    map[string]any{"type": "integer"},
				"query_ms": map[string]any{"type": "integer", "format": "int64"},
				"notice":   map[string]any{"type": "string", "description": "Present when the graph was built without tree-sitter and the symbol is not Go code"},
			},
		},
		"ImpactResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"symbol":             map[string]any{"type": "string"},
				"direct_callers":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"transitive_callers": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"test_callers":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Callers in test files, not counted in total_affected"},
				"affected_files":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"depth":              map[string]any{"type": "integer"},
				"total_affected":     map[string]any{"type": "integer"},
				"query_ms":           map[string]any{"type": "integer", "format": "int64"},
				"notice":             map[string]any{"type": "string"},
			},
		},
		"DocumentTOC": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"vpath":       map[string]any{"type": "string"},
				"rpath":       map[string]any{"type": "string"},
				"title":       map[string]any{"type": "string"},
				"summary":     map[string]any{"type": "string"},
				"folder":      map[string]any{"type": "string"},
				"headings":    map[string]any{"type": "array", "items": refSchema("DocumentHeading")},
				"total_nodes": map[string]any{"type": "integer"},
			},
		},
		"DocumentHeading": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":       map[string]any{"type": "string"},
				"title":    map[string]any{"type": "string"},
				"level":    map[string]any{"type": "integer"},
				"summary":  map[string]any{"type": "string"},
				"tokens":   map[string]any{"type": "integer"},
				"children": map[string]any{"type": "array", "items": refSchema("DocumentHeading")},
			},
		},
		"GraphNode": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"fqn":  map[string]any{"type": "string", "description": "Fully qualified name"},
				"name": map[string]any{"type": "string", "description": "Short name"},
				"kind": map[string]any{"type": "string", "description": "Symbol kind (function, method, type, struct, etc.)"},
			},
		},
		"GraphStatsResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":           map[string]any{"type": "string"},
				"db_path":        map[string]any{"type": "string"},
				"available":      map[string]any{"type": "boolean"},
				"file_count":     map[string]any{"type": "integer"},
				"symbol_count":   map[string]any{"type": "integer"},
				"calls_count":    map[string]any{"type": "integer"},
				"declares_count": map[string]any{"type": "integer"},
			},
		},
		"GraphIndexRequest": map[string]any{
			"type":     "object",
			"required": []string{"docs_dir"},
			"properties": map[string]any{
				"docs_dir": map[string]any{"type": "string", "description": "Directory path to index"},
				"module":   map[string]any{"type": "string", "description": "Ignored (kept for compatibility): the Go module is read from go.mod in docs_dir"},
			},
		},
	}
}

// openAPISchemasMemory returns Memory Engine component schemas.
func openAPISchemasMemory() map[string]any {
	return map[string]any{
		"MemoryGraphNode": map[string]any{
			"type":     "object",
			"required": []string{"id", "type"},
			"properties": map[string]any{
				"id":         map[string]any{"type": "string", "description": "Globally unique, stable node identifier (e.g. UUID or slug)"},
				"type":       map[string]any{"type": "string", "description": "Semantic class of the node (e.g. requirement, concept, code_symbol)"},
				"content":    map[string]any{"type": "string", "description": "Natural-language text used to generate the vector embedding. Omit if no vector search is needed."},
				"attributes": map[string]any{"type": "object", "additionalProperties": true, "description": "Arbitrary key-value metadata persisted as JSON"},
			},
		},
		"MemoryGraphEdge": map[string]any{
			"type":     "object",
			"required": []string{"from", "to", "relation_type"},
			"properties": map[string]any{
				"from":          map[string]any{"type": "string", "description": "Source node ID"},
				"to":            map[string]any{"type": "string", "description": "Destination node ID"},
				"relation_type": map[string]any{"type": "string", "description": "Semantic edge label (e.g. DEPENDS_ON, IMPLEMENTS, RELATED_TO)"},
				"weight":        map[string]any{"type": "number", "format": "double", "default": 1.0, "description": "Optional edge strength"},
				"attributes":    map[string]any{"type": "object", "additionalProperties": true, "description": "Arbitrary edge metadata"},
			},
		},
		"GraphInjectionPayload": map[string]any{
			"type":        "object",
			"description": "Bulk upsert payload for the Memory Engine. Nodes and edges are processed inside a single SQLite transaction.",
			"properties": map[string]any{
				"nodes": map[string]any{
					"type":  "array",
					"items": refSchema("MemoryGraphNode"),
				},
				"edges": map[string]any{
					"type":  "array",
					"items": refSchema("MemoryGraphEdge"),
				},
			},
		},
		"DeleteEdgeRequest": map[string]any{
			"type":     "object",
			"required": []string{"from", "to", "relation_type"},
			"properties": map[string]any{
				"from":          map[string]any{"type": "string", "description": "Source node ID"},
				"to":            map[string]any{"type": "string", "description": "Destination node ID"},
				"relation_type": map[string]any{"type": "string", "description": "Edge label to remove"},
			},
		},
		"TraverseRequest": map[string]any{
			"type":     "object",
			"required": []string{"start_id"},
			"properties": map[string]any{
				"start_id": map[string]any{"type": "string", "description": "ID of the starting Entity node"},
				"depth":    map[string]any{"type": "integer", "default": 1, "minimum": 0, "maximum": 10, "description": "Maximum traversal depth (hops). Capped at 10."},
			},
		},
		"TraverseResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"nodes": map[string]any{
					"type":  "array",
					"items": refSchema("MemoryGraphNode"),
				},
				"edges": map[string]any{
					"type":  "array",
					"items": refSchema("MemoryGraphEdge"),
				},
				"count": map[string]any{"type": "integer", "description": "Number of nodes returned"},
			},
		},
	}
}

// openAPISchemasBlocks returns Memory Block component schemas.
func openAPISchemasBlocks() map[string]any {
	return map[string]any{
		"MemoryBlock": map[string]any{
			"type":        "object",
			"description": "A single persisted memory entry in the hierarchical SQLite store.",
			"properties": map[string]any{
				"id":               map[string]any{"type": "string", "description": "Unique block identifier (content-derived hash)"},
				"tier":             map[string]any{"type": "string", "enum": []string{"short", "medium", "long"}, "description": "Storage tier"},
				"label":            map[string]any{"type": "string", "description": "Semantic label (e.g. user_preference, project_fact)"},
				"content":          map[string]any{"type": "string", "description": "The memory content"},
				"source":           map[string]any{"type": "string", "description": "Origin: user, api, mcp_agent, auto_summary, system"},
				"tags":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Searchable tags"},
				"metadata":         map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Arbitrary key-value metadata"},
				"created_at":       map[string]any{"type": "string", "format": "date-time"},
				"updated_at":       map[string]any{"type": "string", "format": "date-time"},
				"expires_at":       map[string]any{"type": "string", "format": "date-time", "nullable": true, "description": "Expiration time (null = never)"},
				"scope":            map[string]any{"type": "string", "description": "Isolation scope; absent = global"},
				"char_limit":       map[string]any{"type": "integer", "description": "Maximum characters of content; absent = unlimited"},
				"repo":             map[string]any{"type": "string"},
				"paths":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"symbols":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"commit":           map[string]any{"type": "string"},
				"suspect":          map[string]any{"type": "boolean", "description": "The underlying code changed or the fact is doubtful"},
				"stale_reason":     map[string]any{"type": "string"},
				"confirms":         map[string]any{"type": "integer"},
				"conflicts":        map[string]any{"type": "integer"},
				"access_count":     map[string]any{"type": "integer"},
				"last_accessed_at": map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"BlockAddRequest": map[string]any{
			"type":     "object",
			"required": []string{"content"},
			"properties": map[string]any{
				"content":      map[string]any{"type": "string", "description": "The fact or knowledge to store"},
				"tier":         map[string]any{"type": "string", "enum": []string{"short", "medium", "long"}, "default": "long", "description": "Storage tier"},
				"label":        map[string]any{"type": "string", "description": "Semantic label for search/grouping"},
				"source":       map[string]any{"type": "string", "description": "Origin tag (default: api)"},
				"tags":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"metadata":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"expires_in":   map[string]any{"type": "string", "example": "24h", "description": "Duration (e.g. 24h, 7d, 2w). Omit for no expiry."},
				"char_limit":   map[string]any{"type": "integer", "description": "Maximum characters of content (0 = server default)"},
				"paths":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Provenance file paths"},
				"symbols":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Provenance symbol names/FQNs"},
				"commit":       map[string]any{"type": "string", "description": "Provenance commit hash"},
				"suspect":      map[string]any{"type": "boolean", "description": "Mark the block as suspect/stale"},
				"stale_reason": map[string]any{"type": "string"},
				"scope":        map[string]any{"type": "string", "description": "Isolation scope (e.g. conversation or project ID). Normalized on write (slash padding stripped); 'all'/'*' stores a global block when unrestricted and is rejected (403) against a restricted X-Gleann-Target header."},
				"target":       map[string]any{"type": "string", "description": "Client target isolation (alias for scope)"},
				"repo":         map[string]any{"type": "string", "description": "Provenance repository identifier (normalized on write)"},
			},
		},
		"MemoryStats": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"short_term_count":  map[string]any{"type": "integer", "description": "Number of in-memory short-term blocks"},
				"medium_term_count": map[string]any{"type": "integer", "description": "Number of persisted medium-term blocks"},
				"long_term_count":   map[string]any{"type": "integer", "description": "Number of persisted long-term blocks"},
				"total_count":       map[string]any{"type": "integer"},
				"disk_size_bytes":   map[string]any{"type": "integer", "format": "int64", "description": "SQLite database size in bytes"},
			},
		},
		"ContextWindow": map[string]any{
			"type":        "object",
			"description": "Compiled memory context ready for LLM injection.",
			"properties": map[string]any{
				"short_term":  map[string]any{"type": "array", "items": refSchema("MemoryBlock")},
				"medium_term": map[string]any{"type": "array", "items": refSchema("MemoryBlock")},
				"long_term":   map[string]any{"type": "array", "items": refSchema("MemoryBlock")},
				"summaries": map[string]any{
					"type":  "array",
					"items": refSchema("MemorySummary"),
				},
			},
		},
		"MemorySummary": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"conversation_id": map[string]any{"type": "string"},
				"title":           map[string]any{"type": "string"},
				"content":         map[string]any{"type": "string"},
				"message_count":   map[string]any{"type": "integer"},
				"index_names":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"model":           map[string]any{"type": "string"},
				"created_at":      map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"Failure": map[string]any{
			"type":        "object",
			"description": "A recorded command failure with its fix.",
			"properties": map[string]any{
				"id":         map[string]any{"type": "string", "description": "Unique block identifier (command+error signature derived hash)"},
				"tier":       map[string]any{"type": "string", "enum": []string{"long"}, "description": "Storage tier (failures are always long-term)"},
				"label":      map[string]any{"type": "string", "description": "Label: always 'failure'"},
				"content":    map[string]any{"type": "string", "description": "The error text"},
				"source":     map[string]any{"type": "string", "description": "Origin: failure"},
				"created_at": map[string]any{"type": "string", "format": "date-time"},
				"updated_at": map[string]any{"type": "string", "format": "date-time"},
				"confirms":   map[string]any{"type": "integer", "description": "Number of times this failure was confirmed"},
				"metadata": map[string]any{
					"type":        "object",
					"description": "Structured failure metadata",
					"properties": map[string]any{
						"failure.command":   map[string]any{"type": "string", "description": "The command that failed"},
						"failure.error":     map[string]any{"type": "string", "description": "The error text"},
						"failure.fix":       map[string]any{"type": "string", "description": "The fix that resolved the failure"},
						"failure.signature": map[string]any{"type": "string", "description": "Normalized error signature for deduplication"},
					},
				},
				"paths":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "File paths involved in the failure"},
				"symbols": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Symbol names involved in the failure"},
				"scope":   map[string]any{"type": "string", "description": "Isolation scope"},
				"repo":    map[string]any{"type": "string", "description": "Repository identifier"},
			},
		},
		"FailureAddRequest": map[string]any{
			"type":     "object",
			"required": []string{"command", "error"},
			"properties": map[string]any{
				"command": map[string]any{"type": "string", "description": "The command that failed"},
				"error":   map[string]any{"type": "string", "description": "The error text produced by the failing command"},
				"fix":     map[string]any{"type": "string", "description": "The fix that resolved the failure"},
				"paths":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "File paths involved in the failure"},
				"symbols": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Symbol names/FQNs involved in the failure"},
				"scope":   map[string]any{"type": "string", "description": "Isolation scope (e.g. repository or conversation ID). Empty records a global failure. Must agree with ?scope= / X-Gleann-Target."},
				"repo":    map[string]any{"type": "string", "description": "Provenance repository identifier. When scope is empty, scope defaults to repo. A sentinel ('all'/'*') repo never creates a literal 'all' scope."},
			},
		},
		"FailureListResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"failures": map[string]any{
					"type":  "array",
					"items": refSchema("Failure"),
				},
				"count": map[string]any{"type": "integer"},
			},
		},
	}
}

// openAPISchemasConversations returns conversation-related component schemas.
func openAPISchemasConversations() map[string]any {
	return map[string]any{
		// Conversation mirrors pkg/conversations.Conversation, the full object
		// GET and PUT /api/conversations/{id} return.
		"Conversation": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string", "description": "Full conversation ID (SHA-1)"},
				"title":   map[string]any{"type": "string", "description": "Conversation title"},
				"indexes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "gleann index names (one or more)"},
				"model":   map[string]any{"type": "string", "description": "LLM model used"},
				"messages": map[string]any{"type": "array", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"role":    map[string]any{"type": "string", "enum": []string{"system", "user", "assistant"}},
						"content": map[string]any{"type": "string"},
					},
				}},
				"created_at": map[string]any{"type": "string", "format": "date-time"},
				"updated_at": map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"ConversationSummary": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":            map[string]any{"type": "string", "description": "Full conversation ID (SHA-1)"},
				"short_id":      map[string]any{"type": "string", "description": "First 8 chars of the ID"},
				"title":         map[string]any{"type": "string", "description": "Conversation title"},
				"model":         map[string]any{"type": "string", "description": "LLM model used"},
				"indexes":       map[string]any{"type": "string", "description": "Comma-separated index names"},
				"message_count": map[string]any{"type": "integer", "description": "Total number of messages"},
				"created_at":    map[string]any{"type": "string", "format": "date-time"},
				"updated_at":    map[string]any{"type": "string", "format": "date-time"},
			},
		},
	}
}

// openAPISchemasWebhooks returns webhook-related component schemas.
func openAPISchemasWebhooks() map[string]any {
	return map[string]any{
		"Webhook": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url":    map[string]any{"type": "string"},
				"events": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Event types: build_complete, index_deleted, *"},
				"secret": map[string]any{"type": "string", "description": "Masked as ******** in every answer"},
			},
		},
		"WebhookRegisterRequest": map[string]any{
			"type":     "object",
			"required": []string{"url", "events"},
			"properties": map[string]any{
				"url":    map[string]any{"type": "string", "description": "Endpoint URL to receive POST notifications"},
				"events": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Event types to subscribe to: build_complete, index_deleted, *"},
				"secret": map[string]any{"type": "string", "description": "Optional secret for HMAC-SHA256 payload signing (X-Gleann-Signature header)"},
			},
		},
	}
}

// openAPISchemasProxy returns OpenAI-compatible proxy component schemas.
func openAPISchemasProxy() map[string]any {
	return map[string]any{
		"ChatCompletionRequest": map[string]any{
			"type":     "object",
			"required": []string{"model", "messages"},
			"properties": map[string]any{
				"model":       map[string]any{"type": "string", "example": "gleann/my-docs", "description": "gleann/<index> for RAG, gleann/ for pure LLM"},
				"messages":    map[string]any{"type": "array", "items": refSchema("ChatMessage"), "description": "Conversation history + latest user message"},
				"stream":      map[string]any{"type": "boolean", "default": false, "description": "Enable SSE streaming"},
				"temperature": map[string]any{"type": "number", "format": "float"},
				"max_tokens":  map[string]any{"type": "integer"},
			},
		},
		"ChatMessage": map[string]any{
			"type":     "object",
			"required": []string{"role", "content"},
			"properties": map[string]any{
				"role": map[string]any{"type": "string", "enum": []string{"system", "user", "assistant"}},
				"content": map[string]any{
					"description": "Text, or a list of parts. Outside pass-through mode only text parts are accepted",
					"oneOf": []map[string]any{
						{"type": "string"},
						{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
							"type": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}}}},
					},
				},
			},
		},
		"ChatCompletionResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string"},
				"object":  map[string]any{"type": "string", "example": "chat.completion"},
				"created": map[string]any{"type": "integer"},
				"model":   map[string]any{"type": "string"},
				"choices": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"index":         map[string]any{"type": "integer"},
							"message":       refSchema("ChatMessage"),
							"finish_reason": map[string]any{"type": "string", "description": "As the LLM server reported it, e.g. stop or length"},
						},
					},
				},
			},
		},
		"ModelObject": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          map[string]any{"type": "string", "example": "gleann/my-docs"},
				"object":      map[string]any{"type": "string", "example": "model"},
				"created":     map[string]any{"type": "integer"},
				"owned_by":    map[string]any{"type": "string", "example": "gleann"},
				"description": map[string]any{"type": "string", "description": "What choosing the model does; for gleann/ it is pass-through to the LLM with no retrieval"},
			},
		},
		"ModelList": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"object": map[string]any{"type": "string", "example": "list"},
				"data":   map[string]any{"type": "array", "items": refSchema("ModelObject")},
			},
		},
	}
}

// openAPISchemasErrors returns error-related component schemas.
func openAPISchemasErrors() map[string]any {
	return map[string]any{
		"Error": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"error": map[string]any{"type": "string"},
			},
		},
		"ErrorResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"error": map[string]any{"type": "string", "description": "Human-readable error message"},
			},
		},
		"RateLimitError": map[string]any{
			"type":        "object",
			"description": "Returned when a client exceeds the per-IP rate limit (token bucket: default 60 req/s sustained, 120 burst). Configure via GLEANN_RATE_LIMIT / GLEANN_RATE_BURST env vars. The Retry-After header indicates how many seconds to wait.",
			"properties": map[string]any{
				"error": map[string]any{"type": "string", "example": "rate limit exceeded — slow down"},
			},
		},
		"TimeoutError": map[string]any{
			"type":        "object",
			"description": "Returned when a request exceeds the per-endpoint context deadline. Configure via GLEANN_TIMEOUT_ASK_S, GLEANN_TIMEOUT_SEARCH_S, GLEANN_TIMEOUT_BUILD_S, GLEANN_TIMEOUT_DEFAULT_S env vars. SSE streams bypass the timeout.",
			"properties": map[string]any{
				"error": map[string]any{"type": "string", "example": "request timed out — try a shorter query or increase GLEANN_TIMEOUT_*_S"},
			},
		},
	}
}

// openAPISchemasA2A returns A2A Protocol component schemas.
func openAPISchemasA2A() map[string]any {
	return map[string]any{
		"AgentCard": map[string]any{
			"type":        "object",
			"description": "A2A Agent Card — self-describing manifest published at /.well-known/agent-card.json for agent discovery.",
			"properties": map[string]any{
				"name":                map[string]any{"type": "string"},
				"description":         map[string]any{"type": "string"},
				"version":             map[string]any{"type": "string"},
				"documentationUrl":    map[string]any{"type": "string"},
				"iconUrl":             map[string]any{"type": "string"},
				"defaultInputModes":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"defaultOutputModes":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"supportedInterfaces": map[string]any{"type": "array", "items": refSchema("AgentInterface")},
				"capabilities":        refSchema("AgentCapabilities"),
				"skills":              map[string]any{"type": "array", "items": refSchema("AgentSkill")},
				"securitySchemes":     map[string]any{"type": "object", "additionalProperties": true, "description": "gleannBearer (HTTP bearer)"},
				"security":            map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
			},
		},
		"AgentInterface": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url":             map[string]any{"type": "string"},
				"protocolBinding": map[string]any{"type": "string"},
				"protocolVersion": map[string]any{"type": "string"},
			},
		},
		"AgentCapabilities": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"streaming":         map[string]any{"type": "boolean"},
				"pushNotifications": map[string]any{"type": "boolean"},
			},
		},
		"AgentSkill": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          map[string]any{"type": "string"},
				"name":        map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"},
				"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"examples":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"inputModes":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"outputModes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		"A2ASendMessageRequest": map[string]any{
			"type":     "object",
			"required": []string{"message"},
			"properties": map[string]any{
				"message":  refSchema("A2AMessage"),
				"metadata": map[string]any{"type": "object", "additionalProperties": true, "description": "Optional: skill (skill ID), target / index / project (index name), symbol (code-analysis), llm_model and llm_provider (ask-rag). Read here, not inside message."},
			},
		},
		"A2AMessage": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"messageId": map[string]any{"type": "string"},
				"role":      map[string]any{"type": "string", "example": "ROLE_USER"},
				"parts":     map[string]any{"type": "array", "items": refSchema("A2APart")},
			},
		},
		"A2APart": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text":      map[string]any{"type": "string"},
				"mediaType": map[string]any{"type": "string"},
				"file": map[string]any{"type": "object", "description": "File attachment", "properties": map[string]any{
					"name":     map[string]any{"type": "string"},
					"mimeType": map[string]any{"type": "string"},
					"bytes":    map[string]any{"type": "string", "description": "Base64-encoded content"},
				}},
			},
		},
		"A2AError": map[string]any{
			"type": "object",
			"properties": map[string]any{"error": map[string]any{"type": "object", "properties": map[string]any{
				"code":    map[string]any{"type": "integer"},
				"status":  map[string]any{"type": "string", "example": "INVALID_ARGUMENT"},
				"message": map[string]any{"type": "string"},
			}}},
		},
		"A2ATask": map[string]any{
			"type":        "object",
			"description": "A2A Task — the core unit of work in the A2A protocol.",
			"properties": map[string]any{
				"id":        map[string]any{"type": "string"},
				"contextId": map[string]any{"type": "string"},
				"status": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"state":     map[string]any{"type": "string", "enum": []string{"TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED", "TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_INPUT_REQUIRED"}},
						"message":   refSchema("A2AMessage"),
						"timestamp": map[string]any{"type": "string"},
					},
				},
				"artifacts": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"artifactId": map[string]any{"type": "string"},
							"name":       map[string]any{"type": "string"},
							"parts":      map[string]any{"type": "array", "items": refSchema("A2APart")},
						},
					},
				},
				"history": map[string]any{"type": "array", "items": refSchema("A2AMessage")},
			},
		},
	}
}

// openAPISchemasUnifiedMemory returns Unified Memory component schemas.
func openAPISchemasUnifiedMemory() map[string]any {
	return map[string]any{
		"UnifiedIngestRequest": map[string]any{
			"type":        "object",
			"description": "Ingest facts and relationships into unified memory.",
			"properties": map[string]any{
				"facts": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"content"},
						"properties": map[string]any{
							"content":    map[string]any{"type": "string", "description": "The knowledge to store"},
							"tags":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"label":      map[string]any{"type": "string", "description": "Short label (auto-truncated from content if omitted)"},
							"tier":       map[string]any{"type": "string", "enum": []string{"short", "medium", "long"}, "default": "short"},
							"metadata":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Arbitrary key-value metadata"},
							"expires_in": map[string]any{"type": "string", "description": "TTL (e.g. \"24h\", \"7d\", \"2w\")"},
							"char_limit": map[string]any{"type": "integer", "description": "Per-block character limit (0 = unlimited)"},
						},
					},
				},
				"relationships": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"from", "to", "relation"},
						"properties": map[string]any{
							"from":       map[string]any{"type": "string", "description": "Source entity"},
							"to":         map[string]any{"type": "string", "description": "Target entity"},
							"relation":   map[string]any{"type": "string", "description": "Edge type (e.g. DEPENDS_ON, IMPLEMENTS)"},
							"weight":     map[string]any{"type": "number", "default": 1.0},
							"index":      map[string]any{"type": "string", "description": "Target index (default: first available)"},
							"attributes": map[string]any{"type": "object", "additionalProperties": true, "description": "Edge metadata"},
						},
					},
				},
				"scope":   map[string]any{"type": "string", "description": "Isolate facts to a conversation/agent scope (default: global)"},
				"project": map[string]any{"type": "string", "description": "Project shorthand: sets scope to 'project:{name}' and defaults relationship index to this name"},
				"target":  map[string]any{"type": "string", "description": "Target project/index alias for client isolation"},
			},
		},
		"UnifiedIngestResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"facts_stored":  map[string]any{"type": "integer"},
				"edges_created": map[string]any{"type": "integer"},
				"fact_ids":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"errors":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		"UnifiedRecallRequest": map[string]any{
			"type":     "object",
			"required": []string{"query"},
			"properties": map[string]any{
				"query":     map[string]any{"type": "string", "description": "Natural-language recall query"},
				"scope":     map[string]any{"type": "string", "description": "Restrict block search to scope"},
				"index":     map[string]any{"type": "string", "description": "Index for vector + graph search"},
				"layers":    map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"blocks", "graph", "vector"}}, "description": "Memory layers to query (default: all)"},
				"top_k":     map[string]any{"type": "integer", "default": 5, "description": "Max results per layer (graph: at most 256 nodes and 512 edges)"},
				"depth":     map[string]any{"type": "integer", "default": 2, "maximum": 10, "description": "Graph traversal depth"},
				"format":    map[string]any{"type": "string", "enum": []string{"json", "context"}, "default": "json", "description": "Output format (context = pre-formatted for LLM injection)"},
				"tier":      map[string]any{"type": "string", "enum": []string{"short", "medium", "long"}, "description": "Filter blocks by tier"},
				"tags":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Filter blocks by tags (AND logic)"},
				"after":     map[string]any{"type": "string", "description": "Filter blocks created after (RFC3339 or duration like \"24h\")"},
				"before":    map[string]any{"type": "string", "description": "Filter blocks created before (RFC3339 or duration like \"7d\")"},
				"relations": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Filter graph edges by relation types"},
				"project":   map[string]any{"type": "string", "description": "Project shorthand: sets scope to 'project:{name}' and index to matching name"},
				"target":    map[string]any{"type": "string", "description": "Target project/index alias for client isolation"},
			},
		},
		"UnifiedRecallResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query":   map[string]any{"type": "string"},
				"blocks":  map[string]any{"type": "array", "items": refSchema("RecallBlock")},
				"graph":   refSchema("RecallGraph"),
				"vector":  map[string]any{"type": "array", "items": refSchema("RecallHit")},
				"context": map[string]any{"type": "string", "description": "Pre-formatted context for LLM injection (when format=context)"},
			},
		},
		"RecallBlock": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":         map[string]any{"type": "string"},
				"tier":       map[string]any{"type": "string"},
				"label":      map[string]any{"type": "string"},
				"content":    map[string]any{"type": "string"},
				"tags":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"scope":      map[string]any{"type": "string"},
				"metadata":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"created_at": map[string]any{"type": "string", "format": "date-time"},
				"source":     map[string]any{"type": "string"},
			},
		},
		"RecallGraph": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"nodes": map[string]any{"type": "array", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":      map[string]any{"type": "string"},
						"type":    map[string]any{"type": "string"},
						"content": map[string]any{"type": "string"},
					},
				}},
				"edges": map[string]any{"type": "array", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"from":     map[string]any{"type": "string"},
						"to":       map[string]any{"type": "string"},
						"relation": map[string]any{"type": "string"},
						"weight":   map[string]any{"type": "number"},
					},
				}},
			},
		},
		"RecallHit": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"content":  map[string]any{"type": "string"},
				"source":   map[string]any{"type": "string"},
				"score":    map[string]any{"type": "number"},
				"chunk_id": map[string]any{"type": "integer"},
			},
		},
	}
}

// openAPISchemasTasks returns background task component schemas.
func openAPISchemasTasks() map[string]any {
	return map[string]any{
		"BackgroundTask": map[string]any{
			"type":        "object",
			"description": "Background task status and metadata.",
			"properties": map[string]any{
				"id":         map[string]any{"type": "string"},
				"type":       map[string]any{"type": "string", "enum": []string{"AutoIndex", "ReIndex", "Custom"}},
				"index":      map[string]any{"type": "string", "description": "The index the task works on, if it is about one"},
				"status":     map[string]any{"type": "string", "enum": []string{"queued", "running", "completed", "failed"}},
				"progress":   map[string]any{"type": "number", "description": "Completion percentage 0.0 – 1.0"},
				"message":    map[string]any{"type": "string", "description": "Human-readable status message"},
				"error":      map[string]any{"type": "string"},
				"created_at": map[string]any{"type": "string", "format": "date-time"},
				"started_at": map[string]any{"type": "string", "format": "date-time"},
				"ended_at":   map[string]any{"type": "string", "format": "date-time"},
			},
		},
	}
}

// openAPISchemasPacks returns knowledge pack component schemas.
func openAPISchemasPacks() map[string]any {
	return map[string]any{
		"PackManifest": map[string]any{
			"type":        "object",
			"description": "Knowledge pack manifest as declared in pack.yaml.",
			"properties": map[string]any{
				"id":             map[string]any{"type": "string", "description": "Unique pack identifier (e.g. `crops-tr`)"},
				"version":        map[string]any{"type": "string", "description": "Semantic version string"},
				"schema_version": map[string]any{"type": "integer", "description": "Pack schema version (bumped on breaking manifest changes)"},
				"locale":         map[string]any{"type": "string", "description": "BCP 47 language tag (e.g. `tr`)"},
				"title":          map[string]any{"type": "string", "description": "Human-readable display name"},
				"description":    map[string]any{"type": "string"},
				"tier":           map[string]any{"type": "string", "description": "Access tier (free or pro)"},
				"content_files":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "YAML data file names relative to pack directory"},
				"license":        map[string]any{"type": "string"},
				"search": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"fields":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Item fields used for substring search"},
						"semantic": map[string]any{"type": "boolean", "description": "Whether semantic (vector) search is available for this pack"},
					},
				},
				"app_hints": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"app_id":    map[string]any{"type": "string"},
							"required":  map[string]any{"type": "boolean"},
							"auto_load": map[string]any{"type": "boolean"},
						},
					},
					"description": "Per-app metadata hints (required, auto_load, etc.)",
				},
			},
		},
	}
}

// metadataFilterSchema is one metadata_filters item: the keys of
// gleann.MetadataFilter, which the search handlers decode strictly.
func metadataFilterSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"required":             []string{"field", "operator"},
		"additionalProperties": false,
		"properties": map[string]any{
			"field":    map[string]any{"type": "string"},
			"operator": map[string]any{"type": "string", "enum": []string{"eq", "ne", "gt", "gte", "lt", "lte", "in", "nin", "contains", "startswith", "endswith", "exists"}},
			"value":    map[string]any{"description": "Operand. For in and nin it must be a JSON array (null or a scalar answers 400); for gt, gte, lt and lte a finite number; for exists a boolean (true when omitted; ext and extension are derived, an empty extension counts as absent)"},
		},
	}
}
