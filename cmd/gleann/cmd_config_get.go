package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/tevfik/gleann/internal/editdist"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/modules/settings"
	"github.com/tevfik/gleann/pkg/gleann"
)

// configKeyAliases are the short names `config set` takes, by the key they
// have in config.json.
var configKeyAliases = map[string]string{
	"host": "ollama_host", "port": "ollama_host", "ollama_key": "ollama_api_key",
	"emb_provider": "embedding_provider", "emb_model": "embedding_model",
	"code_provider": "code_embedding_provider", "code_model": "code_embedding_model",
	"doc_provider": "doc_embedding_provider", "docs_provider": "doc_embedding_provider", "docs_embedding_provider": "doc_embedding_provider",
	"doc_model": "doc_embedding_model", "docs_model": "doc_embedding_model", "docs_embedding_model": "doc_embedding_model",
	"openai_key": "openai_api_key", "api_key": "openai_api_key", "base_url": "openai_base_url",
	"anthropic_key": "anthropic_api_key",
}

// cmdConfigGet prints one value: a string as it is, anything else as JSON.
func cmdConfigGet(args []string) {
	args = stripDoubleDash(args)
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: gleann config get <key>")
		exitFunc(1)
		return
	}
	value, err := configValue(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitFunc(1)
		return
	}
	switch v := value.(type) {
	case nil:
		fmt.Fprintf(os.Stderr, "%s is not set\n", args[0])
	case string:
		if v == "" {
			fmt.Fprintf(os.Stderr, "%s is not set\n", args[0])
			return
		}
		fmt.Println(v)
	default:
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitFunc(1)
			return
		}
		fmt.Println(string(data))
	}
}

// configValue returns the value of key: the saved one, else the default of the
// setting; nil when it has neither. API keys are masked.
func configValue(key string) (any, error) {
	name := strings.ReplaceAll(strings.ToLower(key), "-", "_")
	if full, ok := configKeyAliases[name]; ok {
		name = full
	}
	cfg := tui.LoadSavedConfig()
	if cfg == nil {
		cfg = &tui.OnboardResult{}
	}
	if name == "rag" || strings.HasPrefix(name, "rag.") {
		if cfg.RAG == nil {
			r := gleann.DefaultRAGConfig()
			cfg.RAG = &r
		}
	}
	saved, err := jsonObject(maskConfigSecrets(*cfg))
	if err != nil {
		return nil, err
	}
	var value any = saved
	found := true
	for _, part := range strings.Split(name, ".") {
		object, _ := value.(map[string]any)
		if value, found = object[part]; !found {
			break
		}
	}
	reg := tui.Settings()
	field, known := reg.Field(name)
	if found && !(known && (value == nil || value == "")) {
		return value, nil
	}
	if known {
		if field.Type == settings.Secret {
			return nil, nil
		}
		c, err := reg.Load()
		if err != nil {
			return nil, err
		}
		if c == nil {
			c = &tui.OnboardResult{}
		}
		return reg.Value(c, name), nil
	}
	if tui.IsEngineKey(name) {
		return tui.EngineValue(name)
	}
	if keys := tui.ConfigKeys(); slices.Contains(keys, name) {
		return nil, nil
	} else if near := editdist.Closest(name, keys, 2); near != "" {
		return nil, fmt.Errorf("unknown config key: %s (did you mean %s?)", key, near)
	}
	return nil, fmt.Errorf("unknown config key: %s (`gleann config show` lists the saved ones)", key)
}

func jsonObject(v any) (map[string]any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(data, &out)
}
