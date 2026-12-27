package gleann

import (
	"context"
	"testing"
)

func TestResolveRerankerConfig_EIFDefaults(t *testing.T) {
	cfg := DefaultConfig()
	cfg.SearchConfig.RerankerConfig.Provider = RerankerEIF
	rc := ResolveRerankerConfig(cfg, "")
	if rc.Pool != DefaultEIFRerankPool || rc.MaxDocChars != DefaultEIFRerankChars || !rc.autoCodeChars || rc.Model != DefaultEIFRerankModel {
		t.Fatalf("eif defaults = %+v", rc)
	}
	// A chosen model is used as is; explicit pool and length win.
	cfg.SearchConfig.RerankerConfig.Pool, cfg.SearchConfig.RerankerConfig.MaxDocChars = 7, 900
	rc = ResolveRerankerConfig(cfg, "my.gguf")
	if rc.autoCodeChars || rc.Model != "my.gguf" || rc.Pool != 7 || rc.MaxDocChars != 900 {
		t.Fatalf("explicit settings = %+v", rc)
	}
	// Server rerankers keep scoring every candidate in full.
	cfg = DefaultConfig()
	cfg.SearchConfig.RerankerConfig.Provider = RerankerJina
	rc = ResolveRerankerConfig(cfg, "")
	if rc.Pool != 0 || rc.MaxDocChars != 0 || rc.autoCodeChars {
		t.Fatalf("server defaults = %+v", rc)
	}
}

// poolReranker reverses its input and prefers a pool size.
type poolReranker struct {
	reverseReranker
	pool int
}

func (p *poolReranker) PreferredPool() int { return p.pool }

func TestRerankStage_PreferredPool(t *testing.T) {
	rr := &poolReranker{pool: 4}
	rerankStage(context.Background(), rr, "how does it work", stageInput(10), 3, SearchConfig{})
	if len(rr.got) != 4 {
		t.Fatalf("pool = %d, want the reranker's 4", len(rr.got))
	}
	rerankStage(context.Background(), rr, "how does it work", stageInput(10), 3, SearchConfig{RerankPool: 6})
	if len(rr.got) != 6 {
		t.Fatalf("pool = %d, want the request's 6", len(rr.got))
	}
}

// The built-in reranker decides alone about documents, and together with the
// first stage about source code. One model serves both.
func TestRerankEIF_BlendsOnCode(t *testing.T) {
	oldRank := eifRank
	t.Cleanup(func() { eifRank = oldRank })
	var used string
	scores := []float32{-3, -1, 4, 2} // the reranker's order: 3, 4, 2, 1
	eifRank = func(_ context.Context, model, _ string, docs []string) ([]float32, error) {
		used = model
		return scores[:len(docs)], nil
	}
	candidates := func(ext string) []SearchResult {
		out := make([]SearchResult, 4)
		for i := range out {
			out[i] = SearchResult{ID: int64(i + 1), Metadata: map[string]any{"source": "a" + ext}}
		}
		return out
	}
	cfg := DefaultConfig()
	cfg.SearchConfig.RerankerConfig.Provider = RerankerEIF
	for _, c := range []struct {
		ext, model string
		want       []int64
	}{
		{".pdf", "", []int64{3, 4, 2, 1}},
		{".go", "", []int64{3, 1, 2, 4}},
		{".go", "mine.gguf", []int64{3, 1, 2, 4}},
	} {
		rc := ResolveRerankerConfig(cfg, c.model)
		in := candidates(c.ext)
		got, err := NewReranker(rc).rerankEIF(context.Background(), "q", in, 0)
		if err != nil {
			t.Fatal(err)
		}
		if used != rc.Model {
			t.Errorf("%+v: model %q, want %q", c, used, rc.Model)
		}
		for i, r := range got {
			if r.ID != c.want[i] {
				t.Errorf("%+v: place %d is %d, want %d", c, i+1, r.ID, c.want[i])
			}
			if i > 0 && r.Score > got[i-1].Score {
				t.Errorf("%+v: scores rise at place %d", c, i+1)
			}
		}
		if in[0].Score != 0 || in[0].ID != 1 {
			t.Errorf("%+v: the input was changed", c)
		}
	}
}
