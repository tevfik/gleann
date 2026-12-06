package indexing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// languagePlugin is a fake audio transcription plugin that records the
// "language" form field of every /convert request, by file name. A request
// without the field is recorded as "<none>".
type languagePlugin struct {
	mu   sync.Mutex
	seen map[string]string
}

func startLanguagePlugin(t *testing.T) *languagePlugin {
	t.Helper()
	lp := &languagePlugin{seen: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
		case "/convert":
			_, hdr, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			lang := "<none>"
			if vals, ok := r.MultipartForm.Value["language"]; ok && len(vals) > 0 {
				lang = vals[0]
			}
			lp.mu.Lock()
			lp.seen[hdr.Filename] = lang
			lp.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"markdown": "Transcript of " + hdr.Filename + ": the heron sings at dawn."})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GLEANN_AUDIO_PLUGIN_URL", srv.URL)
	t.Setenv("GLEANN_AUDIO_PLUGIN_TOKEN", "")
	t.Setenv("GLEANN_MULTIMODAL_MODEL", "")
	t.Setenv("GLEANN_MULTIMODAL_CACHE_DIR", t.TempDir())
	return lp
}

func (lp *languagePlugin) language(t *testing.T, file string) string {
	t.Helper()
	lp.mu.Lock()
	defer lp.mu.Unlock()
	v, ok := lp.seen[file]
	if !ok {
		t.Fatalf("the plugin never received %s (saw %v)", file, lp.seen)
	}
	return v
}

// The audio language reaches the transcription plugin on a build, a full
// sync and a sync of named files (what the watcher and an upload run), and is
// absent when it is not set.
func TestAudioLanguageReachesPluginOnBuildSyncAndWatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  string
		env  string
		want string
	}{
		{"config key", "tr", "", "tr"},
		{"normalised", " TR ", "", "tr"},
		{"environment wins", "tr", "de", "de"},
		{"candidate list", " TR, en,tr ", "", "tr,en"},
		{"environment list wins", "tr", "en,tr", "en,tr"},
		{"unset", "", "", "<none>"},
		{"auto means unset", "auto", "", "<none>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lp := startLanguagePlugin(t)
			t.Setenv(gleann.AudioLanguageEnv, tc.env)
			_, _, opts := flakyEnv(t)
			opts.Config.AudioLanguage = tc.cfg
			opts.NoPlugins = false
			opts.MultimodalModel = ""

			docs := fixture(t)
			writeFile(t, filepath.Join(docs, "build.mp3"), "ID3 fake audio one")
			if _, err := Build(context.Background(), BuildOptions{Options: opts, Name: "al", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			if got := lp.language(t, "build.mp3"); got != tc.want {
				t.Errorf("build: language %q, want %q", got, tc.want)
			}

			writeFile(t, filepath.Join(docs, "sync.mp3"), "ID3 fake audio two")
			if _, err := Sync(context.Background(), SyncOptions{Options: opts, Name: "al", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			if got := lp.language(t, "sync.mp3"); got != tc.want {
				t.Errorf("sync: language %q, want %q", got, tc.want)
			}

			watched := filepath.Join(docs, "watch.mp3")
			writeFile(t, watched, "ID3 fake audio three")
			if _, err := SyncChanged(context.Background(), SyncOptions{Options: opts, Name: "al", DocsDir: docs}, []string{watched}); err != nil {
				t.Fatal(err)
			}
			if got := lp.language(t, "watch.mp3"); got != tc.want {
				t.Errorf("watch: language %q, want %q", got, tc.want)
			}
		})
	}
}
