package main

import (
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestCLIConfigGet(t *testing.T) {
	e := newCLIEnv(t)
	for _, kv := range [][2]string{{"llm_model", "m1"}, {"top_k", "7"}, {"openai_api_key", "sk-secretsecret"}} {
		wantExit(t, e.run("config", "set", kv[0], kv[1]), 0)
	}
	for key, want := range map[string]string{
		"llm_model": "m1", "LLM-Model": "m1", "top_k": "7", "backend": gleann.DefaultConfig().Backend, "api-key": "sk-…",
	} {
		r := e.run("config", "get", key)
		wantExit(t, r, 0)
		if strings.TrimSpace(r.Out) != want {
			t.Errorf("config get %s = %q, want %q", key, r.Out, want)
		}
	}
	r := e.run("config", "get", "system_prompt")
	wantExit(t, r, 0)
	if r.Out != "" || !strings.Contains(r.Err, "not set") {
		t.Errorf("unset key: %q, %q", r.Out, r.Err)
	}
	r = e.run("config", "get", "llm_modle")
	wantExit(t, r, 1)
	mustContain(t, "typo", r.Err, "did you mean llm_model?")
	wantExit(t, e.run("config", "get"), 1)
}

// The settings no screen shows are read and written like the others.
func TestCLIConfigEngineKeys(t *testing.T) {
	e := newCLIEnv(t)
	for _, tc := range []struct{ key, value, want string }{
		{"use_mmap", "false", "false"},
		{"searcher_cache_budget", "500MB", "500MB"},
		{"batch-size", "16", "16"},
		{"hnsw_config.ef_search", "64", "64"},
		{"hnsw_config.m", "24", "24"},
		{"faiss_config.index_type", "ivf_pq", "ivf_pq"},
	} {
		wantExit(t, e.run("config", "set", tc.key, tc.value), 0)
		if r := e.run("config", "get", tc.key); strings.TrimSpace(r.Out) != tc.want {
			t.Errorf("config get %s = %q (%s), want %q", tc.key, r.Out, r.Err, tc.want)
		}
	}
	// A key beside the one that was set keeps its value, an unset one shows the default.
	for key, want := range map[string]string{"hnsw_config.ef_search": "64", "diskann_config.alpha": "1.2"} {
		if r := e.run("config", "get", key); strings.TrimSpace(r.Out) != want {
			t.Errorf("config get %s = %q, want %q", key, r.Out, want)
		}
	}
	for _, bad := range [][2]string{
		{"batch_size", "-4"}, {"batch_size", "many"}, {"searcher_cache_budget", "5XB"}, {"hnsw_config.m", "1"},
		{"hnsw_config", "5"}, {"hnsw_config.foo", "1"}, {"faiss_config.index_type", "tree"},
	} {
		r := e.run("config", "set", bad[0], bad[1])
		wantExit(t, r, 1)
		if strings.Contains(r.Err, "struct") {
			t.Errorf("config set %s %s: %s", bad[0], bad[1], r.Err)
		}
	}
	if r := e.run("config", "get", "batch_size"); strings.TrimSpace(r.Out) != "16" {
		t.Errorf("a refused value changed batch_size: %q", r.Out)
	}
}
