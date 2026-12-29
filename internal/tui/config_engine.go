package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/tevfik/gleann/internal/cfgfile"
	"github.com/tevfik/gleann/pkg/gleann"
)

// engineSettings are the gleann.Config keys config.json may hold that no settings screen shows. They stay out of
// OnboardResult's JSON, so a save from setup, the settings screens or `gleann config set` leaves them in the file as
// they are (internal/cfgfile touches only the keys it is given). nil means absent: false and 0 are values.
type engineSettings struct {
	UseMmap              *bool     `json:"use_mmap"`
	SearcherCacheBudget  *byteSize `json:"searcher_cache_budget"`
	TaskEvictionAgeHours *int      `json:"task_eviction_age_hours"`
	BatchSize            *int      `json:"batch_size"`
	Concurrency          *int      `json:"concurrency"`
	HNSW                 struct {
		M                 *int     `json:"m"`
		EfConstruction    *int     `json:"ef_construction"`
		EfSearch          *int     `json:"ef_search"`
		MaxLevel          *int     `json:"max_level"`
		UseMmap           *bool    `json:"use_mmap"`
		UseHeuristic      *bool    `json:"use_heuristic"`
		PruneEmbeddings   *bool    `json:"prune_embeddings"`
		PruneKeepFraction *float64 `json:"prune_keep_fraction"`
		DistanceMetric    *string  `json:"distance_metric"`
		VectorDType       *string  `json:"vector_dtype"`
	} `json:"hnsw_config"`
	DiskANN struct {
		R              *int     `json:"r"`
		L              *int     `json:"l"`
		Alpha          *float64 `json:"alpha"`
		PQDim          *int     `json:"pq_dim"`
		PQCentroids    *int     `json:"pq_centroids"`
		SearchL        *int     `json:"search_l"`
		SearchPQRerank *int     `json:"search_pq_rerank"`
		DistanceMetric *string  `json:"distance_metric"`
		UseMmap        *bool    `json:"use_mmap"`
	} `json:"diskann_config"`
	FAISS struct {
		IndexType *string `json:"index_type"`
		PQSubDim  *int    `json:"pq_sub_dim"`
		NList     *int    `json:"nlist"`
		NProbe    *int    `json:"nprobe"`
	} `json:"faiss_config"`
}

// byteSize is a number of bytes, or a string such as "500MB" (gleann.ParseByteSize).
type byteSize int64

func (b *byteSize) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		n, err := gleann.ParseByteSize(s)
		if err != nil {
			return err
		}
		*b = byteSize(n)
		return nil
	}
	var n int64
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	*b = byteSize(n)
	return nil
}

// ApplyEngineTo copies the saved engine settings (memory mapping, searcher cache budget, task eviction age, embedding
// batching and the hnsw_config, diskann_config and faiss_config objects) into cfg. flagSet reports whether a
// command-line flag was given (nil: none was); a value set by a flag or by GLEANN_MMAP or
// GLEANN_SEARCHER_CACHE_BUDGET is kept. Call it before Config.ApplyStorageMode, since storage_mode wins over the
// prune keys. A value out of range is skipped, so the default stays, and named in the returned messages.
func (r *OnboardResult) ApplyEngineTo(cfg *gleann.Config, flagSet func(flag string) bool) (skipped []string) {
	if r == nil {
		return nil
	}
	if flagSet == nil {
		flagSet = func(string) bool { return false }
	}
	e := &r.engine
	bad := func(key string, v any, want string) {
		skipped = append(skipped, fmt.Sprintf("%s: %v is not valid (want %s), using the default", key, v, want))
	}
	setInt := func(dst *int, v *int, key string, lo, hi int, flags ...string) {
		if v == nil {
			return
		}
		for _, f := range flags {
			if flagSet(f) {
				return
			}
		}
		switch {
		case *v < lo && lo == 0:
			bad(key, *v, "0 or more")
		case *v < lo || (hi > 0 && *v > hi):
			if hi > 0 {
				bad(key, *v, fmt.Sprintf("%d to %d", lo, hi))
			} else {
				bad(key, *v, fmt.Sprintf("%d or more", lo))
			}
		default:
			*dst = *v
		}
	}
	oneOf := func(v *string, key string, allowed ...string) (string, bool) {
		if v == nil || *v == "" {
			return "", false
		}
		for _, a := range allowed {
			if strings.EqualFold(strings.TrimSpace(*v), a) {
				return a, true
			}
		}
		bad(key, fmt.Sprintf("%q", *v), strings.Join(allowed, ", "))
		return "", false
	}

	if on, ok := gleann.MmapFromEnv(); !flagSet("--no-mmap") && ok {
		cfg.UseMmap = &on
	} else if !flagSet("--no-mmap") {
		if e.UseMmap != nil {
			v := *e.UseMmap
			cfg.UseMmap = &v
		}
		if e.HNSW.UseMmap != nil {
			cfg.HNSWConfig.UseMmap = *e.HNSW.UseMmap
		}
		if e.DiskANN.UseMmap != nil {
			cfg.DiskANNConfig.UseMmap = *e.DiskANN.UseMmap
		}
	}
	if e.SearcherCacheBudget != nil {
		if _, ok := gleann.SearcherCacheBudgetFromEnv(); !ok {
			if v := int64(*e.SearcherCacheBudget); v < 0 {
				bad("searcher_cache_budget", v, "0 or more")
			} else {
				cfg.SearcherCacheBudget = v
			}
		}
	}
	setInt(&cfg.TaskEvictionAgeHours, e.TaskEvictionAgeHours, "task_eviction_age_hours", 0, 0)
	setInt(&cfg.BatchSize, e.BatchSize, "batch_size", 0, 0, "--batch-size")
	setInt(&cfg.Concurrency, e.Concurrency, "concurrency", 0, 0, "--concurrency")

	h := &cfg.HNSWConfig
	setInt(&h.M, e.HNSW.M, "hnsw_config.m", 2, 0)
	setInt(&h.EfConstruction, e.HNSW.EfConstruction, "hnsw_config.ef_construction", 1, 0)
	setInt(&h.EfSearch, e.HNSW.EfSearch, "hnsw_config.ef_search", 1, 0, "--ef-search")
	setInt(&h.MaxLevel, e.HNSW.MaxLevel, "hnsw_config.max_level", 0, 0)
	if e.HNSW.UseHeuristic != nil {
		h.UseHeuristic = *e.HNSW.UseHeuristic
	}
	if !flagSet("--prune") && !flagSet("--storage") {
		if e.HNSW.PruneEmbeddings != nil {
			h.PruneEmbeddings = *e.HNSW.PruneEmbeddings
		}
		if v := e.HNSW.PruneKeepFraction; v != nil {
			if *v < 0 || *v > 1 {
				bad("hnsw_config.prune_keep_fraction", *v, "0 to 1")
			} else {
				h.PruneKeepFraction = *v
			}
		}
	}
	if !flagSet("--metric") {
		if v, ok := oneOf(e.HNSW.DistanceMetric, "hnsw_config.distance_metric", "l2", "cosine", "ip"); ok {
			h.DistanceMetric = gleann.DistanceMetric(v)
		}
	}
	if v, ok := oneOf(e.HNSW.VectorDType, "hnsw_config.vector_dtype", "f32", "f16"); ok {
		h.VectorDType = v
	}

	d := &cfg.DiskANNConfig
	setInt(&d.R, e.DiskANN.R, "diskann_config.r", 1, 0, "--diskann-r")
	setInt(&d.L, e.DiskANN.L, "diskann_config.l", 1, 0, "--diskann-l")
	setInt(&d.PQDim, e.DiskANN.PQDim, "diskann_config.pq_dim", 0, 0, "--pq-dim")
	setInt(&d.PQCentroids, e.DiskANN.PQCentroids, "diskann_config.pq_centroids", 1, 256, "--pq-centroids")
	setInt(&d.SearchL, e.DiskANN.SearchL, "diskann_config.search_l", 0, 0, "--search-l")
	setInt(&d.SearchPQRerank, e.DiskANN.SearchPQRerank, "diskann_config.search_pq_rerank", 0, 0, "--search-pq-rerank")
	if v := e.DiskANN.Alpha; v != nil && !flagSet("--diskann-alpha") {
		if *v < 1 {
			bad("diskann_config.alpha", *v, "1 or more")
		} else {
			d.Alpha = *v
		}
	}
	if v, ok := oneOf(e.DiskANN.DistanceMetric, "diskann_config.distance_metric", "l2", "cosine"); ok {
		d.DistanceMetric = v
	}

	f := &cfg.FAISSConfig
	if v, ok := oneOf(e.FAISS.IndexType, "faiss_config.index_type", "hnsw", "hnsw_pq", "hnsw_sq8", "ivf_flat", "ivf_pq", "ivf_sq8"); ok {
		f.IndexType = v
	}
	setInt(&f.PQSubDim, e.FAISS.PQSubDim, "faiss_config.pq_sub_dim", 0, 0)
	setInt(&f.NList, e.FAISS.NList, "faiss_config.nlist", 0, 0)
	setInt(&f.NProbe, e.FAISS.NProbe, "faiss_config.nprobe", 0, 0)
	return skipped
}

// IsEngineKey reports whether name ("use_mmap", "hnsw_config.ef_search") is one of the engineSettings.
func IsEngineKey(name string) bool {
	t := reflect.TypeFor[engineSettings]()
	parts := strings.Split(name, ".")
	for i, part := range parts {
		if t.Kind() != reflect.Struct {
			return false
		}
		next := reflect.Type(nil)
		for f := range t.Fields() {
			if f.Tag.Get("json") == part {
				next = f.Type
			}
		}
		if next == nil {
			return false
		}
		if t = next; i == len(parts)-1 {
			return true
		}
	}
	return false
}

// EngineValue returns an engine setting: the one in config.json, else the default, nil when it has none.
func EngineValue(name string) (any, error) {
	var saved map[string]any
	data, err := os.ReadFile(configPath())
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	raw, err := json.Marshal(gleann.DefaultConfig())
	if err != nil {
		return nil, err
	}
	var defaults map[string]any
	if err := json.Unmarshal(raw, &defaults); err != nil {
		return nil, err
	}
	for _, values := range []map[string]any{saved, defaults} {
		var v any = values
		for _, part := range strings.Split(name, ".") {
			object, _ := v.(map[string]any)
			v = object[part]
		}
		if v != nil {
			return v, nil
		}
	}
	return nil, nil
}

// SetEngineValue writes one engine setting to config.json. A value the program would skip is refused.
func SetEngineValue(name string, value any) error {
	parts := strings.Split(name, ".")
	patch := value
	for _, part := range slices.Backward(parts) {
		patch = map[string]any{part: patch}
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	var r OnboardResult
	if err := json.Unmarshal(raw, &r.engine); err != nil {
		var typ *json.UnmarshalTypeError
		if errors.As(err, &typ) {
			err = fmt.Errorf("a %s does not fit here", typ.Value)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	cfg := gleann.DefaultConfig()
	if skipped := r.ApplyEngineTo(&cfg, nil); len(skipped) > 0 {
		return errors.New(strings.TrimSuffix(skipped[0], ", using the default"))
	}
	return cfgfile.Update(configPath(), func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		if len(parts) == 1 {
			return map[string]any{name: value}, nil, nil
		}
		object := map[string]any{}
		if old, ok := cur[parts[0]]; ok {
			if err := json.Unmarshal(old, &object); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", parts[0], err)
			}
		}
		if object == nil {
			object = map[string]any{}
		}
		object[parts[1]] = value
		return map[string]any{parts[0]: object}, nil, nil
	})
}
