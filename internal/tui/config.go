package tui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"

	"github.com/tevfik/gleann/internal/cfgfile"
	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/gleann"
)

// gleannConfigDir returns the resolved gleann config directory, honouring
// GLEANN_CONFIG_DIR and falling back to ~/.gleann.
func gleannConfigDir() string {
	if dir, err := configpath.GetConfigDir(); err == nil && dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gleann")
}

// DefaultIndexDir returns the platform-appropriate default index directory.
//   - Linux/Mac: /home/user/.gleann/indexes
//   - Windows:   C:\Users\user\.gleann\indexes
//
// Honours GLEANN_CONFIG_DIR (via configpath.GetConfigDir).
func DefaultIndexDir() string {
	dir, err := configpath.GetConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".gleann", "indexes")
	}
	return filepath.Join(dir, "indexes")
}

// EffectiveIndexDir returns the index directory in use: GLEANN_INDEX_DIR, then
// the saved index_dir (saved may be nil), then the default.
func EffectiveIndexDir(saved *OnboardResult) string {
	if dir := os.Getenv("GLEANN_INDEX_DIR"); dir != "" {
		return ExpandPath(dir)
	}
	if saved != nil && saved.IndexDir != "" {
		return saved.IndexDir // already expanded by LoadSavedConfig
	}
	return DefaultIndexDir()
}

// DefaultModelsDir returns the platform-appropriate default models directory.
//   - Linux/Mac: /home/user/.gleann/models
//   - Windows:   C:\Users\user\.gleann\models
//
// Honours GLEANN_CONFIG_DIR (see configpath.ModelsDir).
func DefaultModelsDir() string {
	return configpath.ModelsDir()
}

// ExpandPath expands ~ and ~/ prefixes to the user's home directory
// and cleans the path using filepath.Clean for cross-platform correctness.
// On Windows, forward slashes in the path are converted to backslashes.
func ExpandPath(p string) string {
	if p == "" {
		return p
	}

	// Expand ~ prefix.
	if p == "~" {
		home, _ := os.UserHomeDir()
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[2:])
	}

	// On Windows, convert forward slashes from Linux-originated configs.
	if runtime.GOOS == "windows" {
		p = strings.ReplaceAll(p, "/", "\\")
	}

	return filepath.Clean(p)
}

// configPath returns the platform-appropriate config file path, honouring
// GLEANN_CONFIG_DIR.
func configPath() string {
	dir, err := configpath.GetConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".gleann", "config.json")
	}
	return filepath.Join(dir, "config.json")
}

// mergeConfig overlays non-empty incoming values on top of existing configuration.
func mergeConfig(existing, incoming *OnboardResult) OnboardResult {
	if existing == nil {
		return *incoming
	}
	merged := *existing

	// Core providers & models
	if incoming.EmbeddingProvider != "" {
		merged.EmbeddingProvider = incoming.EmbeddingProvider
	}
	if incoming.EmbeddingModel != "" {
		merged.EmbeddingModel = incoming.EmbeddingModel
	}
	if incoming.CodeEmbeddingProvider != "" {
		merged.CodeEmbeddingProvider = incoming.CodeEmbeddingProvider
	}
	if incoming.CodeEmbeddingModel != "" {
		merged.CodeEmbeddingModel = incoming.CodeEmbeddingModel
	}
	if incoming.DocEmbeddingProvider != "" {
		merged.DocEmbeddingProvider = incoming.DocEmbeddingProvider
	}
	if incoming.DocEmbeddingModel != "" {
		merged.DocEmbeddingModel = incoming.DocEmbeddingModel
	}
	if incoming.OllamaHost != "" {
		merged.OllamaHost = incoming.OllamaHost
	}
	if incoming.OllamaAPIKey != "" {
		merged.OllamaAPIKey = incoming.OllamaAPIKey
	}
	if incoming.OpenAIKey != "" {
		merged.OpenAIKey = incoming.OpenAIKey
	}
	if incoming.OpenAIBaseURL != "" {
		merged.OpenAIBaseURL = incoming.OpenAIBaseURL
	}
	if incoming.AnthropicKey != "" {
		merged.AnthropicKey = incoming.AnthropicKey
	}
	if incoming.EmbeddingBaseURL != "" {
		merged.EmbeddingBaseURL = incoming.EmbeddingBaseURL
	}
	if incoming.EmbeddingAPIKey != "" {
		merged.EmbeddingAPIKey = incoming.EmbeddingAPIKey
	}
	if incoming.EmbeddingBatchSize > 0 {
		merged.EmbeddingBatchSize = incoming.EmbeddingBatchSize
	}
	if incoming.EmbeddingConcurrency > 0 {
		merged.EmbeddingConcurrency = incoming.EmbeddingConcurrency
	}
	if incoming.EmbeddingMaxChars != nil { // 0 is a value: no character cut
		merged.EmbeddingMaxChars = incoming.EmbeddingMaxChars
	}
	if incoming.RerankURL != "" {
		merged.RerankURL = incoming.RerankURL
	}
	if incoming.RerankMaxChars != 0 {
		merged.RerankMaxChars = incoming.RerankMaxChars
	}
	if incoming.BuildPromptTemplate != "" {
		merged.BuildPromptTemplate = incoming.BuildPromptTemplate
	}
	if incoming.QueryPromptTemplate != "" {
		merged.QueryPromptTemplate = incoming.QueryPromptTemplate
	}
	if incoming.LLMProvider != "" {
		merged.LLMProvider = incoming.LLMProvider
	}
	if incoming.LLMModel != "" {
		merged.LLMModel = incoming.LLMModel
	}
	if incoming.IndexDir != "" {
		merged.IndexDir = incoming.IndexDir
	}
	if incoming.Backend != "" {
		merged.Backend = incoming.Backend
	}
	if incoming.StorageMode != "" {
		merged.StorageMode = incoming.StorageMode
	}
	if incoming.MultimodalModel != "" {
		merged.MultimodalModel = incoming.MultimodalModel
	}

	// Booleans & toggles
	if incoming.TranslateQuestions != nil {
		merged.TranslateQuestions = incoming.TranslateQuestions
	}
	if incoming.Completed {
		merged.Completed = true
		merged.RerankEnabled = incoming.RerankEnabled
		merged.RerankModel = incoming.RerankModel
		merged.RerankProvider = incoming.RerankProvider
		merged.ServerEnabled = incoming.ServerEnabled
		merged.MCPEnabled = incoming.MCPEnabled
		// A completed save replaces the first-run notice: a bootstrap that
		// finds Ollama clears a stale one (round-trips keep it, since the
		// loaded config carries the saved value).
		merged.SetupNotice = incoming.SetupNotice
		if incoming.A2AEnabled != nil {
			merged.A2AEnabled = incoming.A2AEnabled
		}
	} else {
		if incoming.SetupNotice != "" {
			merged.SetupNotice = incoming.SetupNotice
		}
		if incoming.RerankEnabled {
			merged.RerankEnabled = true
			merged.RerankModel = incoming.RerankModel
			merged.RerankProvider = incoming.RerankProvider
		}
		if incoming.ServerEnabled {
			merged.ServerEnabled = true
		}
		if incoming.MCPEnabled {
			merged.MCPEnabled = true
		}
		if incoming.A2AEnabled != nil {
			merged.A2AEnabled = incoming.A2AEnabled
		}
	}

	if incoming.ServerAddr != "" {
		merged.ServerAddr = incoming.ServerAddr
	}
	if incoming.A2ABaseURL != "" {
		merged.A2ABaseURL = incoming.A2ABaseURL
	}
	if incoming.InstallPath != "" {
		merged.InstallPath = incoming.InstallPath
	}
	if incoming.InstallCompletions {
		merged.InstallCompletions = true
	}
	if incoming.Uninstall {
		merged.Uninstall = incoming.Uninstall
		merged.UninstallData = incoming.UninstallData
	}
	if incoming.LlamaCPPConfig.ModelStorageDir != "" {
		merged.LlamaCPPConfig = incoming.LlamaCPPConfig
	}
	if incoming.SystemPrompt != "" {
		merged.SystemPrompt = incoming.SystemPrompt
	}
	if incoming.Temperature > 0 {
		merged.Temperature = incoming.Temperature
	}
	if incoming.RepeatPenalty > 0 {
		merged.RepeatPenalty = incoming.RepeatPenalty
	}
	if incoming.MaxTokens > 0 {
		merged.MaxTokens = incoming.MaxTokens
	}
	if incoming.TopK > 0 {
		merged.TopK = incoming.TopK
	}
	if len(incoming.Roles) > 0 {
		merged.Roles = incoming.Roles
	}
	if len(incoming.FormatText) > 0 {
		merged.FormatText = incoming.FormatText
	}
	overlayNonZero(&merged, incoming)
	return merged
}

// overlayNonZero copies every persisted field of src that is set (non-zero) onto dst, so a field added to
// OnboardResult is saved without anyone listing it in mergeConfig. The fields mergeConfig treats specially keep that
// treatment (they were set above; their incoming values are the same).
func overlayNonZero(dst, src *OnboardResult) {
	dv, sv := reflect.ValueOf(dst).Elem(), reflect.ValueOf(src).Elem()
	t := dv.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.PkgPath != "" || name == "-" || f.Name == "LlamaCPPConfig" || f.Name == "Uninstall" || f.Name == "UninstallData" {
			continue
		}
		if !sv.Field(i).IsZero() {
			dv.Field(i).Set(sv.Field(i))
		}
	}
}

// stripNestedRerankerInUpdate removes the named keys from
// search_config.reranker_config inside a cfgfile.Update callback so nested
// legacy spellings cannot resurrect flat rerank_url / rerank_max_chars values.
func stripNestedRerankerInUpdate(cur map[string]json.RawMessage, set map[string]any, remove *[]string, keys ...string) {
	raw, ok := cur["search_config"]
	if !ok {
		return
	}
	var sc map[string]any
	if err := json.Unmarshal(raw, &sc); err != nil {
		return
	}
	rc, ok := sc["reranker_config"].(map[string]any)
	if !ok {
		return
	}
	changed := false
	for _, k := range keys {
		if _, exists := rc[k]; exists {
			delete(rc, k)
			changed = true
		}
	}
	if !changed {
		return
	}
	if len(rc) == 0 {
		delete(sc, "reranker_config")
	} else {
		sc["reranker_config"] = rc
	}
	if len(sc) == 0 {
		delete(set, "search_config")
		*remove = append(*remove, "search_config")
	} else {
		set["search_config"] = sc
	}
}

// SaveConfig persists r on top of the saved configuration atomically inside
// cfgfile.Update's lock so concurrent writers cannot lose updates.
// Exported so chat settings can call it after applying changes.
func SaveConfig(r OnboardResult) error {
	return cfgfile.Update(configPath(), func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		var existing *OnboardResult
		if len(cur) > 0 {
			// Rebuild raw JSON object from cur to reuse OnboardResult's UnmarshalJSON.
			if raw, err := json.Marshal(cur); err == nil {
				var parsed OnboardResult
				if err := json.Unmarshal(raw, &parsed); err == nil {
					existing = &parsed
				}
			}
		}
		merged := mergeConfig(existing, &r)
		set := jsonKeys(merged)
		var remove []string
		skipZero := existing == nil
		if skipZero {
			for k, v := range set {
				if k == "a2a_enabled" && merged.A2AEnabled != nil {
					continue
				}
				if k == "translate_questions" && merged.TranslateQuestions != nil {
					continue
				}
				if k == "embedding_max_chars" && merged.EmbeddingMaxChars != nil {
					continue
				}
				if z, ok := v.(string); (ok && z == "") || v == false || v == nil || v == 0.0 {
					delete(set, k)
				} else if m, ok := v.(map[string]any); ok && allZero(m) {
					delete(set, k)
				}
			}
		} else {
			have, now := jsonKeys(*existing), set
			for k := range have {
				if _, ok := now[k]; !ok {
					remove = append(remove, k)
				}
			}
		}
		// Never rewrite or hydrate "rag" unless caller explicitly provided it.
		if r.RAG == nil {
			delete(set, "rag")
			if existing != nil && existing.RAG != nil {
				var kept []string
				for _, k := range remove {
					if k != "rag" {
						kept = append(kept, k)
					}
				}
				remove = kept
			}
		}
		return set, remove, nil
	})
}

// SaveConfigExact writes r as the whole value of every key OnboardResult owns (an empty value clears its key), as
// `gleann config set` and the settings screens do with a config they loaded and changed. Keys OnboardResult does not
// model are kept. Both entry points go through internal/cfgfile, the one writer of config.json.
func SaveConfigExact(r OnboardResult) error {
	return saveExact(configPath(), r, nil, false)
}

// jsonKeys returns the keys r serialises to (empty omitempty fields are absent).
func jsonKeys(r OnboardResult) map[string]any {
	raw, _ := json.Marshal(r)
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return m
}

// saveExact writes merged through cfgfile, which touches only the keys whose value changed. cleared lists keys to
// remove; when it is nil every key OnboardResult owns that merged leaves empty is removed (the exact mode).
// skipZero leaves out the keys merged holds as a zero value.
func saveExact(path string, merged OnboardResult, cleared []string, skipZero bool) error {
	return saveExactAdjusted(path, merged, cleared, skipZero, nil)
}

// saveExactAdjusted is saveExact with adjust, which sees the keys stored on disk (inside the writer's
// read-modify-write) and may change the set and remove lists before they are applied.
func saveExactAdjusted(path string, merged OnboardResult, cleared []string, skipZero bool, adjust func(cur map[string]json.RawMessage, set map[string]any, remove *[]string)) error {
	set := jsonKeys(merged)
	if skipZero {
		for k, v := range set {
			// Never drop explicit pointer fields (a2a_enabled: false,
			// embedding_max_chars: 0) on first save: their zero values differ
			// from being absent.
			if k == "a2a_enabled" && merged.A2AEnabled != nil {
				continue
			}
			if k == "translate_questions" && merged.TranslateQuestions != nil {
				continue
			}
			if k == "embedding_max_chars" && merged.EmbeddingMaxChars != nil {
				continue
			}
			if z, ok := v.(string); (ok && z == "") || v == false || v == nil || v == 0.0 {
				delete(set, k)
			} else if m, ok := v.(map[string]any); ok && allZero(m) {
				delete(set, k)
			}
		}
	}
	remove := cleared
	if cleared == nil && !skipZero {
		for _, k := range onboardJSONKeys() {
			if _, ok := set[k]; !ok {
				remove = append(remove, k)
			}
		}
	}
	return cfgfile.Update(path, func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		if adjust != nil {
			adjust(cur, set, &remove)
		}
		return set, remove, nil
	})
}

func allZero(m map[string]any) bool {
	for _, v := range m {
		if z, ok := v.(string); !(ok && z == "") && v != false && v != nil && v != 0.0 {
			return false
		}
	}
	return true
}

// onboardJSONKeys lists the JSON keys owned by OnboardResult.
func onboardJSONKeys() []string {
	t := reflect.TypeOf(OnboardResult{})
	keys := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	return keys
}

// ConfigKeys lists the keys of config.json.
func ConfigKeys() []string { return onboardJSONKeys() }

// UpdateConfig reads the existing config, applies the mutator function,
// and writes it back atomically without dropping cleared strings or explicit
// zero values. Creates a new config if none exists.
func UpdateConfig(mutate func(cfg *OnboardResult)) error {
	cfg := LoadSavedConfig()
	if cfg == nil {
		cfg = &OnboardResult{}
	}
	mutate(cfg)
	return SaveConfigExact(*cfg)
}

// ConfigError reports a config.json that exists but is not valid JSON. Line
// and Column (1-based) locate the first offending byte; they are 0 when the
// error carries no offset.
type ConfigError struct {
	Path   string
	Line   int
	Column int
	Err    error
}

func (e *ConfigError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s is not valid JSON at line %d, column %d: %v; fix it with 'gleann config edit' — the file was left untouched",
			e.Path, e.Line, e.Column, e.Err)
	}
	return fmt.Sprintf("%s is not valid JSON: %v; fix it with 'gleann config edit' — the file was left untouched", e.Path, e.Err)
}

func (e *ConfigError) Unwrap() error { return e.Err }

// newConfigError builds a ConfigError, turning the byte offset of a JSON
// syntax or type error into a line and column.
func newConfigError(path string, data []byte, err error) *ConfigError {
	ce := &ConfigError{Path: path, Err: err}
	var offset int64 = -1
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		offset = syn.Offset
	case errors.As(err, &typ):
		offset = typ.Offset
	}
	if offset < 0 {
		return ce
	}
	// Offset counts the bytes read, so the offending byte is at offset-1.
	pos := int(offset) - 1
	if pos < 0 {
		pos = 0
	}
	if pos > len(data) {
		pos = len(data)
	}
	ce.Line = 1 + bytes.Count(data[:pos], []byte{'\n'})
	ce.Column = pos - bytes.LastIndexByte(data[:pos], '\n')
	return ce
}

// LoadSavedConfigChecked reads the saved config like LoadSavedConfig but
// reports a config.json that cannot be parsed (a *ConfigError) instead of
// hiding it. A missing or empty file is not an error: it returns (nil, nil).
func LoadSavedConfigChecked() (*OnboardResult, error) {
	path := configPath()
	data, err := fsretry.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var r OnboardResult
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, newConfigError(path, data, err)
	}
	// Expand paths for cross-platform compatibility.
	if r.IndexDir != "" {
		r.IndexDir = ExpandPath(r.IndexDir)
	}
	return &r, nil
}

// LoadSavedConfig reads the saved config. Returns nil if not found or if the
// file cannot be parsed; commands call LoadSavedConfigChecked up front (see
// cmd/gleann) so a malformed file is reported rather than ignored.
// Paths in the config are expanded for the current platform.
func LoadSavedConfig() *OnboardResult {
	r, err := LoadSavedConfigChecked()
	if err != nil {
		return nil
	}
	return r
}

// UnmarshalJSON reads config.json. Besides the flat keys it accepts the
// reranker values under their gleann.Config names,
// search_config.reranker_config.{max_doc_chars,base_url}; a flat key wins.
func (r *OnboardResult) UnmarshalJSON(data []byte) error {
	type plain OnboardResult
	if err := json.Unmarshal(data, (*plain)(r)); err != nil {
		return err
	}
	r.engine = engineSettings{}
	if err := json.Unmarshal(data, &r.engine); err != nil {
		return err
	}
	var nested struct {
		SearchConfig struct {
			RerankerConfig struct {
				MaxDocChars int    `json:"max_doc_chars"`
				BaseURL     string `json:"base_url"`
			} `json:"reranker_config"`
		} `json:"search_config"`
	}
	if json.Unmarshal(data, &nested) != nil {
		return nil // a search_config of another shape is not ours to judge
	}
	rc := nested.SearchConfig.RerankerConfig
	if r.RerankMaxChars == 0 {
		r.RerankMaxChars = rc.MaxDocChars
	}
	if r.RerankURL == "" {
		r.RerankURL = rc.BaseURL
	}
	return nil
}

// ApplyRerankerTo copies the saved reranker settings into cfg: the model, the
// engine, the URL and the character cut. A value already in cfg wins for the
// URL and the cut (a flag or request sets them before this runs).
func (r *OnboardResult) ApplyRerankerTo(cfg *gleann.Config) {
	if r == nil {
		return
	}
	cfg.SearchConfig.UseReranker = r.RerankEnabled
	rc := &cfg.SearchConfig.RerankerConfig
	if r.RerankModel != "" {
		rc.Model = r.RerankModel
	}
	if r.RerankProvider != "" {
		rc.Provider = gleann.RerankerProvider(r.RerankProvider)
	}
	if r.RerankURL != "" && rc.BaseURL == "" {
		rc.BaseURL = strings.TrimRight(r.RerankURL, "/")
	}
	if r.RerankMaxChars != 0 && rc.MaxDocChars == 0 {
		rc.MaxDocChars = r.RerankMaxChars
	}
}

// ApplyEmbeddingTo copies the saved embedding settings (separate server and
// key, batch size, concurrency, character cut) into cfg where cfg has no
// value yet, so command-line flags and values set earlier win.
func (r *OnboardResult) ApplyEmbeddingTo(cfg *gleann.Config) {
	if r == nil {
		return
	}
	if r.EmbeddingBaseURL != "" && cfg.EmbeddingBaseURL == "" {
		cfg.EmbeddingBaseURL = strings.TrimRight(r.EmbeddingBaseURL, "/")
	}
	if r.EmbeddingAPIKey != "" && cfg.EmbeddingAPIKey == "" {
		cfg.EmbeddingAPIKey = r.EmbeddingAPIKey
	}
	if r.EmbeddingBatchSize > 0 && cfg.EmbeddingBatchSize <= 0 {
		cfg.EmbeddingBatchSize = r.EmbeddingBatchSize
	}
	if r.EmbeddingConcurrency > 0 && cfg.EmbeddingConcurrency <= 0 {
		cfg.EmbeddingConcurrency = r.EmbeddingConcurrency
	}
	if r.EmbeddingMaxChars != nil && cfg.EmbeddingMaxChars == nil {
		v := *r.EmbeddingMaxChars
		cfg.EmbeddingMaxChars = &v
	}
	if r.EmbeddingQueryTimeout != "" && cfg.EmbeddingQueryTimeout == "" {
		cfg.EmbeddingQueryTimeout = r.EmbeddingQueryTimeout
	}
	// The pair is one setting: when cfg already has either template, the saved ones do not fill in the other.
	if cfg.BuildPromptTemplate == "" && cfg.QueryPromptTemplate == "" {
		cfg.BuildPromptTemplate, cfg.QueryPromptTemplate = r.BuildPromptTemplate, r.QueryPromptTemplate
	}
}

// ClearSavedKeys removes keys from config.json (SaveConfig merges, so an empty
// value cannot clear a key). Other keys are left as they are.
func ClearSavedKeys(keys ...string) error {
	return cfgfile.Edit(configPath(), nil, keys)
}

// ClearNestedReranker removes search_config.reranker_config.<field> (a
// gleann.Config spelling of a reranker setting that config.json also accepts,
// see OnboardResult.UnmarshalJSON) from the saved file. A flat key that is
// set or cleared must not be undone by an older nested one.
func ClearNestedReranker(field string) error {
	return cfgfile.Update(configPath(), func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		raw, ok := cur["search_config"]
		if !ok {
			return nil, nil, nil
		}
		var sc map[string]json.RawMessage
		if json.Unmarshal(raw, &sc) != nil {
			return nil, nil, nil
		}
		var rc map[string]json.RawMessage
		if json.Unmarshal(sc["reranker_config"], &rc) != nil {
			return nil, nil, nil
		}
		if _, ok := rc[field]; !ok {
			return nil, nil, nil
		}
		delete(rc, field)
		if len(rc) == 0 {
			delete(sc, "reranker_config")
		} else {
			sc["reranker_config"], _ = json.Marshal(rc)
		}
		if len(sc) == 0 {
			return nil, []string{"search_config"}, nil
		}
		return map[string]any{"search_config": sc}, nil, nil
	})
}
