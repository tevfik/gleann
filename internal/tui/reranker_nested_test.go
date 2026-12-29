package tui

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// Clearing a flat reranker key removes its nested spelling, and the objects that are empty then.
func TestClearNestedReranker(t *testing.T) {
	testHome(t)
	if err := os.MkdirAll(filepath.Dir(configPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ before, after string }{
		{`{"search_config":{"reranker_config":{"base_url":"http://x","model":"m"}}}`, `{"search_config":{"reranker_config":{"model":"m"}}}`},
		{`{"search_config":{"reranker_config":{"base_url":"http://x"},"top_k":5}}`, `{"search_config":{"top_k":5}}`},
		{`{"top_k":3,"search_config":{"reranker_config":{"base_url":"http://x"}}}`, `{"top_k":3}`},
		{`{"search_config":{"reranker_config":{"model":"m"}}}`, `{"search_config":{"reranker_config":{"model":"m"}}}`},
		{`{"search_config":{"top_k":5}}`, `{"search_config":{"top_k":5}}`},
		{`{"search_config":7}`, `{"search_config":7}`},
		{`{"top_k":3}`, `{"top_k":3}`},
	} {
		if err := os.WriteFile(configPath(), []byte(tc.before), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := ClearNestedReranker("base_url"); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(configPath())
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(v); string(got) != canonical(t, tc.after) {
			t.Errorf("%s\n became %s\n want   %s", tc.before, got, tc.after)
		}
	}
}

func canonical(t *testing.T, s string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func TestEngineKeysMatchTheConfigFields(t *testing.T) {
	raw, err := json.Marshal(gleann.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var def map[string]any
	if err := json.Unmarshal(raw, &def); err != nil {
		t.Fatal(err)
	}
	// A key of a backend object with a default value can be read and set.
	for _, object := range []string{"hnsw_config", "diskann_config"} {
		fields, _ := def[object].(map[string]any)
		if len(fields) == 0 {
			t.Errorf("no defaults for %s", object)
		}
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			if !IsEngineKey(object + "." + k) {
				t.Errorf("%s.%s has a default but config set does not know it", object, k)
			}
		}
	}
	for _, name := range []string{"", ".", "hnsw_config.", "hnsw_config.m.x", "use_mmap.x", "top_k"} {
		if IsEngineKey(name) {
			t.Errorf("%q is no engine key", name)
		}
	}
}
