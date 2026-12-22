package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A save writes only the changed key of a per-backend object, with false spelled out: the other values may come
// from a flag or the environment of the running server.
func TestSaveServerConfigBackendObjects(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", dir)
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"hnsw_config": {"m": 16, "ef_search": 50}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := gleann.DefaultConfig()
	prev.HNSWConfig.M = 16
	prev.HNSWConfig.EfSearch = 300 // --ef-search 300
	next := prev
	next.HNSWConfig.UseMmap = false
	if err := saveServerConfig(prev, next); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	var got struct {
		HNSW map[string]any `json:"hnsw_config"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if v, ok := got.HNSW["use_mmap"]; !ok || v != false {
		t.Errorf("use_mmap false not saved: %s", b)
	}
	if got.HNSW["m"] != 16.0 || got.HNSW["ef_search"] != 50.0 || len(got.HNSW) != 3 {
		t.Errorf("other keys touched: %s", b)
	}
}

func TestTaskEvictionEnvBeatsConfig(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want time.Duration
	}{{"5", 5 * time.Hour}, {"", 99 * time.Hour}, {"x", 99 * time.Hour}} {
		t.Setenv("GLEANN_TASK_EVICTION_AGE_H", tc.env)
		cfg := gleann.DefaultConfig()
		cfg.IndexDir = t.TempDir()
		cfg.TaskEvictionAgeHours = 99
		if got := NewServer(cfg, "127.0.0.1:0", "test").bgManager.EvictionAge(); got != tc.want {
			t.Errorf("env %q: eviction age %v, want %v", tc.env, got, tc.want)
		}
	}
}

func TestA2AEnabledFromEnv(t *testing.T) {
	on, off := true, false
	for _, tc := range []struct {
		env  string
		cfg  *bool
		want bool
	}{
		{"0", nil, false}, {"false", &on, false}, {"FALSE", nil, false}, {"off", &on, false},
		{"1", &off, true}, {"true", &off, true}, {"", &off, false}, {"", nil, true}, {"maybe", &off, false},
	} {
		t.Setenv("GLEANN_A2A_ENABLED", tc.env)
		s := &Server{config: gleann.Config{IndexDir: t.TempDir(), A2AEnabled: tc.cfg}, addr: "127.0.0.1:0"}
		mux := http.NewServeMux()
		s.mountA2A(mux)
		_, pattern := mux.Handler(httptest.NewRequest("GET", "/.well-known/agent-card.json", nil))
		if got := pattern != ""; got != tc.want {
			t.Errorf("env %q, config %v: mounted %v, want %v", tc.env, tc.cfg, got, tc.want)
		}
	}
}

func TestAuthEnvBeatsConfigBothWays(t *testing.T) {
	for _, tc := range []struct {
		env, cfg string
		off      bool
	}{
		{"on", "off", false}, {"ON", "off", false}, {"off", "on", true}, {"off", "", true},
		{"", "off", true}, {"", "on", false}, {"", "", false}, {"nope", "on", false}, {"nope", "off", true},
	} {
		t.Setenv("GLEANN_CONFIG_DIR", t.TempDir())
		t.Setenv("GLEANN_AUTH", tc.env)
		s := &Server{config: gleann.Config{IndexDir: t.TempDir(), Auth: tc.cfg}, addr: "127.0.0.1:0"}
		token, err := s.PrepareAuth()
		if err != nil {
			t.Fatal(err)
		}
		if got := token == ""; got != tc.off {
			t.Errorf("GLEANN_AUTH=%q, auth %q: disabled %v, want %v", tc.env, tc.cfg, got, tc.off)
		}
	}
	// On a public address GLEANN_AUTH=on makes the saved auth: off acceptable.
	t.Setenv("GLEANN_AUTH", "on")
	s := &Server{config: gleann.Config{IndexDir: t.TempDir(), Auth: "off"}, addr: "0.0.0.0:0"}
	if token, err := s.PrepareAuth(); err != nil || token == "" {
		t.Errorf("token %q, err %v; want authentication on", token, err)
	}
}
