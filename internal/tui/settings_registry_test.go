package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/modules/settings"
)

// Every key of config.json that OnboardResult owns must be editable from the
// settings registry (and so from both the web UI and the TUI), or listed as
// internal on purpose. This is what keeps the two screens equal.
func TestSettingsCoverEveryConfigKey(t *testing.T) {
	if missing := Settings().Uncovered(); len(missing) > 0 {
		t.Fatalf("config keys with no setting (add a field or list them in Internal): %v", missing)
	}
}

func settingsHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o700); err != nil {
		t.Fatal(err)
	}
	ResetModelOptionsCache()
	return home
}

func TestSettingsSaveClearsAndKeepsUnknownKeys(t *testing.T) {
	home := settingsHome(t)
	path := filepath.Join(home, ".gleann", "config.json")
	if err := os.WriteFile(path, []byte(`{"rerank_model":"old.gguf","rerank_enabled":true,"search_config":{"top_k":7},"rate_limit":5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := Settings()
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, errs := reg.Update(c, map[string]any{"rerank_model": "", "storage_mode": "recompute"}); len(errs) > 0 {
		t.Fatal(errs)
	}
	reg.BeforeSave(c)
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["rerank_model"]; ok {
		t.Errorf("a cleared field must be removed, got rerank_model=%v", raw["rerank_model"])
	}
	if raw["storage_mode"] != "recompute" || raw["completed"] != true {
		t.Errorf("storage_mode/completed not saved: %v", raw)
	}
	if raw["rate_limit"] == nil || raw["search_config"] == nil {
		t.Errorf("keys the registry does not own must survive a save: %v", raw)
	}
}

func TestSettingsRefuseInvalidJSON(t *testing.T) {
	home := settingsHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Settings().Load(); err == nil {
		t.Fatal("loading an invalid config.json must fail, not start from an empty config")
	}
}

func TestSettingsRerankerRecommendsCatalogModelsFirst(t *testing.T) {
	settingsHome(t)
	reg := Settings()
	c := &OnboardResult{EmbeddingProvider: "eif", RerankEnabled: true, RerankProvider: "eif"}
	f, _ := reg.Field("rerank_model")
	opts, err := f.OptionsFrom(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) < 2 || !strings.HasPrefix(opts[0].Value, "mmarco-mMiniLMv2") || !strings.Contains(opts[0].Label, "recommended") {
		t.Fatalf("the recommended multilingual reranker must come first, got %+v", opts)
	}
	if !strings.Contains(opts[0].Label, "download") {
		t.Errorf("a model that is not on disk must say where to download it: %q", opts[0].Label)
	}
}

func TestSettingsRerankFieldsFollowTheToggle(t *testing.T) {
	reg := Settings()
	c := &OnboardResult{}
	for _, k := range []string{"rerank_provider", "rerank_model"} {
		if reg.Visible(c, k) {
			t.Errorf("%s must be hidden while reranking is off", k)
		}
	}
	c.RerankEnabled = true
	for _, k := range []string{"rerank_provider", "rerank_model"} {
		if !reg.Visible(c, k) {
			t.Errorf("%s must show once reranking is on", k)
		}
	}
	if got := reg.Display(c, "rerank_provider"); !strings.HasPrefix(got, "auto") {
		t.Errorf("an unset reranker engine is auto, got %q", got)
	}
}

func TestSettingsA2ADefaultsOn(t *testing.T) {
	reg := Settings()
	c := &OnboardResult{}
	if reg.Value(c, "a2a_enabled") != true {
		t.Fatal("A2A is on unless turned off")
	}
	if err := reg.Set(c, "a2a_enabled", false); err != nil {
		t.Fatal(err)
	}
	if c.A2AEnabled == nil || *c.A2AEnabled {
		t.Fatalf("turning A2A off must store false, got %v", c.A2AEnabled)
	}
}

// TestSettingsA2ABaseURLCheck: a2a_base_url must be an http(s) URL with a
// host; it is stored without a trailing slash or "/a2a/v1" (gleann appends
// that), and an empty value clears it.
func TestSettingsA2ABaseURLCheck(t *testing.T) {
	reg := Settings()
	for _, bad := range []string{"foo", "host:8081", "ftp://x.example", "https://", "/a2a/v1"} {
		c := &OnboardResult{}
		if err := reg.Set(c, "a2a_base_url", bad); err == nil {
			t.Errorf("%q must be refused, stored %q", bad, c.A2ABaseURL)
		}
	}
	for in, want := range map[string]string{
		"https://x.example/":              "https://x.example",
		"https://x.example/gleann/a2a/v1": "https://x.example/gleann",
		"http://10.0.0.5:8081/a2a/v1/":    "http://10.0.0.5:8081",
		"":                                "",
	} {
		c := &OnboardResult{A2ABaseURL: "https://old.example"}
		if err := reg.Set(c, "a2a_base_url", in); err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if c.A2ABaseURL != want {
			t.Errorf("%q stored as %q, want %q", in, c.A2ABaseURL, want)
		}
	}
}

func TestSettingsEmbeddingListsHideRerankers(t *testing.T) {
	settingsHome(t)
	opts, _ := modelOptions(&OnboardResult{}, "eif", "embedding")
	for _, o := range opts {
		if isRerankerName(o.Value) {
			t.Errorf("a reranker must not be offered as an embedding model: %s", o.Value)
		}
	}
	var _ settings.Option // keep the import when the list is empty
}

func TestSettingsServerPolicyRoundTrip(t *testing.T) {
	home := settingsHome(t)
	path := filepath.Join(home, ".gleann", "config.json")
	if err := os.WriteFile(path, []byte(`{"cors_origins":["https://a.example"],"rate_limit":5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := Settings()
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Display(c, "cors_origins"); got != "https://a.example" {
		t.Fatalf("cors_origins shows %q", got)
	}
	if err := reg.Set(c, "cors_origins", "*"); err == nil {
		t.Error("a wildcard origin must be refused")
	}
	if _, errs := reg.Update(c, map[string]any{"cors_origins": "https://a.example/, https://b.example", "rate_burst": 300.0}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &raw)
	origins, _ := raw["cors_origins"].([]any)
	if len(origins) != 2 || origins[0] != "https://a.example" || raw["rate_limit"] != 5.0 || raw["rate_burst"] != 300.0 {
		t.Fatalf("server policy not saved as gleann reads it: %v", raw)
	}
}

func TestSettingsAuthOffOnlyOnLoopback(t *testing.T) {
	reg := Settings()
	c := &OnboardResult{ServerAddr: "0.0.0.0:8081"}
	if _, errs := reg.Update(c, map[string]any{"auth": "off"}); len(errs) == 0 {
		t.Fatal("auth off must be refused while the server listens on all interfaces")
	}
	c = &OnboardResult{ServerAddr: "127.0.0.1:8081"}
	if _, errs := reg.Update(c, map[string]any{"auth": "off"}); len(errs) > 0 {
		t.Fatalf("auth off is fine on loopback: %v", errs)
	}
}

func TestSettingsAllowedRootsRoundTrip(t *testing.T) {
	home := settingsHome(t)
	path := filepath.Join(home, ".gleann", "config.json")
	if err := os.WriteFile(path, []byte(`{"allowed_roots":["/srv/a"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := Settings()
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Display(c, "allowed_roots"); got != "/srv/a" {
		t.Fatalf("allowed_roots shows %q", got)
	}
	if _, errs := reg.Update(c, map[string]any{"allowed_roots": "/srv/a, /data/b"}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &raw)
	roots, _ := raw["allowed_roots"].([]any)
	if len(roots) != 2 || roots[0] != "/srv/a" || roots[1] != "/data/b" {
		t.Fatalf("allowed_roots not saved as a list: %v", raw)
	}
}

func TestSettingsProxyResponseHeaders(t *testing.T) {
	reg := Settings()
	f, ok := reg.Field("proxy_response_headers")
	if !ok {
		t.Fatal("the registry (TUI and web UI) must list proxy_response_headers")
	}
	for _, key := range []string{"proxy_mode", "proxy_context_intro"} {
		other, _ := reg.Field(key)
		if other == nil || other.Group != f.Group {
			t.Errorf("proxy_response_headers must sit in the group of %s", key)
		}
	}
	home := settingsHome(t)
	path := filepath.Join(home, ".gleann", "config.json")
	if err := os.WriteFile(path, []byte(`{"proxy_response_headers":["X-Upstream-Budget"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Display(c, "proxy_response_headers"); got != "X-Upstream-Budget" {
		t.Fatalf("shows %q", got)
	}
	for _, bad := range []string{"Connection", "Set-Cookie", "content-length", "Access-Control-Allow-Origin", "www-authenticate", "X-Ok, Proxy-Foo", "bad name"} {
		if err := reg.Set(c, "proxy_response_headers", bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if _, errs := reg.Update(c, map[string]any{"proxy_response_headers": " x-a ,X-B,, "}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &raw)
	list, _ := raw["proxy_response_headers"].([]any)
	if len(list) != 2 || list[0] != "x-a" || list[1] != "X-B" {
		t.Fatalf("not saved as a list: %v", raw)
	}
}

func TestSettingsProxyUpstreams(t *testing.T) {
	reg := Settings()
	f, ok := reg.Field("proxy_upstreams")
	if !ok {
		t.Fatal("the registry (TUI and web UI) must list proxy_upstreams")
	}
	if other, _ := reg.Field("proxy_response_headers"); other == nil || other.Group != f.Group {
		t.Error("proxy_upstreams must sit in the services group")
	}
	if f.Label != "Allowed LLM servers for pass-through requests" {
		t.Errorf("label %q", f.Label)
	}
	for _, leak := range []string{"restart", "Restart"} {
		if strings.Contains(f.Help, leak) {
			t.Errorf("the help says %q, but the list applies live: %s", leak, f.Help)
		}
	}
	for _, want := range []string{"X-Gleann-Upstream", "no API key", "GLEANN_PROXY_UPSTREAMS", "IP addresses"} {
		if !strings.Contains(f.Help, want) {
			t.Errorf("help lacks %q: %s", want, f.Help)
		}
	}
	home := settingsHome(t)
	path := filepath.Join(home, ".gleann", "config.json")
	if err := os.WriteFile(path, []byte(`{"proxy_upstreams":["http://10.0.0.20:8080"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.Display(c, "proxy_upstreams"); got != "http://10.0.0.20:8080" {
		t.Fatalf("shows %q", got)
	}
	for _, bad := range []string{"10.0.0.20:8080", "ftp://h", "http://u:p@h", "http://h/api", "http://h?x", "http://ok:1, http://bücher.example", "http://127.1"} {
		if err := reg.Set(c, "proxy_upstreams", bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if got := reg.Display(c, "proxy_upstreams"); got != "http://10.0.0.20:8080" {
		t.Fatalf("a refused edit changed the value: %q", got)
	}
	if _, errs := reg.Update(c, map[string]any{"proxy_upstreams": " HTTP://Host-A:80/ , http://10.0.0.21:9998/v1,, http://host-a "}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if got := reg.Display(c, "proxy_upstreams"); got != "http://host-a, http://10.0.0.21:9998" {
		t.Fatalf("not shown in canonical form: %q", got)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &raw)
	list, _ := raw["proxy_upstreams"].([]any)
	if len(list) != 2 || list[0] != "http://host-a" || list[1] != "http://10.0.0.21:9998" {
		t.Fatalf("not saved as a list of canonical URLs: %v", raw)
	}
	if _, errs := reg.Update(c, map[string]any{"proxy_upstreams": ""}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "proxy_upstreams") {
		t.Fatalf("not cleared: %s", data)
	}
}

func TestSettingsProxyUpstreamsEnvLockedInTUI(t *testing.T) {
	reg := Settings()
	home := settingsHome(t)
	_ = home
	t.Setenv("GLEANN_PROXY_UPSTREAMS", "http://10.0.0.50:8080")
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}
	f, _ := reg.Field("proxy_upstreams")
	if p := f.Placeholder(c); !strings.Contains(p, "GLEANN_PROXY_UPSTREAMS") {
		t.Fatalf("placeholder %q", p)
	}
	if _, errs := reg.Update(c, map[string]any{"proxy_upstreams": "http://10.0.0.20:8080"}); len(errs) > 0 {
		t.Fatal(errs)
	}
	if err := reg.Save(c); err != nil {
		t.Fatal(err)
	}
	if len(c.notices) != 1 || c.notices[0].Key != "proxy_upstreams" {
		t.Fatalf("notices: %v", c.notices)
	}
}

func TestSettingsRAGFieldsDefaultsAndVisibility(t *testing.T) {
	settingsHome(t)
	reg := Settings()
	c, err := reg.Load()
	if err != nil {
		t.Fatal(err)
	}

	wantDefaults := map[string]any{
		"rag.retrieval.hybrid_alpha":             0.7,
		"rag.retrieval.fusion":                   "rrf",
		"rag.retrieval.adaptive_alpha":           false,
		"rag.retrieval.doc_prior":                false,
		"rag.retrieval.doc_prior_weight":         0.15,
		"rag.retrieval.bm25f":                    false,
		"rag.graph.context":                      false,
		"rag.graph.parent_merge":                 true,
		"rag.graph.crossref":                     true,
		"rag.context.mode":                       "auto",
		"rag.context.token_budget":               0,
		"rag.context.tree_search.enabled":        false,
		"rag.context.tree_search.mode":           "llm",
		"rag.context.tree_search.max_sections":   5,
		"rag.context.tree_search.hybrid_anchors": 3,
		"rag.rerank.query_biased_window":         false,
		"rag.ingestion.enrich_doc_context":       false,
	}
	for k, want := range wantDefaults {
		if _, ok := reg.Field(k); !ok {
			t.Fatalf("missing setting field %q", k)
		}
		if got := reg.Value(c, k); got != want {
			t.Errorf("%s default = %#v, want %#v", k, got, want)
		}
	}
	if _, ok := reg.Field("rag.retrieval.neighbor_window"); ok {
		t.Fatal("rag.retrieval.neighbor_window must not be exposed in primary TUI/Web settings")
	}
	for _, expKey := range []string{"rag.retrieval.bm25f", "rag.rerank.query_biased_window"} {
		f, ok := reg.Field(expKey)
		if !ok {
			t.Fatalf("missing experimental setting field %q", expKey)
		}
		if f.Group != groupExperimental {
			t.Errorf("%s group = %q, want %q", expKey, f.Group, groupExperimental)
		}
		if !strings.Contains(strings.ToLower(f.Label), "(experimental)") {
			t.Errorf("%s label %q must indicate (experimental)", expKey, f.Label)
		}
	}

	for _, hidden := range []string{
		"rag.retrieval.doc_prior_weight",
		"rag.rerank.query_biased_window",
		"rag.context.tree_search.mode",
		"rag.context.tree_search.max_sections",
		"rag.context.tree_search.hybrid_anchors",
	} {
		if reg.Visible(c, hidden) {
			t.Errorf("%s must be hidden while its toggle is off", hidden)
		}
	}
	c.RerankEnabled = true
	if !reg.Visible(c, "rag.rerank.query_biased_window") {
		t.Error("rag.rerank.query_biased_window must be visible when rerank_enabled is true")
	}
	if err := reg.Set(c, "rag.retrieval.doc_prior", true); err != nil {
		t.Fatal(err)
	}
	if !reg.Visible(c, "rag.retrieval.doc_prior_weight") {
		t.Error("rag.retrieval.doc_prior_weight must be visible when rag.retrieval.doc_prior is true")
	}
	if err := reg.Set(c, "rag.context.tree_search.enabled", true); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{
		"rag.context.tree_search.mode",
		"rag.context.tree_search.max_sections",
		"rag.context.tree_search.hybrid_anchors",
	} {
		if !reg.Visible(c, k) {
			t.Errorf("%s must be visible when tree search is enabled", k)
		}
	}
}

func TestSettingsRAGRoundTripAndUntouchedNoWrite(t *testing.T) {
	home := settingsHome(t)
	path := filepath.Join(home, ".gleann", "config.json")
	h := Settings().Handler(nil)

	// Saving an unrelated field must not materialize a "rag" block.
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"values":{"quiet":true}}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("unrelated PUT failed: %d %s", w.Code, w.Body.String())
	}
	raw := map[string]any{}
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["rag"]; ok {
		t.Fatalf("unrelated save must not write rag block, got %v", raw["rag"])
	}

	// Invalid rag.* values must be rejected with 422.
	bad := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"values":{"rag.retrieval.fusion":"bad","rag.context.tree_search.max_sections":99,"rag.retrieval.doc_prior_weight":0.9}}`))
	bad.Header.Set("Content-Type", "application/json")
	bw := httptest.NewRecorder()
	h.ServeHTTP(bw, bad)
	if bw.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for invalid rag values, got %d %s", bw.Code, bw.Body.String())
	}

	// Explicit zero/false overrides must survive save and reload.
	put := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"values":{
		"rag.retrieval.fusion":"convex",
		"rag.retrieval.hybrid_alpha":0,
		"rag.graph.crossref":false,
		"rag.graph.context":true,
		"rag.ingestion.enrich_doc_context":true,
		"rag.rerank.query_biased_window":true
	}}`))
	put.Header.Set("Content-Type", "application/json")
	pw := httptest.NewRecorder()
	h.ServeHTTP(pw, put)
	if pw.Code != http.StatusOK {
		t.Fatalf("rag PUT failed: %d %s", pw.Code, pw.Body.String())
	}

	reloaded, err := Settings().Load()
	if err != nil {
		t.Fatal(err)
	}
	reg := Settings()
	if got := reg.Value(reloaded, "rag.retrieval.fusion"); got != "convex" {
		t.Errorf("fusion = %#v, want convex", got)
	}
	if got := reg.Value(reloaded, "rag.retrieval.hybrid_alpha"); got != 0.0 {
		t.Errorf("hybrid_alpha = %#v, want 0", got)
	}
	if got := reg.Value(reloaded, "rag.graph.crossref"); got != false {
		t.Errorf("crossref = %#v, want false", got)
	}
	if got := reg.Value(reloaded, "rag.graph.context"); got != true {
		t.Errorf("graph.context = %#v, want true", got)
	}
	if got := reg.Value(reloaded, "rag.ingestion.enrich_doc_context"); got != true {
		t.Errorf("enrich_doc_context = %#v, want true", got)
	}
	if got := reg.Value(reloaded, "rag.rerank.query_biased_window"); got != true {
		t.Errorf("query_biased_window = %#v, want true", got)
	}
}
