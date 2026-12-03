package tui

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// fullConfigFixture is a config.json with a value for every key OnboardResult owns (a sentinel of its own type)
// plus one key no version of gleann knows.
func fullConfigFixture(t *testing.T) map[string]any {
	t.Helper()
	var r OnboardResult
	rv := reflect.ValueOf(&r).Elem()
	for i := 0; i < rv.NumField(); i++ {
		f := rv.Type().Field(i)
		if f.PkgPath != "" || strings.HasPrefix(f.Tag.Get("json"), "-") {
			continue
		}
		fillSentinel(rv.Field(i), f.Name)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["future_setting"] = map[string]any{"nested": []any{1.0, "two", map[string]any{"three": true}}}
	for _, k := range onboardJSONKeys() {
		if _, ok := m[k]; !ok {
			t.Fatalf("fixture lacks key %s", k)
		}
	}
	return m
}

func fillSentinel(v reflect.Value, name string) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("sentinel-" + name)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(int64(40 + len(name)%60))
	case reflect.Float32, reflect.Float64:
		v.SetFloat(0.5 * float64(1+len(name)%5))
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		fillSentinel(p.Elem(), name)
		v.Set(p)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fillSentinel(s.Index(0), name+"[0]")
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		k := reflect.New(v.Type().Key()).Elem()
		fillSentinel(k, name+".key")
		val := reflect.New(v.Type().Elem()).Elem()
		fillSentinel(val, name+".value")
		m.SetMapIndex(k, val)
		v.Set(m)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath == "" {
				fillSentinel(v.Field(i), name+"."+v.Type().Field(i).Name)
			}
		}
	}
}

func writeFixture(t *testing.T, m map[string]any) {
	t.Helper()
	data, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(configPath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func diskConfig(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(configPath())
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("config.json is not valid JSON: %v", err)
	}
	return m
}

// assertOnlyChanged fails unless every key of before has the same value on disk now, except the keys in changed,
// which must hold the given values.
func assertOnlyChanged(t *testing.T, how string, before map[string]any, changed map[string]any) {
	t.Helper()
	after := diskConfig(t)
	for k, v := range before {
		if want, ok := changed[k]; ok {
			if !reflect.DeepEqual(after[k], want) {
				t.Errorf("%s: %s = %#v, want the new value %#v", how, k, after[k], want)
			}
			continue
		}
		if !reflect.DeepEqual(after[k], v) {
			t.Errorf("%s: unrelated key %s changed or was lost: %#v -> %#v", how, k, v, after[k])
		}
	}
	for k, v := range changed {
		if _, ok := before[k]; !ok && !reflect.DeepEqual(after[k], v) {
			t.Errorf("%s: new key %s = %#v, want %#v", how, k, after[k], v)
		}
	}
}

// Every writer of config.json keeps every key it does not change: the keys OnboardResult owns (embedding, proxy,
// cors_origins, allowed_roots, rate_limit ...) and a key this version does not know.
func TestSavingConfigKeepsEveryOtherKey(t *testing.T) {
	writers := []struct {
		name    string
		write   func(t *testing.T)
		changed map[string]any
	}{
		{"SaveConfig", func(t *testing.T) {
			if err := SaveConfig(OnboardResult{EmbeddingModel: "changed-model"}); err != nil {
				t.Fatal(err)
			}
		}, map[string]any{"embedding_model": "changed-model"}},
		{"SaveConfigExact", func(t *testing.T) {
			c := LoadSavedConfig()
			c.LLMModel = "changed-llm"
			if err := SaveConfigExact(*c); err != nil {
				t.Fatal(err)
			}
		}, map[string]any{"llm_model": "changed-llm"}},
		{"UpdateConfig", func(t *testing.T) {
			if err := UpdateConfig(func(c *OnboardResult) { c.TopK = 77 }); err != nil {
				t.Fatal(err)
			}
		}, map[string]any{"top_k": 77.0}},
		{"settings registry", func(t *testing.T) {
			reg := Settings()
			c, err := reg.Load()
			if err != nil {
				t.Fatal(err)
			}
			if err := reg.Set(c, "proxy_response_headers", "X-Changed"); err != nil {
				t.Fatal(err)
			}
			if err := reg.Save(c); err != nil {
				t.Fatal(err)
			}
		}, map[string]any{"proxy_response_headers": []any{"X-Changed"}}},
	}
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			settingsHome(t)
			fixture := fullConfigFixture(t)
			writeFixture(t, fixture)
			w.write(t)
			assertOnlyChanged(t, w.name, fixture, w.changed)
		})
	}
}

// SaveConfig stores every value it is given, not just the ones a hand-kept list of fields copies.
func TestSaveConfigStoresListAndProxyKeys(t *testing.T) {
	settingsHome(t)
	fixture := map[string]any{"embedding_model": "m", "future_setting": []any{"x"}}
	writeFixture(t, fixture)
	if err := SaveConfig(OnboardResult{
		CORSOrigins: []string{"https://a.example"}, AllowedRoots: []string{"/srv"}, ProxyMode: "passthrough",
		ProxyContextIntro: "hi", ProxyCover: true, ProxyResponseHeaders: []string{"X-A"}, RateLimit: 5,
	}); err != nil {
		t.Fatal(err)
	}
	assertOnlyChanged(t, "SaveConfig", fixture, map[string]any{
		"cors_origins": []any{"https://a.example"}, "allowed_roots": []any{"/srv"}, "proxy_mode": "passthrough",
		"proxy_context_intro": "hi", "proxy_cover": true, "proxy_response_headers": []any{"X-A"}, "rate_limit": 5.0,
	})
}

// A key whose stored value has the wrong type makes the struct load fail; a save must still not delete the keys
// it could not read.
func TestSaveConfigKeepsKeysWhenTheFileCannotBeLoadedIntoTheStruct(t *testing.T) {
	settingsHome(t)
	fixture := fullConfigFixture(t)
	fixture["rate_limit"] = "fast" // not a number
	writeFixture(t, fixture)
	if err := SaveConfig(OnboardResult{EmbeddingModel: "changed-model"}); err != nil {
		t.Fatal(err)
	}
	assertOnlyChanged(t, "SaveConfig over a mistyped key", fixture, map[string]any{"embedding_model": "changed-model"})
}
