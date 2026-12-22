package multimodal

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// The language is a form field next to the file, and is left out when empty.
func TestTranscribeViaPluginSendsLanguageField(t *testing.T) {
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/convert" {
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		v := "<none>"
		if vals, ok := r.MultipartForm.Value["language"]; ok {
			v = vals[0]
		}
		got.Store(v)
		_, _ = w.Write([]byte(`{"markdown":"merhaba"}`))
	}))
	defer srv.Close()
	f := filepath.Join(t.TempDir(), "a.wav")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"tr", ""} {
		want := lang
		if want == "" {
			want = "<none>"
		}
		if _, err := transcribeViaPlugin(srv.URL, f, lang); err != nil {
			t.Fatal(err)
		}
		if got.Load() != want {
			t.Errorf("language %q: the plugin saw %v, want %q", lang, got.Load(), want)
		}
	}
}

// A transcript made with another language (or none) is not served from the
// cache, while a file with no language set keeps its old cache key.
func TestAudioLanguageIsPartOfTheCacheKey(t *testing.T) {
	t.Setenv("GLEANN_MULTIMODAL_CACHE_DIR", t.TempDir())
	var langs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/convert" {
			return
		}
		_ = r.ParseMultipartForm(1 << 20)
		l := "<none>"
		if v, ok := r.MultipartForm.Value["language"]; ok {
			l = v[0]
		}
		langs = append(langs, l)
		_, _ = w.Write([]byte(`{"markdown":"transcript ` + l + `"}`))
	}))
	defer srv.Close()
	t.Setenv("GLEANN_AUDIO_PLUGIN_URL", srv.URL)
	f := filepath.Join(t.TempDir(), "clip.mp3")
	if err := os.WriteFile(f, []byte("ID3 audio"), 0o600); err != nil {
		t.Fatal(err)
	}

	auto := NewPluginProcessor()
	tr := NewPluginProcessor()
	tr.AudioLanguage = "tr"
	for i, c := range []struct {
		p    *Processor
		want string
	}{{auto, "transcript <none>"}, {tr, "transcript tr"}, {auto, "transcript <none>"}, {tr, "transcript tr"}} {
		r := c.p.ProcessFile(f)
		if r.Error != nil || r.Description != c.want {
			t.Fatalf("call %d: %q, %v; want %q", i, r.Description, r.Error, c.want)
		}
	}
	both := NewPluginProcessor()
	both.AudioLanguage = "tr,en"
	for i := 0; i < 2; i++ {
		if r := both.ProcessFile(f); r.Error != nil || r.Description != "transcript tr,en" {
			t.Fatalf("list call %d: %q, %v", i, r.Description, r.Error)
		}
	}
	if len(langs) != 3 || langs[2] != "tr,en" {
		t.Errorf("a candidate list is its own cache key and goes to the plugin as is: %v", langs)
	}
}

// With no language set the cache key is the one v1.24.0 used, so existing
// cache entries still hit; a language only changes the key for audio that goes
// to the transcription plugin.
func TestUnsetAudioLanguageKeepsTheOldCacheKey(t *testing.T) {
	t.Setenv("GLEANN_MULTIMODAL_CACHE_DIR", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"hello"}`))
	}))
	defer srv.Close()
	t.Setenv("GLEANN_AUDIO_PLUGIN_URL", srv.URL)
	f := filepath.Join(t.TempDir(), "clip.mp3")
	if err := os.WriteFile(f, []byte("ID3 audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewPluginProcessor()
	if r := p.ProcessFile(f); r.Error != nil {
		t.Fatal(r.Error)
	}
	// The v1.24.0 key: model "audio-plugin:<url>", prompt language p.Lang.
	old, _ := fileFingerprint(f, "audio-plugin:"+srv.URL, p.Lang)
	if _, ok := loadCached(old); !ok {
		t.Fatal("the unset language no longer uses the v1.24.0 cache key")
	}
	withLang, _ := fileFingerprint(f, "audio-plugin:"+srv.URL+"|audio-language:tr", p.Lang)
	if _, ok := loadCached(withLang); ok {
		t.Fatal("an entry exists under the language key before any language was used")
	}
}

// Audio that is not sent to the transcription plugin (no plugin URL: a
// model-native path) keeps its cache key whatever the language setting says.
func TestAudioLanguageNotInKeyWithoutPlugin(t *testing.T) {
	t.Setenv("GLEANN_AUDIO_PLUGIN_URL", "")
	t.Setenv("GLEANN_MULTIMODAL_CACHE_DIR", t.TempDir())
	f := filepath.Join(t.TempDir(), "clip.mp3")
	if err := os.WriteFile(f, []byte("ID3 audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Processor{Model: "gemma4", Lang: "en", AudioLanguage: "tr"}
	// The model call fails (no server), which must not matter: only the key
	// is of interest, through what a successful call would have been stored
	// under. Check the fingerprint the processor computes.
	if key := p.audioCacheModel(f); key != "gemma4" {
		t.Errorf("model part of the key = %q, want it unchanged", key)
	}
}

// A plugin that refuses the language (400) is reported with the language that
// was sent, so the user sees which setting to fix.
func TestPluginRejectingLanguageNamesIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"unknown language \"xx\""}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	f := filepath.Join(t.TempDir(), "a.wav")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := transcribeViaPlugin(srv.URL, f, "tr,xx")
	if err == nil || !strings.Contains(err.Error(), `audio_language "tr,xx"`) || !strings.Contains(err.Error(), `unknown language`) {
		t.Fatalf("error = %v", err)
	}
	// Without a language a 400 is reported as before.
	if _, err := transcribeViaPlugin(srv.URL, f, ""); err == nil || strings.Contains(err.Error(), "audio_language") {
		t.Fatalf("error = %v", err)
	}
}
