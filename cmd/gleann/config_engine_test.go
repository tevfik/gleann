package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

const engineConfigJSON = `{
  "embedding_provider": "ollama", "completed": true,
  "use_mmap": false, "searcher_cache_budget": "100MB", "task_eviction_age_hours": 99,
  "batch_size": 9, "concurrency": 3,
  "hnsw_config": {"m": 7, "ef_construction": 77, "ef_search": 33, "vector_dtype": "f16", "use_heuristic": false, "distance_metric": "cosine"},
  "diskann_config": {"r": 11, "l": 12, "alpha": 1.5, "pq_dim": 4, "pq_centroids": 16, "search_l": 50, "search_pq_rerank": 5, "distance_metric": "cosine", "use_mmap": false},
  "faiss_config": {"index_type": "ivf_pq", "pq_sub_dim": 8, "nlist": 10, "nprobe": 2}
}`

func engineConfig(t *testing.T, file string, args ...string) gleann.Config {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("GLEANN_CONFIG_DIR", dir)
	for _, v := range []string{"GLEANN_MMAP", "GLEANN_SEARCHER_CACHE_BUDGET"} {
		if _, ok := os.LookupEnv(v); !ok {
			t.Setenv(v, "")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := getConfig(args)
	applySavedConfig(&cfg, args)
	return cfg
}

func TestEngineKeysAreReadFromConfig(t *testing.T) {
	c := engineConfig(t, engineConfigJSON)
	if c.UseMmap == nil || *c.UseMmap || c.MmapEnabled() {
		t.Errorf("use_mmap false ignored: %v", c.UseMmap)
	}
	if c.SearcherCacheBudget < 100_000_000 || c.TaskEvictionAgeHours != 99 || c.BatchSize != 9 || c.Concurrency != 3 {
		t.Errorf("budget %d, eviction %d, batch %d, concurrency %d", c.SearcherCacheBudget, c.TaskEvictionAgeHours, c.BatchSize, c.Concurrency)
	}
	h := c.HNSWConfig
	if h.M != 7 || h.EfConstruction != 77 || h.EfSearch != 33 || h.VectorDType != "f16" || h.UseHeuristic || h.DistanceMetric != "cosine" {
		t.Errorf("hnsw_config: %+v", h)
	}
	want := gleann.DiskANNConfig{R: 11, L: 12, Alpha: 1.5, PQDim: 4, PQCentroids: 16, SearchL: 50, SearchPQRerank: 5, DistanceMetric: "cosine"}
	if c.DiskANNConfig != want {
		t.Errorf("diskann_config: %+v", c.DiskANNConfig)
	}
	if c.FAISSConfig != (gleann.FAISSConfig{IndexType: "ivf_pq", PQSubDim: 8, NList: 10, NProbe: 2}) {
		t.Errorf("faiss_config: %+v", c.FAISSConfig)
	}
}

func TestEngineKeysAbsentKeepDefaults(t *testing.T) {
	c, def := engineConfig(t, `{"completed": true, "hnsw_config": {"m": 16}, "diskann_config": {}}`), gleann.DefaultConfig()
	def.HNSWConfig.M = 16
	if c.HNSWConfig != def.HNSWConfig || c.DiskANNConfig != def.DiskANNConfig || c.FAISSConfig != def.FAISSConfig || c.UseMmap != nil || c.SearcherCacheBudget != 0 || c.BatchSize != 0 {
		t.Errorf("defaults changed: %+v", c)
	}
	// Per-backend false is told apart from absent.
	if c := engineConfig(t, `{"hnsw_config": {"use_mmap": false}}`); c.HNSWConfig.UseMmap || !c.DiskANNConfig.UseMmap {
		t.Errorf("hnsw_config.use_mmap false: %+v", c.HNSWConfig)
	}
}

func TestEngineKeysOutOfRangeKeepDefaults(t *testing.T) {
	c := engineConfig(t, `{"batch_size": -1, "searcher_cache_budget": -5,
	  "hnsw_config": {"m": -3, "ef_search": 0, "prune_keep_fraction": 4, "distance_metric": "x", "vector_dtype": "f8"},
	  "diskann_config": {"alpha": 0.2, "pq_centroids": 1000}, "faiss_config": {"index_type": "nope"}}`)
	def := gleann.DefaultConfig()
	if c.HNSWConfig != def.HNSWConfig || c.DiskANNConfig != def.DiskANNConfig || c.FAISSConfig != def.FAISSConfig || c.BatchSize != 0 || c.SearcherCacheBudget != 0 {
		t.Errorf("out-of-range values applied: %+v", c)
	}
}

func TestEngineKeysFlagsAndEnvWin(t *testing.T) {
	c := engineConfig(t, engineConfigJSON, "--ef-search", "64", "--batch-size=5", "--concurrency", "1", "--metric", "ip",
		"--diskann-r", "32", "--diskann-l", "33", "--diskann-alpha", "1.1", "--pq-dim", "2", "--pq-centroids", "8", "--search-l", "9", "--search-pq-rerank", "1")
	if c.HNSWConfig.EfSearch != 64 || c.BatchSize != 5 || c.Concurrency != 1 || c.HNSWConfig.DistanceMetric != "ip" || c.HNSWConfig.M != 7 {
		t.Errorf("flags lost: %+v batch %d concurrency %d", c.HNSWConfig, c.BatchSize, c.Concurrency)
	}
	if d := c.DiskANNConfig; d.R != 32 || d.L != 33 || d.Alpha != 1.1 || d.PQDim != 2 || d.PQCentroids != 8 || d.SearchL != 9 || d.SearchPQRerank != 1 {
		t.Errorf("diskann flags lost: %+v", d)
	}
	if c := engineConfig(t, `{"use_mmap": true}`, "--no-mmap"); c.MmapEnabled() {
		t.Error("--no-mmap lost to use_mmap true")
	}
	if c := engineConfig(t, `{"hnsw_config": {"prune_embeddings": false}}`, "--prune", "0.3"); !c.HNSWConfig.PruneEmbeddings || c.HNSWConfig.PruneKeepFraction != 0.3 {
		t.Errorf("--prune lost: %+v", c.HNSWConfig)
	}
	if c := engineConfig(t, `{"storage_mode": "store", "hnsw_config": {"prune_embeddings": true}}`); c.HNSWConfig.PruneEmbeddings {
		t.Error("storage_mode store must win over prune_embeddings")
	}
	t.Setenv("GLEANN_MMAP", "1")
	t.Setenv("GLEANN_SEARCHER_CACHE_BUDGET", "0")
	if c := engineConfig(t, engineConfigJSON); !c.MmapEnabled() || c.SearcherCacheBudget != 0 {
		t.Errorf("environment lost: mmap %v budget %d", c.MmapEnabled(), c.SearcherCacheBudget)
	}
}

// A save of settings the screens show keeps the keys they do not show.
func TestSavesKeepEngineKeys(t *testing.T) {
	engineConfig(t, engineConfigJSON)
	path := filepath.Join(os.Getenv("GLEANN_CONFIG_DIR"), "config.json")
	read := func() map[string]any {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]any{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	before := read()
	if err := tui.UpdateConfig(func(c *tui.OnboardResult) { c.TopK = 7 }); err != nil {
		t.Fatal(err)
	}
	if err := tui.SaveConfig(tui.OnboardResult{Completed: true, LLMModel: "m"}); err != nil {
		t.Fatal(err)
	}
	after := read()
	for _, k := range []string{"use_mmap", "searcher_cache_budget", "task_eviction_age_hours", "batch_size", "concurrency", "hnsw_config", "diskann_config", "faiss_config"} {
		if !reflect.DeepEqual(before[k], after[k]) {
			t.Errorf("%s changed by a save: %v -> %v", k, before[k], after[k])
		}
	}
}
