package autosetup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeKeysCfg(t *testing.T, home string, m map[string]any) string {
	t.Helper()
	dir := filepath.Join(home, ".gleann")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.MarshalIndent(m, "", "  ")
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func readKeysCfg(t *testing.T, p string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// `gleann setup --auto` (ApplyDetectedConfig) and the first-run notice cleanup keep every key they do not set.
func TestAutoSetupWritersKeepOtherKeys(t *testing.T) {
	other := map[string]any{
		"auth": "on", "allowed_roots": []any{"/srv"}, "cors_origins": []any{"https://a.example"},
		"proxy_mode": "passthrough", "proxy_response_headers": []any{"X-Keep"},
		"future_setting": map[string]any{"x": []any{1.0}}, "rate_limit": 9.0,
	}
	t.Run("ApplyDetectedConfig", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		p := writeKeysCfg(t, home, other)
		if err := ApplyDetectedConfig(DetectedConfig{EmbeddingModel: "m", OllamaHost: "http://h:11434"}); err != nil {
			t.Fatal(err)
		}
		got := readKeysCfg(t, p)
		for k, v := range other {
			if !reflect.DeepEqual(got[k], v) {
				t.Errorf("key %s = %#v, want %#v", k, got[k], v)
			}
		}
		if got["embedding_model"] != "m" || got["completed"] != true {
			t.Errorf("detected keys not written: %v", got)
		}
	})
	t.Run("stale setup notice cleared", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		cfg := map[string]any{"setup_notice": "old"}
		for k, v := range other {
			cfg[k] = v
		}
		p := writeKeysCfg(t, home, cfg)
		existing := readKeysCfg(t, p)
		// A local embedding model on disk makes the notice stale without an Ollama server.
		existing["embedding_provider"], existing["embedding_model"] = "llamacpp", filepath.Join(home, "m.gguf")
		if err := os.WriteFile(filepath.Join(home, "m.gguf"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		clearStaleNotice(home, p, existing, "http://127.0.0.1:1")
		got := readKeysCfg(t, p)
		if _, ok := got["setup_notice"]; ok {
			t.Fatalf("notice kept: %v", got)
		}
		for k, v := range other {
			if !reflect.DeepEqual(got[k], v) {
				t.Errorf("key %s = %#v, want %#v", k, got[k], v)
			}
		}
	})
}
