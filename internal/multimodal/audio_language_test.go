package multimodal

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// The language is a form field next to the file, and is left out when empty.
func TestTranscribeViaPluginSendsLanguageField(t *testing.T) {
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	langs = langs[:2]
	if len(langs) != 2 {
		t.Errorf("the plugin was called %d times (%v), want 2: the repeats come from the cache", len(langs), langs)
	}
}
