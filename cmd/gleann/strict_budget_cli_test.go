package main

import (
	"testing"
)

func TestCLISearchStrictRerankAndStrictEmbeddingExitNonZero(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()

	// Build an index against the fake Ollama server.
	r := e.run("index", "build", "strictidx", "--docs", e.Docs, "--no-report", "--no-agents", "--yes")
	wantExit(t, r, 0)

	// 1. --strict-rerank with a provider that fails (ollama has no rerank API) must exit 1.
	r = e.run("search", "strictidx", "what does this code do", "--rerank", "--rerank-provider", "ollama", "--strict-rerank")
	wantExit(t, r, 1)
	mustContain(t, "strict rerank error", r.Err, "strict mode")

	// 2. --strict-embedding when the embedding host is unreachable (BM25-only fallback) must exit 1.
	r = e.run("search", "strictidx", "what does this code do", "--host", "http://127.0.0.1:1", "--strict-embedding")
	wantExit(t, r, 1)
	mustContain(t, "strict embedding error", r.Err, "--strict-embedding")

	// 3. `gleann ask --context-budget 500` runs cleanly and logs CELF budget telemetry on stderr.
	r = e.run("ask", "strictidx", "summarize the guide", "--context-budget", "500", "--no-cache")
	wantExit(t, r, 0)
	mustContain(t, "budgeted context telemetry", r.Err, "Budgeted context (CELF/")
}
