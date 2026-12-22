package modelcatalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindFile(t *testing.T) {
	isolate(t)
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		"Llama-3.2-1B-Instruct-Q4_K_M.gguf", "qwen2.5-0.5b-instruct-q4_k_m.gguf",
		"two-Q4_0.gguf", "two-Q8_0.gguf", "half.f16.gguf",
	} {
		if err := os.WriteFile(filepath.Join(Dir(), f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		"llama-3.2-1b-instruct":             "Llama-3.2-1B-Instruct-Q4_K_M.gguf",
		"llama-3.2-1b-instruct-q4_k_m.gguf": "Llama-3.2-1B-Instruct-Q4_K_M.gguf",
		"two":                               "two-Q8_0.gguf",
		"half":                              "half.f16.gguf",
		"qwen2.5":                           "", // another model, not a quantisation
		"llama-3.2":                         "",
		"missing":                           "",
		"":                                  "",
		"../models/two":                     "",
	} {
		got, ok := FindFile(name)
		if ok != (want != "") || (ok && filepath.Base(got) != want) {
			t.Errorf("FindFile(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
}
