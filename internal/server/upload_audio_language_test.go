package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// An uploaded audio file is transcribed with the audio_language setting of the
// running server, and without a language field when it is not set.
func TestUploadSendsAudioLanguageToTranscriptionPlugin(t *testing.T) {
	for _, tc := range []struct{ cfg, want string }{{"tr", "tr"}, {"", "<none>"}} {
		t.Run("language="+tc.cfg, func(t *testing.T) {
			s, h, _ := newBuildServer(t)
			t.Setenv("GLEANN_AUDIO_LANGUAGE", "")
			t.Setenv("GLEANN_MULTIMODAL_MODEL", "")
			t.Setenv("GLEANN_MULTIMODAL_CACHE_DIR", t.TempDir())
			var seen atomic.Value
			plugin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/convert" {
					return
				}
				_ = r.ParseMultipartForm(1 << 20)
				lang := "<none>"
				if v, ok := r.MultipartForm.Value["language"]; ok {
					lang = v[0]
				}
				seen.Store(lang)
				_ = json.NewEncoder(w).Encode(map[string]any{"markdown": "Transcript: the heron sings at dawn."})
			}))
			defer plugin.Close()
			t.Setenv("GLEANN_AUDIO_PLUGIN_URL", plugin.URL)
			s.config.AudioLanguage = tc.cfg

			w := doUpload(t, h, "snd", "memo.mp3", "ID3 fake audio")
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"indexed"`) {
				t.Fatalf("upload: %d %s", w.Code, w.Body)
			}
			if got := seen.Load(); got != tc.want {
				t.Errorf("the plugin saw language %v, want %q", got, tc.want)
			}
		})
	}
}
