package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

var embeddingKeys = []string{"embedding_base_url", "embedding_api_key", "embedding_batch_size", "embedding_concurrency", "embedding_max_chars"}

func TestEmbeddingSettingsAreListedInTheEmbeddingGroup(t *testing.T) {
	reg := Settings()
	for _, k := range embeddingKeys {
		var found bool
		for _, f := range reg.Fields {
			if f.Key == k {
				found = true
				if f.Group != groupEmbedding {
					t.Errorf("%s is in group %q, want %q", k, f.Group, groupEmbedding)
				}
			}
		}
		if !found {
			t.Errorf("settings registry has no %s", k)
		}
	}
}

func TestEmbeddingSettingsRefuseBadValues(t *testing.T) {
	settingsHome(t)
	reg := Settings()
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, vals := range map[string]map[string]any{
		"negative batch size":  {"embedding_batch_size": -1},
		"negative concurrency": {"embedding_concurrency": -3},
		"max chars below -1":   {"embedding_max_chars": -2},
		"not a URL":            {"embedding_base_url": "not a url"},
		"wrong scheme":         {"embedding_base_url": "ftp://host/x"},
		"no host":              {"embedding_base_url": "http://"},
	} {
		if _, errs := reg.Update(c, vals); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, errs := reg.Update(c, map[string]any{
		"embedding_base_url": "http://127.0.0.1:8080/v1", "embedding_batch_size": 8,
		"embedding_concurrency": 2, "embedding_max_chars": 0, "embedding_api_key": "k"}); len(errs) > 0 {
		t.Fatalf("valid values refused: %v", errs)
	}
}

func readConfigJSON(t *testing.T, home string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".gleann", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func settingsRequest(t *testing.T, h http.Handler, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/api/settings", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSettingsAPIEmbeddingKeysRoundTripAndRedactSecret(t *testing.T) {
	home := settingsHome(t)
	h := Settings().Handler(nil)

	w := settingsRequest(t, h, http.MethodPut, `{"values":{"embedding_base_url":"http://emb.example:9000/v1","embedding_api_key":"s3cret-key",`+
		`"embedding_batch_size":16,"embedding_concurrency":4,"embedding_max_chars":0}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "s3cret-key") {
		t.Fatalf("PUT response leaks the key: %s", w.Body.String())
	}
	saved := readConfigJSON(t, home)
	if saved["embedding_base_url"] != "http://emb.example:9000/v1" || saved["embedding_api_key"] != "s3cret-key" ||
		saved["embedding_batch_size"] != float64(16) || saved["embedding_concurrency"] != float64(4) {
		t.Fatalf("saved config: %v", saved)
	}
	if v, ok := saved["embedding_max_chars"]; !ok || v != float64(0) {
		t.Fatalf("embedding_max_chars 0 must be saved as 0 (no cut), got %v (present=%v)", v, ok)
	}

	w = settingsRequest(t, h, http.MethodGet, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET: %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, "s3cret-key") {
		t.Fatalf("GET /api/settings leaks the embedding key: %s", body)
	}
	for _, k := range embeddingKeys {
		if !strings.Contains(body, `"`+k+`"`) {
			t.Errorf("GET /api/settings lacks %s", k)
		}
	}
	if !strings.Contains(body, "http://emb.example:9000/v1") {
		t.Errorf("GET /api/settings lacks the saved URL: %s", body)
	}

	// -1 puts the character cut back to its default: the key is removed.
	if w = settingsRequest(t, h, http.MethodPut, `{"values":{"embedding_max_chars":-1}}`); w.Code != http.StatusOK {
		t.Fatalf("PUT -1: %d %s", w.Code, w.Body.String())
	}
	if v, ok := readConfigJSON(t, home)["embedding_max_chars"]; ok {
		t.Fatalf("embedding_max_chars -1 must clear the key, got %v", v)
	}
}

// A saved config without the key keeps the default cut (nil), and a save of
// an unrelated setting must not turn it into 0 (no cut).
func TestSettingsSaveLeavesUnsetMaxCharsUnset(t *testing.T) {
	home := settingsHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), []byte(`{"embedding_provider":"openai"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := LoadSavedConfig(); r == nil || r.EmbeddingMaxChars != nil {
		t.Fatalf("an old config must load with the cut unset, got %+v", r)
	}
	w := settingsRequest(t, Settings().Handler(nil), http.MethodPut, `{"values":{"embedding_batch_size":5}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if v, ok := readConfigJSON(t, home)["embedding_max_chars"]; ok {
		t.Fatalf("embedding_max_chars appeared after an unrelated save: %v", v)
	}
	// A programmatic save that never loaded the registry keeps the value too.
	zero := 0
	reg := Settings()
	if err := reg.Save(&OnboardResult{EmbeddingProvider: "openai", EmbeddingMaxChars: &zero}); err != nil {
		t.Fatal(err)
	}
	if v := readConfigJSON(t, home)["embedding_max_chars"]; v != float64(0) {
		t.Fatalf("a save that did not touch the field lost its 0: %v", v)
	}
}

func TestMergeConfigKeepsZeroMaxChars(t *testing.T) {
	zero := 0
	got := mergeConfig(&OnboardResult{EmbeddingBatchSize: 9}, &OnboardResult{EmbeddingMaxChars: &zero})
	if got.EmbeddingMaxChars == nil || *got.EmbeddingMaxChars != 0 || got.EmbeddingBatchSize != 9 {
		t.Fatalf("merge: %+v", got)
	}
}

func TestApplyEmbeddingToKeepsExistingValues(t *testing.T) {
	zero := 0
	saved := &OnboardResult{EmbeddingBaseURL: "http://saved.example/", EmbeddingAPIKey: "saved", EmbeddingBatchSize: 5,
		EmbeddingConcurrency: 3, EmbeddingMaxChars: &zero}
	var cfg gleann.Config
	saved.ApplyEmbeddingTo(&cfg)
	if cfg.EmbeddingBaseURL != "http://saved.example" || cfg.EmbeddingAPIKey != "saved" || cfg.EmbeddingBatchSize != 5 ||
		cfg.EmbeddingConcurrency != 3 || cfg.EmbeddingMaxChars == nil || *cfg.EmbeddingMaxChars != 0 {
		t.Fatalf("not applied: %+v", cfg)
	}
	ten := 10
	cfg = gleann.Config{EmbeddingBaseURL: "http://flag.example", EmbeddingBatchSize: 1, EmbeddingMaxChars: &ten}
	saved.ApplyEmbeddingTo(&cfg)
	if cfg.EmbeddingBaseURL != "http://flag.example" || cfg.EmbeddingBatchSize != 1 || *cfg.EmbeddingMaxChars != 10 {
		t.Fatalf("a value already set was overwritten: %+v", cfg)
	}
}

// The model list of an embedding field comes from the embedding server when
// one is configured, not from the chat server.
func TestModelOptionsUseEmbeddingServerForEmbeddingModels(t *testing.T) {
	settingsHome(t)
	hits := map[string]int{}
	mk := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits[name]++
			_, _ = w.Write([]byte(`{"data":[{"id":"text-embedding-x"}]}`))
		}))
	}
	chat, emb := mk("chat"), mk("emb")
	defer chat.Close()
	defer emb.Close()
	c := &OnboardResult{EmbeddingProvider: "openai", OpenAIBaseURL: chat.URL, EmbeddingBaseURL: emb.URL}
	opts, err := modelOptions(c, "openai", "embedding")
	if err != nil {
		t.Fatal(err)
	}
	if hits["emb"] == 0 || hits["chat"] != 0 {
		t.Fatalf("model list requests: %v (options %v)", hits, opts)
	}
}

// A client that sends back the redaction marker means "unchanged": no secret
// field may save the marker as the key.
func TestSettingsPutPlaceholderKeepsStoredSecrets(t *testing.T) {
	home := settingsHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"),
		[]byte(`{"openai_api_key":"real-openai","embedding_api_key":"real-emb","ollama_api_key":"real-ollama","anthropic_api_key":"real-anth"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := settingsRequest(t, Settings().Handler(nil), http.MethodPut, `{"values":{"openai_api_key":"********","embedding_api_key":"********",`+
		`"ollama_api_key":"********","anthropic_api_key":"********","embedding_batch_size":4}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	saved := readConfigJSON(t, home)
	for k, want := range map[string]string{"openai_api_key": "real-openai", "embedding_api_key": "real-emb",
		"ollama_api_key": "real-ollama", "anthropic_api_key": "real-anth"} {
		if saved[k] != want {
			t.Errorf("%s = %v, want %s kept", k, saved[k], want)
		}
	}
}

// Changing the endpoint a key belongs to drops the key unless the request
// sends one, as POST /api/config does.
func TestSettingsPutDropsEmbeddingKeyWhenEndpointMoves(t *testing.T) {
	home := settingsHome(t)
	write := func() {
		if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"),
			[]byte(`{"embedding_base_url":"http://emb.example","embedding_api_key":"real-emb"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := Settings().Handler(nil)
	put := func(body string) {
		if w := settingsRequest(t, h, http.MethodPut, body); w.Code != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", body, w.Code, w.Body.String())
		}
	}
	write()
	put(`{"values":{"embedding_base_url":"http://other.example"}}`)
	if k, ok := readConfigJSON(t, home)["embedding_api_key"]; ok {
		t.Fatalf("the key followed the endpoint to another server: %v", k)
	}
	write()
	put(`{"values":{"embedding_base_url":"http://other.example","embedding_api_key":"new-key"}}`)
	if k := readConfigJSON(t, home)["embedding_api_key"]; k != "new-key" {
		t.Fatalf("a key sent with the new endpoint was lost: %v", k)
	}
	write()
	put(`{"values":{"embedding_base_url":"http://emb.example","embedding_batch_size":3}}`)
	if k := readConfigJSON(t, home)["embedding_api_key"]; k != "real-emb" {
		t.Fatalf("an unmoved endpoint lost the key: %v", k)
	}
	// While embedding_base_url is empty the key follows openai_base_url.
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"),
		[]byte(`{"openai_base_url":"http://chat.example","embedding_api_key":"real-emb"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	put(`{"values":{"openai_base_url":"http://elsewhere.example"}}`)
	if k, ok := readConfigJSON(t, home)["embedding_api_key"]; ok {
		t.Fatalf("the key followed openai_base_url to another server: %v", k)
	}
}

// A cosmetic edit of the endpoint (spaces, a trailing slash, the case of the
// scheme and host) is the same server: the key stays and no notice is sent.
func TestSettingsPutKeepsEmbeddingKeyOnCosmeticURLEdit(t *testing.T) {
	home := settingsHome(t)
	h := SettingsHandler(Settings())
	for _, url := range []string{"http://emb.example/", " http://emb.example ", "HTTP://EMB.Example", "http://emb.example///"} {
		if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"),
			[]byte(`{"embedding_base_url":"http://emb.example","embedding_api_key":"real-emb"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		w := settingsRequest(t, h, http.MethodPut, `{"values":{"embedding_base_url":"`+url+`"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("PUT %q: %d %s", url, w.Code, w.Body.String())
		}
		if k := readConfigJSON(t, home)["embedding_api_key"]; k != "real-emb" {
			t.Errorf("edit to %q dropped the key: %v", url, k)
		}
		if strings.Contains(w.Body.String(), "notices") {
			t.Errorf("edit to %q sent a notice: %s", url, w.Body.String())
		}
	}
}

// When the key really is dropped the answer says so.
func TestSettingsPutNamesTheDroppedEmbeddingKey(t *testing.T) {
	home := settingsHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"),
		[]byte(`{"embedding_base_url":"http://emb.example","embedding_api_key":"real-emb"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := SettingsHandler(Settings())
	w := settingsRequest(t, h, http.MethodPut, `{"values":{"embedding_base_url":"http://other.example"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Saved   []string `json:"saved"`
		Notices []Notice `json:"notices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Notices) != 1 || got.Notices[0].Key != "embedding_api_key" || got.Notices[0].Message == "" || len(got.Saved) == 0 {
		t.Fatalf("notices = %+v (saved %v)", got.Notices, got.Saved)
	}
	if strings.Contains(w.Body.String(), "real-emb") {
		t.Fatalf("the answer leaks the key: %s", w.Body.String())
	}
	// The next save does not repeat it, and a key-less config never notices.
	w = settingsRequest(t, h, http.MethodPut, `{"values":{"embedding_base_url":"http://third.example"}}`)
	if strings.Contains(w.Body.String(), "notices") {
		t.Fatalf("a second save repeated the notice: %s", w.Body.String())
	}
}

// The TUI settings screen shows the same notice.
func TestSettingsScreenSaysWhenItDropsTheEmbeddingKey(t *testing.T) {
	home := settingsHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"),
		[]byte(`{"embedding_base_url":"http://emb.example","embedding_api_key":"real-emb"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewSettingsModel()
	m.change("embedding_base_url", func(c *OnboardResult) error { c.EmbeddingBaseURL = "http://emb.example/"; return nil })
	if m.err != nil || strings.Contains(m.notice, "embedding_api_key") {
		t.Fatalf("a cosmetic edit: err %v notice %q", m.err, m.notice)
	}
	if k := readConfigJSON(t, home)["embedding_api_key"]; k != "real-emb" {
		t.Fatalf("a trailing slash dropped the key: %v", k)
	}
	m.change("embedding_base_url", func(c *OnboardResult) error { c.EmbeddingBaseURL = "http://other.example"; return nil })
	if m.err != nil || !strings.Contains(m.notice, "embedding_api_key") {
		t.Fatalf("a real move: err %v notice %q", m.err, m.notice)
	}
	if _, ok := readConfigJSON(t, home)["embedding_api_key"]; ok {
		t.Fatal("the key stayed")
	}
}

// ClearSavedKeys goes through the one writer: it keeps unknown keys and a
// symlinked config.json, and does not create a file when there is none.
func TestClearSavedKeysUsesTheSharedWriter(t *testing.T) {
	home := settingsHome(t)
	if err := ClearSavedKeys("embedding_api_key"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gleann", "config.json")); !os.IsNotExist(err) {
		t.Fatalf("clearing keys of a missing config created it: %v", err)
	}
	target := filepath.Join(home, "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"zz_future_key":{"a":1},"embedding_api_key":"k","top_k":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".gleann", "config.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	if err := ClearSavedKeys("embedding_api_key"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config.json is no longer a symlink: %v", err)
	}
	raw, _ := os.ReadFile(target)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["embedding_api_key"]; ok || m["top_k"] != float64(7) || m["zz_future_key"] == nil {
		t.Fatalf("after ClearSavedKeys: %s", raw)
	}
}
