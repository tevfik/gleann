package gleann

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectVectorStorage(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "idx", "idx")
	writeSized(t, base+".db", 1000)
	writeSized(t, base+".db-wal", 24)

	// 10 passages x 4 dims x 4 bytes = 160 bytes with every vector.
	meta := IndexMeta{Name: "idx", Backend: "hnsw", NumPassages: 10, Dimensions: 4, VectorReady: true}

	// No vector file yet: keyword search only.
	vs := InspectVectorStorage(dir, meta)
	if vs.Mode != "none" || vs.Convertible || vs.PassageBytes != 1024 || vs.FullBytes != 160 {
		t.Fatalf("no index file: %+v", vs)
	}

	cases := []struct {
		name        string
		indexBytes  int
		meta        func(IndexMeta) IndexMeta
		mode        string
		convertible bool
	}{
		{"vectors stored", 200, func(m IndexMeta) IndexMeta { return m }, StorageStore, true},
		{"exactly the 70% threshold", 112, func(m IndexMeta) IndexMeta { return m }, StorageStore, true},
		{"vectors pruned", 40, func(m IndexMeta) IndexMeta { return m }, StorageRecompute, true},
		{"diskann always stores", 40, func(m IndexMeta) IndexMeta { m.Backend = "diskann"; return m }, StorageStore, false},
		{"no passages recorded", 40, func(m IndexMeta) IndexMeta { m.NumPassages = 0; return m }, "unknown", true},
		{"lexical-only index", 200, func(m IndexMeta) IndexMeta { m.LexicalOnly = true; return m }, "none", false},
		{"staged, vectors never built", 200, func(m IndexMeta) IndexMeta { m.VectorReady = false; m.Dimensions = 0; return m }, "none", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeSized(t, base+".index", tc.indexBytes)
			vs := InspectVectorStorage(dir, tc.meta(meta))
			if vs.Mode != tc.mode || vs.Convertible != tc.convertible {
				t.Fatalf("got %+v, want mode %q convertible %v", vs, tc.mode, tc.convertible)
			}
			if vs.Mode != "none" && vs.IndexBytes != int64(tc.indexBytes) {
				t.Fatalf("IndexBytes = %d, want %d", vs.IndexBytes, tc.indexBytes)
			}
			if vs.Mode != "unknown" && vs.Note == "" {
				t.Fatal("no note for the UI")
			}
		})
	}
}

func TestApplyStorageMode(t *testing.T) {
	c := Config{}
	c.HNSWConfig.PruneEmbeddings = true
	c.HNSWConfig.PruneKeepFraction = 0.3
	if err := c.ApplyStorageMode(); err != nil || !c.HNSWConfig.PruneEmbeddings || c.HNSWConfig.PruneKeepFraction != 0.3 {
		t.Fatalf("empty mode must leave the settings: %+v, %v", c.HNSWConfig, err)
	}
	c.StorageMode = StorageStore
	if err := c.ApplyStorageMode(); err != nil || c.HNSWConfig.PruneEmbeddings {
		t.Fatalf("store: %+v, %v", c.HNSWConfig, err)
	}
	c.StorageMode = StorageRecompute
	c.HNSWConfig.PruneKeepFraction = 0.3
	if err := c.ApplyStorageMode(); err != nil || !c.HNSWConfig.PruneEmbeddings || c.HNSWConfig.PruneKeepFraction != 0 {
		t.Fatalf("recompute: %+v, %v", c.HNSWConfig, err)
	}
	c.StorageMode = "zip"
	if err := c.ApplyStorageMode(); err == nil || !strings.Contains(err.Error(), "zip") {
		t.Fatalf("unknown mode: %v", err)
	}
}
