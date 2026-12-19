package server

import "github.com/tevfik/gleann/pkg/gleann"

// effectiveTreeSearch resolves the request's tree-search setting: explicit
// per-request true/false wins, otherwise rag.context.tree_search.enabled from
// config applies, and absent config keeps the historical opt-in default off.
func effectiveTreeSearch(req askRequest, cfg gleann.Config) bool {
	if req.TreeSearch != nil {
		return *req.TreeSearch
	}
	return cfg.RAG != nil && cfg.RAG.Context.TreeSearch.Enabled
}

// treeSearchConfigFor projects the shared rag.context.tree_search settings
// onto the runtime TreeSearchConfig for one index. Zero MaxSelectedSections
// leaves TreeSearchConfig's default (3) in place.
func treeSearchConfigFor(cfg gleann.Config, indexName string) gleann.TreeSearchConfig {
	out := gleann.TreeSearchConfig{
		IndexDir:              cfg.IndexDir,
		PreserveHybridAnchors: 3,
	}
	if cfg.RAG != nil {
		out.Mode = cfg.RAG.Context.TreeSearch.Mode
		out.PreserveHybridAnchors = cfg.RAG.Context.TreeSearch.HybridAnchors
		if cfg.RAG.Context.TreeSearch.MaxSections > 0 {
			out.MaxSelectedSections = cfg.RAG.Context.TreeSearch.MaxSections
		}
	}
	if indexName != "" {
		out.IndexNames = []string{indexName}
	}
	return out
}
