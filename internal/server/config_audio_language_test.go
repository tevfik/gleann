package server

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

// POST /api/config refuses an invalid audio_language, changing nothing, and
// stores a valid one in its normalised form.
func TestConfigPostAudioLanguage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	_ = os.MkdirAll(filepath.Join(home, ".gleann"), 0o700)
	cfg := gleann.DefaultConfig()
	s := &Server{config: cfg, searchers: make(map[string]*gleann.LeannSearcher)}

	post := func(lang string) *httptest.ResponseRecorder {
		body := cfg
		body.AudioLanguage = lang
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		s.handleUpdateConfig(w, httptest.NewRequest("POST", "/api/config", strings.NewReader(string(raw))))
		return w
	}
	for _, bad := range []string{"tr;rm", "pt-br", "english", "tr,", "x"} {
		if w := post(bad); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "audio_language") {
			t.Errorf("%q: %d %s, want 400 naming audio_language", bad, w.Code, w.Body)
		}
		if got := s.cfg().AudioLanguage; got != "" {
			t.Fatalf("a refused save changed the running config to %q", got)
		}
	}
	if w := post(" TR , en,tr "); w.Code != http.StatusOK {
		t.Fatalf("valid list: %d %s", w.Code, w.Body)
	}
	if got := s.cfg().AudioLanguage; got != "tr,en" {
		t.Errorf("running config: %q, want the normalised tr,en", got)
	}
	data, _ := os.ReadFile(filepath.Join(home, ".gleann", "config.json"))
	var disk map[string]any
	_ = json.Unmarshal(data, &disk)
	if disk["audio_language"] != "tr,en" {
		t.Errorf("config.json: %s", data)
	}
}
