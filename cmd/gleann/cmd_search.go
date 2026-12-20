package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// printSearchUsage prints `gleann search --help`. Every flag of searchFlags
// appears here: a flag the parser accepts but the help hides is undiscoverable.
// TestSearchHelpCoversAllFlags fails when the two drift apart.
func printSearchUsage() {
	fmt.Printf(`Usage: gleann search <name[,name2,...]|--all> <query> [options]

Semantic vector search across one or more indexes.

Arguments:
  <name>                  Name of the index (or comma-separated names, e.g. core,px4)
  <query>                 Search query text

Options:
  --all                   Search across all existing indexes
  --top-k <N>             Number of top results to return (default: %d)
  --graph                 Enrich results with callers/callees and document context
  --one-per-file          Return at most one result per file
  --include-tests         Include tests and fixtures in the results
  --kind <kind>           Only results of this content kind: code, docs, or all (default)
  --filter <expr>         Keep only results whose metadata matches 'field op value'
                          (repeatable). Operators: eq, ne, gt, gte, lt, lte, in,
                          nin, contains, startswith, endswith, exists; the value
                          may be omitted for exists (--filter 'lang exists';
                          'lang exists false' keeps passages without it).
                          The value is everything after the operator, verbatim: a
                          string ('version eq 1.10' compares "1.10"), a number for
                          gt/gte/lt/lte, a JSON array for in/nin. Quote it to keep
                          edge spaces: 'title eq "a  b "'. Operators are lower case.
  --explain               Show why each result matched: most important segments
                          and BM25 term weights (~70 ms per result)
  --json                  Output results as JSON

Hybrid ranking:
  --no-hybrid             Disable BM25 lexical scoring (hybrid search is on by default)
  --hybrid <alpha>        Vector vs BM25 weight: 0 = lexical only, 1 = vector only
                          (default: 0.7)
  --hybrid-alpha <alpha>  Alias of --hybrid for one request
  --doc-prior             Enable document-level prior fusion and title/source/year boost
  --doc-prior-weight <w>  Blend weight for --doc-prior in [0, 0.5] (default: 0.15)
  --fusion <mode>         Hybrid fusion method: rrf (default) or convex (alias: cc)
  --adaptive-alpha        Lower vector weight automatically for identifiers/numeric queries
  --bm25f                 Experimental: field-weighted multi-column FTS5 BM25F scoring (title/section/body)
  --neighbor-window <N>   Experimental (not recommended): expand each top-K hit with ±N same-section neighbors (0-3, default: 0)

Reranking:
  --rerank                Rerank results with a cross-encoder
  --no-rerank             Do not rerank, even when the saved settings enable it
  --strict-rerank         Fail with exit code 1 if the reranker errors instead of falling back
  --rerank-model <m>      Reranker model (default: saved reranker settings)
  --rerank-url <url>      Rerank through a /v1/rerank server (e.g. llama-server --reranking)
  --rerank-chars <N>      Cut each candidate to N characters for the reranker (0 = default, -1 = no cut)
  --rerank-window         Experimental: center reranker truncation around highest-density query matches (default: prefix)
  --rerank-provider <p>   Reranker provider: auto, eif, llamacpp, ollama, jina, cohere, voyage
  --rerank-pool <N>       Candidates sent to the reranker (default: 20 for the built-in
                          reranker, max(4*top-k, 50) for a server)

Query expansion (HyDE):
  --expand                HyDE: an LLM sketches the code for the question and the
                          search uses it too (+1-3 s; best for "how/where" questions)
  --no-expand             Do not expand, even when the saved settings enable it
  --expand-model <m>      LLM for --expand (default: expand_model setting or chat model)

Embeddings (must match the index):
  --model <m>             Embedding model (default: bge-m3 or the saved config)
  --code-model, --code-embedding-model <m>
                          Code embedding model
  --code-provider, --code-embedding-provider <p>
                          Embedding provider override for code indexes
  --doc-model, --docs-model, --doc-embedding-model <m>
                          Documentation embedding model
  --doc-provider, --docs-provider, --doc-embedding-provider <p>
                          Embedding provider override for documentation indexes
  --provider <p>          Embedding provider: ollama (default), openai, llamacpp, eif (-tags eif), gemini, native (-tags native)
  --strict-embedding      Fail with exit code 1 if embeddings are unavailable and search falls back to BM25-only
  --host <url>            Ollama server URL (default: saved config / OLLAMA_HOST)
  --ollama-api-key <key>  Optional Ollama API key (env: OLLAMA_API_KEY)
  --openai-base-url <url> OpenAI-compatible endpoint for --provider openai and --expand
  --llm-provider <p>      LLM provider for --expand: ollama (default), openai, anthropic, eif (-tags eif)
  --llm-model <m>         LLM for --expand (default: saved chat model)
  --api-key <key>         API key for the --expand LLM (overrides saved keys)
  --base-url <url>        LLM endpoint for --expand (overrides the saved endpoint)

Index settings (shared with gleann index build):
  --index-dir <dir>       Index directory (default: ~/.gleann/indexes)
  --backend <name>        Vector backend to open the index with: hnsw, diskann, faiss
  --storage <mode>        How vectors are kept: store (fast search, default) or
                          recompute (small index, slower search; HNSW only)
  --no-mmap               Read index files without memory mapping
  --metric <m>            Distance metric: l2 (default), cosine, ip
  --ef-search <N>         HNSW search breadth (default: 128)
  --search-l <N>          DiskANN search list size
  --search-pq-rerank <N>  DiskANN PQ rerank candidates
  --pq-dim <N>            DiskANN product-quantization dimensions
  --pq-centroids <N>      DiskANN product-quantization centroids
  --diskann-r <N>         DiskANN graph out-degree
  --diskann-l <N>         DiskANN graph build breadth
  --diskann-alpha <a>     DiskANN graph pruning factor
  --signatures, --signatures-only
                          Index-time: embed only code signatures and docstrings
  --enrich-doc-context    Index-time: prepend compact doc title and table caption/unit prefixes
  --chunk-size <N>        Index-time chunk size in characters
  --chunk-overlap <N>     Index-time chunk overlap in characters
  --batch-size <N>        Index-time embedding batch size
  --concurrency <N>       Index-time embedding parallelism
  --prune <fraction>      Index-time: keep this fraction of HNSW vectors and
                          recompute the rest per search

Other:
  --quiet                 Suppress status messages
  --top <N>               Accepted for old scripts; use --top-k (ignored)
  -h, --help              Show this help message

Examples:
  gleann search core "auth middleware"
  gleann search px4,core "ekf estimation" --rerank --no-expand
  gleann search --all "PID controller" --one-per-file --graph
  gleann search core "rate limiter" --filter 'lang eq go' --filter 'kind eq code'
`, gleann.DefaultConfig().SearchConfig.TopK)
}

func cmdSearch(args []string) {
	if len(args) < 2 || wantsHelpIn(args, searchFlags) {
		if wantsHelpIn(args, searchFlags) {
			printSearchUsage()
			return
		}
		fmt.Fprintln(os.Stderr, "usage: gleann search <name[,name2,...]|--all> <query>")
		exitFunc(1)
	}

	rejectUnknownFlags("search", args, searchFlags)

	name := args[0]
	query := stripSearchFlags(args[1:])
	if strings.TrimSpace(query) == "" {
		fmt.Fprintln(os.Stderr, "error: no query given (usage: gleann search <name[,name2,...]|--all> <query>)")
		exitFunc(2)
	}

	// Validate --filter before any backend init so a typo fails fast.
	filters, err := parseCLIFilters(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
		exitFunc(2)
	}

	config := getConfig(args)
	asJSON := hasFlag(args, "--json")
	searchAll := hasFlag(args, "--all")

	applySavedConfig(&config, args)
	config.EmbedderResolver = defaultEmbedderResolver(config)

	if err := initLlamaCPPQuiet(context.Background(), &config, hasFlag(args, "--quiet")); err != nil {
		fmt.Fprintf(os.Stderr, "error initializing llamacpp: %v\n", err)
		exitFunc(1)
	}

	embedder := newEmbedder(config)

	searcher := gleann.NewSearcher(config, embedder)

	// Set up BM25 hybrid scoring by default (disable with --no-hybrid).
	if hasFlag(args, "--no-hybrid") {
		searcher.SetScorer(nil)
	}

	// Rerank with --rerank or when enabled in the settings (--no-rerank turns it off).
	// The reranker is passed per request, so multi-index searches (which
	// open their own searchers) rerank too.
	var reranker gleann.Reranker
	if wantRerank(config, args) {
		reranker = gleann.NewReranker(rerankerConfigFromFlags(config, args))
		config.SearchConfig.UseReranker = true
	}

	ctx := context.Background()

	// Build common search options.
	var searchOpts []gleann.SearchOption
	if wantExpand(config, args) {
		// Per-request expander so multi-index searches use it too.
		searchOpts = append(searchOpts, gleann.WithQueryExpander(newQueryExpander(searcher, args, config)))
	}
	if reranker != nil {
		searchOpts = append(searchOpts, gleann.WithCustomReranker(reranker), gleann.WithReranker(true))
	}
	if hasFlag(args, "--graph") {
		searchOpts = append(searchOpts, gleann.WithGraphContext(true))
	}
	if hasFlag(args, "--no-hybrid") {
		searchOpts = append(searchOpts, gleann.WithHybridAlpha(1.0))
	} else if alphaStr := getFlag(args, "--hybrid-alpha"); alphaStr != "" {
		if alpha, err := strconv.ParseFloat(alphaStr, 32); err == nil {
			searchOpts = append(searchOpts, gleann.WithHybridAlpha(float32(alpha)))
		}
	}
	if v := getFlag(args, "--rerank-pool"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			searchOpts = append(searchOpts, gleann.WithRerankPool(n))
		}
	}
	if hasFlag(args, "--strict-rerank") {
		searchOpts = append(searchOpts, gleann.WithStrictRerank(true))
	}
	if hasFlag(args, "--one-per-file") {
		searchOpts = append(searchOpts, gleann.WithOnePerFile(true))
	}
	if hasFlag(args, "--doc-prior") {
		searchOpts = append(searchOpts, gleann.WithDocPrior(true))
	}
	if v := getFlag(args, "--doc-prior-weight"); v != "" {
		w, err := strconv.ParseFloat(v, 32)
		if err != nil || w < 0 || w > 0.5 {
			fmt.Fprintf(os.Stderr, "error: --doc-prior-weight must be a number between 0 and 0.5, got %q\n", v)
			exitFunc(2)
		}
		searchOpts = append(searchOpts, gleann.WithDocPriorWeight(float32(w)))
	}
	if fusion := getFlag(args, "--fusion"); fusion != "" {
		if !gleann.IsValidFusionMode(fusion) {
			fmt.Fprintf(os.Stderr, "error: --fusion must be rrf or convex, got %q\n", fusion)
			exitFunc(2)
		}
		searchOpts = append(searchOpts, gleann.WithFusion(gleann.NormalizeFusionMode(fusion)))
	}
	if hasFlag(args, "--adaptive-alpha") {
		searchOpts = append(searchOpts, gleann.WithAdaptiveAlpha(true))
	}
	if hasFlag(args, "--bm25f") {
		searchOpts = append(searchOpts, gleann.WithBM25F(true))
	}
	if v := getFlag(args, "--neighbor-window"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 3 {
			fmt.Fprintf(os.Stderr, "error: --neighbor-window must be an integer between 0 and 3, got %q\n", v)
			exitFunc(2)
		}
		searchOpts = append(searchOpts, gleann.WithNeighborWindow(n))
	}
	if hasFlag(args, "--include-tests") {
		searchOpts = append(searchOpts, gleann.WithIncludeTests(true))
	}
	if kind := getFlag(args, "--kind"); kind != "" {
		searchOpts = append(searchOpts, gleann.WithKind(kind))
	}
	if len(filters) > 0 {
		searchOpts = append(searchOpts, gleann.WithMetadataFilter(filters...))
	}

	// Multi-index search: comma-separated names, --all, or auto-expanded dual index (<name>-code, <name>-docs).
	names := strings.Split(name, ",")
	if !searchAll && len(names) == 1 {
		idxPath := filepath.Join(config.IndexDir, name)
		if _, err := os.Stat(idxPath); os.IsNotExist(err) {
			codeIdx := filepath.Join(config.IndexDir, name+"-code")
			docsIdx := filepath.Join(config.IndexDir, name+"-docs")
			var autoNames []string
			if _, err := os.Stat(codeIdx); err == nil {
				autoNames = append(autoNames, name+"-code")
			}
			if _, err := os.Stat(docsIdx); err == nil {
				autoNames = append(autoNames, name+"-docs")
			}
			if len(autoNames) > 0 {
				names = autoNames
			}
		}
	}
	if searchAll || len(names) > 1 {
		var indexNames []string
		if !searchAll {
			indexNames = names
		}
		// indexNames == nil means "all indexes"

		if hasFlag(args, "--explain") {
			stderrf(args, "note: --explain works for a single index only; showing results without explanations\n")
		}
		start := time.Now()
		multiResults, err := gleann.SearchMultiple(ctx, config, embedder, indexNames, query, searchOpts...)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error in multi-search: %v\n", err)
			exitFunc(1)
		}
		elapsed := time.Since(start)

		if asJSON {
			data, _ := json.MarshalIndent(multiResults, "", "  ")
			fmt.Println(string(data))
			return
		}

		fmt.Printf("🔍 Multi-index results for %q (%d results in %s):\n\n", query, len(multiResults), elapsed.Round(time.Millisecond))
		for i, result := range multiResults {
			text := result.Text
			if len(text) > 200 {
				text = text[:200] + "..."
			}
			fmt.Printf("[%d] Score: %.4f  Index: %s\n", i+1, result.Score, result.Index)
			fmt.Printf("    %s\n\n", strings.ReplaceAll(text, "\n", "\n    "))
		}
		return
	}

	// Single-index search.
	if err := searcher.Load(ctx, name); err != nil {
		fmt.Fprintf(os.Stderr, "error loading index: %v\n", err)
		exitFunc(1)
	}
	defer searcher.Close()

	start := time.Now()
	var searchStatus gleann.SearchStatus
	results, err := searcher.Search(ctx, query, append(searchOpts, gleann.WithSearchStatus(&searchStatus))...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error searching: %v\n", err)
		exitFunc(1)
	}
	elapsed := time.Since(start)
	if lw := searchStatus.LexicalWarning(); lw != "" {
		fmt.Fprintf(os.Stderr, "note: %s\n", lw)
		if hasFlag(args, "--strict-embedding") {
			fmt.Fprintf(os.Stderr, "error: embedding fallback rejected (--strict-embedding)\n")
			exitFunc(1)
			return
		}
	}

	// --explain: occlusion-based segment importance + BM25 term breakdown.
	var explanations []*gleann.Explanation
	if hasFlag(args, "--explain") {
		explanations = make([]*gleann.Explanation, len(results))
		for i, r := range results {
			exp, err := searcher.ExplainResult(ctx, query, r, gleann.ExplainOptions{})
			if err != nil {
				fmt.Fprintf(os.Stderr, "explain: %v\n", err)
				break
			}
			explanations[i] = exp
		}
	}

	if asJSON {
		var data []byte
		if explanations != nil {
			type explained struct {
				gleann.SearchResult
				Explanation *gleann.Explanation `json:"explanation,omitempty"`
			}
			out := make([]explained, len(results))
			for i, r := range results {
				out[i] = explained{SearchResult: r, Explanation: explanations[i]}
			}
			data, _ = json.MarshalIndent(out, "", "  ")
		} else {
			data, _ = json.MarshalIndent(results, "", "  ")
		}
		fmt.Println(string(data))
		return
	}

	fmt.Printf("🔍 Results for %q (%d results in %s):\n\n", query, len(results), elapsed.Round(time.Millisecond))
	for i, result := range results {
		fmt.Printf("[%d] Score: %.4f\n", i+1, result.Score)
		if explanations != nil && explanations[i] != nil {
			printExplanation(result, explanations[i])
			continue
		}
		text := result.Text
		if len(text) > 200 {
			text = text[:200] + "..."
		}
		fmt.Printf("    %s\n\n", strings.ReplaceAll(text, "\n", "\n    "))

		// Show graph context if available.
		if result.GraphContext != nil && len(result.GraphContext.Symbols) > 0 {
			fmt.Printf("    📊 Graph Context:\n")
			for _, sym := range result.GraphContext.Symbols {
				fmt.Printf("      • %s (%s)\n", sym.FQN, sym.Kind)
				if len(sym.Callers) > 0 {
					fmt.Printf("        ← callers: %s\n", strings.Join(sym.Callers, ", "))
				}
				if len(sym.Callees) > 0 {
					fmt.Printf("        → callees: %s\n", strings.Join(sym.Callees, ", "))
				}
			}
			fmt.Println()
		}
	}
}

// printExplanation shows where a result matches: the passage's source, the
// most important segments (by drop in similarity when removed) and the BM25
// contribution of each query term.
func printExplanation(r gleann.SearchResult, e *gleann.Explanation) {
	src := getMetaStr(r.Metadata, "source")
	if src == "" {
		src = getMetaStr(r.Metadata, "file")
	}
	fmt.Printf("    %s  (similarity %.3f)\n", src, e.Similarity)
	for i, sg := range e.Segments {
		if i == 2 || (i > 0 && sg.Delta <= 0) {
			break
		}
		// Passage text carries its own source line numbers ("12|..."), so
		// only the importance is printed here.
		fmt.Printf("    ▸ Δ%+.3f\n", sg.Delta)
		text := sg.Text
		if len(text) > 300 {
			text = text[:300] + "..."
		}
		fmt.Printf("      %s\n", strings.ReplaceAll(text, "\n", "\n      "))
	}
	var hit, miss []string
	for _, t := range e.Terms {
		if t.TF > 0 {
			hit = append(hit, fmt.Sprintf("%s ×%d (%.2f)", t.Term, t.TF, t.Score))
		} else {
			miss = append(miss, t.Term)
		}
	}
	if len(hit) > 0 {
		fmt.Printf("    BM25 terms: %s\n", strings.Join(hit, ", "))
	}
	if len(miss) > 0 {
		fmt.Printf("    missing terms: %s\n", strings.Join(miss, ", "))
	}
	fmt.Println()
}

// wantRerank reports whether a search reranks: --rerank, or the saved
// rerank_enabled setting unless --no-rerank is given.
func wantRerank(config gleann.Config, args []string) bool {
	if hasFlag(args, "--no-rerank") {
		return false
	}
	return hasFlag(args, "--rerank") || config.SearchConfig.UseReranker
}

// rerankerConfigFromFlags builds the reranker config for --rerank: the saved
// reranker settings (gleann.ResolveRerankerConfig) with the flags on top.
// --rerank-model and --rerank-provider override the model and the engine.
// --rerank-url names a /v1/rerank server (llama-server --reranking,
// Jina-compatible): unless --rerank-provider says otherwise it is the llamacpp
// engine, whatever engine is saved (a REST request behaves the same).
// --rerank-chars cuts each candidate to that many characters (-1 = no cut).
func rerankerConfigFromFlags(config gleann.Config, args []string) gleann.RerankerConfig {
	model := getFlag(args, "--rerank-model")
	rc := &config.SearchConfig.RerankerConfig
	if p := getFlag(args, "--rerank-provider"); p != "" {
		rc.Provider = gleann.RerankerProvider(p)
	}
	if url := getFlag(args, "--rerank-url"); url != "" {
		rc.BaseURL = strings.TrimRight(url, "/")
		if getFlag(args, "--rerank-provider") == "" {
			// A URL from the command line means a llama-server style server,
			// as it does in a REST request, and no saved key goes to it.
			rc.Provider = gleann.RerankerLlamacpp
			rc.APIKey = ""
		}
	}
	if v := getFlag(args, "--rerank-chars"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= -1 {
			rc.MaxDocChars = n
		} else {
			fmt.Fprintf(os.Stderr, "warning: --rerank-chars %q is not a whole number >= -1; ignored\n", v)
		}
	}
	if hasFlag(args, "--rerank-window") {
		rc.QueryBiasedWindow = true
	}
	return gleann.ResolveRerankerConfig(config, model)
}

// stripSearchFlags returns the query text from the arguments after the index
// name, dropping flags and (only for value-taking flags) their values.
// "--" ends flag parsing; "--flag=value" is a single token.
func stripSearchFlags(args []string) string {
	parts := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			parts = append(parts, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			if !strings.Contains(a, "=") && searchFlags[a] {
				i++
			}
			continue
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}
