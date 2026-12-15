package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingsRoleEmbeddingProviders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GLEANN_CONFIG_DIR", t.TempDir())

	reg := Settings()
	var codeProvField, docProvField, codeModelField, docModelField bool
	for _, f := range reg.Fields {
		switch f.Key {
		case "code_embedding_provider":
			codeProvField = true
			if len(f.Options) == 0 || f.Options[0].Value != "" {
				t.Errorf("code_embedding_provider first option should be empty (inherit default), got %+v", f.Options)
			}
		case "doc_embedding_provider":
			docProvField = true
			if len(f.Options) == 0 || f.Options[0].Value != "" {
				t.Errorf("doc_embedding_provider first option should be empty (inherit default), got %+v", f.Options)
			}
		case "code_embedding_model":
			codeModelField = true
		case "doc_embedding_model":
			docModelField = true
		}
	}
	if !codeProvField || !docProvField || !codeModelField || !docModelField {
		t.Fatalf("missing expected role embedding fields: codeProv=%v docProv=%v codeModel=%v docModel=%v",
			codeProvField, docProvField, codeModelField, docModelField)
	}

	// Verify modelOptions follows each role's provider override:
	// default = openai (pointing to fake server), code = eif (local catalog/GGUF), docs = "" (inherits openai).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "bilge-embedding-1b"}},
		})
	}))
	defer srv.Close()

	cfg := &OnboardResult{
		EmbeddingProvider:     "openai",
		OpenAIBaseURL:         srv.URL + "/v1",
		CodeEmbeddingProvider: "eif",
		DocEmbeddingProvider:  "",
	}

	for _, f := range reg.Fields {
		if f.Key == "code_embedding_model" {
			opts, err := f.OptionsFrom(cfg)
			if err != nil {
				t.Fatalf("code_embedding_model OptionsFrom: %v", err)
			}
			foundGGUF := false
			for _, o := range opts {
				if strings.HasSuffix(strings.ToLower(o.Value), ".gguf") {
					foundGGUF = true
					break
				}
			}
			if !foundGGUF {
				t.Errorf("code_embedding_model with CodeEmbeddingProvider=eif should list local/catalog .gguf models, got %+v", opts)
			}
		}
		if f.Key == "doc_embedding_model" {
			opts, err := f.OptionsFrom(cfg)
			if err != nil {
				t.Fatalf("doc_embedding_model OptionsFrom: %v", err)
			}
			foundRemote := false
			for _, o := range opts {
				if o.Value == "bilge-embedding-1b" {
					foundRemote = true
					break
				}
			}
			if !foundRemote {
				t.Errorf("doc_embedding_model inheriting openai should list bilge-embedding-1b, got %+v", opts)
			}
		}
	}
}

func TestConfigMergeAndSaveRoleProviders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GLEANN_CONFIG_DIR", t.TempDir())

	in := OnboardResult{
		EmbeddingProvider:     "eif",
		EmbeddingModel:        "granite.gguf",
		CodeEmbeddingProvider: "bitllm",
		CodeEmbeddingModel:    "granite.gguf",
		DocEmbeddingProvider:  "openai",
		DocEmbeddingModel:     "bilge-embedding-1b",
		EmbeddingBaseURL:      "http://127.0.0.1:18100/v1",
		Completed:             true,
	}
	if err := SaveConfig(in); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	got := LoadSavedConfig()
	if got == nil {
		t.Fatal("LoadSavedConfig returned nil")
	}
	if got.CodeEmbeddingProvider != "bitllm" || got.DocEmbeddingProvider != "openai" {
		t.Fatalf("role providers lost on round-trip: code=%q doc=%q", got.CodeEmbeddingProvider, got.DocEmbeddingProvider)
	}

	merged := mergeConfig(got, &OnboardResult{DocEmbeddingProvider: "ollama"})
	if merged.CodeEmbeddingProvider != "bitllm" || merged.DocEmbeddingProvider != "ollama" {
		t.Fatalf("mergeConfig mismatch: code=%q doc=%q", merged.CodeEmbeddingProvider, merged.DocEmbeddingProvider)
	}
}
