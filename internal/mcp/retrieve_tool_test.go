package mcp

import (
	"context"
	"reflect"
	"testing"

	"github.com/tevfik/gleann/internal/retrieval"
	"github.com/tevfik/gleann/pkg/gleann"
)

func newRetrieveServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("GLEANN_TAGS", "")
	dir := t.TempDir()
	emb := &testBudgetEmbedder{dim: 4}
	glCfg := gleann.DefaultConfig()
	glCfg.IndexDir = dir
	glCfg.Backend = "hnsw"
	ctx := context.Background()
	build := func(name string, items []gleann.Item) {
		t.Helper()
		b, err := gleann.NewBuilder(glCfg, emb)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Build(ctx, name, items); err != nil {
			t.Fatal(err)
		}
	}
	build("alpha", []gleann.Item{
		{Text: "apple pie recipe with cinnamon", Metadata: map[string]any{"source": "recipes.md"}},
		{Text: "apple tart recipe", Metadata: map[string]any{"source": "tart.md"}},
	})
	build("beta", []gleann.Item{
		{Text: "apple bread recipe", Metadata: map[string]any{"source": "bread.md"}},
	})
	s := NewServer(Config{
		IndexDir:          dir,
		EmbeddingProvider: "custom",
		EmbeddingModel:    "test-model",
		ToolsProfile:      "full",
	})
	s.embedder = emb
	t.Cleanup(s.Close)
	return s
}

func paginateRetrieve(t *testing.T, srv *Server, name string, opts ...gleann.SearchOption) []gleann.SearchResult {
	t.Helper()
	s, release, err := srv.acquireSearcher(name)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	rs, err := s.Search(context.Background(), "apple", opts...)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestRetrieve_SingleAndMultiMatchesSharedPipeline(t *testing.T) {
	srv := newRetrieveServer(t)
	ctx := context.Background()

	res := callParityTool(t, srv, "gleann_retrieve", map[string]any{
		"indexes": []any{"alpha"}, "query": "apple", "top_k": 2.0, "hybrid_alpha": 0.0,
	})
	if res.IsError {
		t.Fatalf("single retrieve error: %v", res.StructuredContent)
	}
	got, ok := res.StructuredContent.(retrievePayload)
	if !ok {
		t.Fatalf("retrieve structured type = %T", res.StructuredContent)
	}
	alphaHits := paginateRetrieve(t, srv, "alpha", gleann.WithTopK(2), gleann.WithHybridAlpha(0))
	want := retrieval.Build(retrieval.BuildInput{
		PerIndex: map[string][]gleann.SearchResult{"alpha": alphaHits},
		Names:    []string{"alpha"}, Single: true, Alpha: 0,
	})
	if got.Context != want.Context || !reflect.DeepEqual(got.Sources, want.Sources) || len(got.Passages) != len(want.Passages) {
		t.Fatalf("single retrieve mismatch:\ngot  context=%q sources=%+v\nwant context=%q sources=%+v", got.Context, got.Sources, want.Context, want.Sources)
	}
	if len(got.Sources) == 0 || got.Sources[0].Index != "alpha" {
		t.Errorf("sources = %+v", got.Sources)
	}

	// Multi-index: options feed the same search calls and shared ranking/format.
	res2 := callParityTool(t, srv, "gleann_retrieve", map[string]any{
		"indexes": []any{"alpha", "beta"}, "query": "apple",
		"top_k": 2.0, "hybrid_alpha": 0.0, "max_context_chars": 120.0, "cover": true,
	})
	if res2.IsError {
		t.Fatalf("multi retrieve error: %v", res2.StructuredContent)
	}
	got2, ok := res2.StructuredContent.(retrievePayload)
	if !ok {
		t.Fatalf("multi structured type = %T", res2.StructuredContent)
	}
	betaHits := paginateRetrieve(t, srv, "beta", gleann.WithTopK(2), gleann.WithHybridAlpha(0))
	want2 := retrieval.Build(retrieval.BuildInput{
		PerIndex: map[string][]gleann.SearchResult{"alpha": alphaHits, "beta": betaHits},
		Names:    []string{"alpha", "beta"}, Single: false, Alpha: 0,
		K: 2, MaxChars: 120, Cover: retrieval.DefaultCoverConfig(),
	})
	if got2.Context != want2.Context || !reflect.DeepEqual(got2.Sources, want2.Sources) {
		t.Fatalf("multi retrieve mismatch:\ngot  context=%q sources=%+v\nwant context=%q sources=%+v", got2.Context, got2.Sources, want2.Context, want2.Sources)
	}
	if len(got2.Sources) > 2 {
		t.Errorf("top_k=2 returned %d sources", len(got2.Sources))
	}

	// retrieval_query overrides the search query without changing the payload shape.
	res3 := callParityTool(t, srv, "gleann_retrieve", map[string]any{
		"indexes": []any{"alpha"}, "query": "zzz unrelated", "retrieval_query": "apple",
		"hybrid_alpha": 0.0,
	})
	if res3.IsError {
		t.Fatalf("retrieval_query error: %v", res3.StructuredContent)
	}
	got3 := res3.StructuredContent.(retrievePayload)
	if got3.Context == "" || len(got3.Passages) == 0 {
		t.Errorf("retrieval_query did not use override: %+v", got3)
	}
	_ = ctx
}

func TestRetrieve_SkipsFailedIndexesAndValidatesArguments(t *testing.T) {
	srv := newRetrieveServer(t)
	res := callParityTool(t, srv, "gleann_retrieve", map[string]any{
		"indexes": []any{"alpha", "ghost"}, "query": "apple", "hybrid_alpha": 0.0,
	})
	if res.IsError {
		t.Fatalf("multi with missing index should skip: %v", res.StructuredContent)
	}
	got := res.StructuredContent.(retrievePayload)
	if len(got.Skipped) != 1 || got.Skipped[0].Index != "ghost" || got.Skipped[0].Reason != "not found" {
		t.Errorf("skipped = %+v", got.Skipped)
	}
	if got.Context == "" {
		t.Error("existing index was not searched")
	}

	// Single missing index is a structured not_found error.
	missing := callParityTool(t, srv, "gleann_retrieve", map[string]any{
		"indexes": []any{"ghost"}, "query": "apple",
	})
	if !missing.IsError || missing.StructuredContent.(mcpErrorEnvelope).Error.Code != mcpErrNotFound {
		t.Errorf("single missing = %#v", missing.StructuredContent)
	}

	for _, tc := range []struct {
		name string
		args map[string]any
		code string
	}{
		{"missing indexes", map[string]any{"query": "apple"}, mcpErrInvalidArgument},
		{"missing query", map[string]any{"indexes": []any{"alpha"}}, mcpErrInvalidArgument},
		{"bad alpha", map[string]any{"indexes": []any{"alpha"}, "query": "apple", "hybrid_alpha": 1.5}, mcpErrInvalidArgument},
		{"bad cover", map[string]any{"indexes": []any{"alpha"}, "query": "apple", "cover": "yes"}, mcpErrInvalidArgument},
		{"bad max chars", map[string]any{"indexes": []any{"alpha"}, "query": "apple", "max_context_chars": -1.0}, mcpErrInvalidArgument},
		{"bad top_k", map[string]any{"indexes": []any{"alpha"}, "query": "apple", "top_k": 0.0}, mcpErrInvalidArgument},
		{"unknown kind", map[string]any{"indexes": []any{"alpha"}, "query": "apple", "kind": "audio"}, mcpErrInvalidArgument},
	} {
		r := callParityTool(t, srv, "gleann_retrieve", tc.args)
		if !r.IsError {
			t.Errorf("%s: expected tool error", tc.name)
			continue
		}
		env, ok := r.StructuredContent.(mcpErrorEnvelope)
		if !ok || env.Error.Code != tc.code {
			t.Errorf("%s: error = %#v, want code %q", tc.name, r.StructuredContent, tc.code)
		}
	}
}
