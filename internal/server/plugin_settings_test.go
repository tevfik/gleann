package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// settingsPlugin is a stand-in plugin implementing GET/PUT /settings.
func settingsPlugin(t *testing.T, withSettings bool) (url string, got *string) {
	t.Helper()
	var last string
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"status":"ok"}`) })
	if withSettings {
		mux.HandleFunc("/settings", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				b, _ := io.ReadAll(r.Body)
				last = r.Header.Get("Content-Type") + "|" + string(b)
				if strings.Contains(string(b), "bad") {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					fmt.Fprint(w, `{"error":"invalid","errors":{"x":"nope"}}`)
					return
				}
				fmt.Fprint(w, `{"saved":["language"],"restart_required":true}`)
				return
			}
			fmt.Fprint(w, `{"schema_version":1,"fields":[{"key":"language","type":"text","value":"tr"}]}`)
		})
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts.URL, &last
}

func pluginAPI(t *testing.T, plugins map[string]string) *httptest.Server {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	var entries []string
	for name, url := range plugins {
		entries = append(entries, fmt.Sprintf(`{"name":%q,"url":%q}`, name, url))
	}
	os.MkdirAll(filepath.Join(home, ".gleann"), 0o755)
	os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), []byte(`{"plugins":[`+strings.Join(entries, ",")+`]}`), 0o644)

	s := &Server{}
	t.Cleanup(s.closePluginManager)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/plugins/{name}/settings", s.handlePluginSettings)
	mux.HandleFunc("PUT /api/plugins/{name}/settings", s.handlePluginSettings)
	mux.HandleFunc("GET /api/plugins/{name}/models", s.handlePluginModels)
	mux.HandleFunc("POST /api/plugins/{name}/models", s.handlePluginModels)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestPluginSettingsProxyGetAndPut(t *testing.T) {
	url, got := settingsPlugin(t, true)
	api := pluginAPI(t, map[string]string{"gleann-plugin-sound": url})

	resp, err := http.Get(api.URL + "/api/plugins/gleann-plugin-sound/settings")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET: %v %v", resp, err)
	}
	var form struct{ Fields []struct{ Key string } }
	json.NewDecoder(resp.Body).Decode(&form)
	if len(form.Fields) != 1 || form.Fields[0].Key != "language" {
		t.Errorf("form = %+v", form)
	}

	req, _ := http.NewRequest(http.MethodPut, api.URL+"/api/plugins/gleann-plugin-sound/settings", strings.NewReader(`{"values":{"language":"en"}}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("PUT: %v %v", resp, err)
	}
	if *got != `application/json|{"values":{"language":"en"}}` {
		t.Errorf("plugin received %q", *got)
	}
}

func TestPluginSettingsProxyPassesValidationErrorsThrough(t *testing.T) {
	url, _ := settingsPlugin(t, true)
	api := pluginAPI(t, map[string]string{"p": url})
	req, _ := http.NewRequest(http.MethodPut, api.URL+"/api/plugins/p/settings", strings.NewReader(`{"values":{"x":"bad"}}`))
	resp, _ := http.DefaultClient.Do(req)
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(b), `"x":"nope"`) {
		t.Errorf("status %d body %s", resp.StatusCode, b)
	}
}

func TestPluginSettingsProxyErrors(t *testing.T) {
	url, _ := settingsPlugin(t, false) // healthy plugin without /settings
	api := pluginAPI(t, map[string]string{"plain": url, "down": "http://127.0.0.1:1"})
	for path, want := range map[string]int{
		"/api/plugins/plain/settings":   http.StatusNotImplemented,
		"/api/plugins/missing/settings": http.StatusNotFound,
		"/api/plugins/down/settings":    http.StatusBadGateway,
		"/api/plugins/..%2Fx/settings":  http.StatusBadRequest,
	} {
		resp, err := http.Get(api.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want && !(strings.Contains(path, "..") && resp.StatusCode == http.StatusNotFound) {
			t.Errorf("%s = %d, want %d", path, resp.StatusCode, want)
		}
	}
}

func TestPluginModelsProxy(t *testing.T) {
	var posted string
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"status":"ok"}`) })
	mux.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			posted = r.Header.Get("Content-Type") + "|" + string(b)
			if strings.Contains(string(b), "nope") {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":"unknown model nope"}`)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":"small","state":"downloading"}`)
			return
		}
		fmt.Fprint(w, `{"models":[{"id":"small","name":"Small","state":"available"}]}`)
	})
	withModels := httptest.NewServer(mux)
	t.Cleanup(withModels.Close)
	without, _ := settingsPlugin(t, true)
	api := pluginAPI(t, map[string]string{"gleann-plugin-sound": withModels.URL, "gleann-plugin-docs": without})

	resp, err := http.Get(api.URL + "/api/plugins/gleann-plugin-sound/models")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET models: %v %v", resp, err)
	}
	resp, _ = http.Post(api.URL+"/api/plugins/gleann-plugin-sound/models", "application/json", strings.NewReader(`{"id":"small"}`))
	if resp.StatusCode != http.StatusAccepted || posted != `application/json|{"id":"small"}` {
		t.Errorf("POST models: %d %q", resp.StatusCode, posted)
	}
	// The plugin's own 404 (unknown model) passes through on POST.
	resp, _ = http.Post(api.URL+"/api/plugins/gleann-plugin-sound/models", "application/json", strings.NewReader(`{"id":"nope"}`))
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown model: %d", resp.StatusCode)
	}
	// A plugin without a catalog answers 501 with a clear message.
	resp, _ = http.Get(api.URL + "/api/plugins/gleann-plugin-docs/models")
	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("plugin without models: %d", resp.StatusCode)
	}
}

// A plugin whose start failed is started again when the settings screen asks:
// the start-failure memory (a minute, for bulk reads) must not make the screen
// answer 502 until it runs out.
func TestPluginSettingsIgnoresTheStartFailureMemory(t *testing.T) {
	skipWithoutUnix(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	counter := filepath.Join(home, "starts")
	url := freeURL(t)
	t.Setenv("GLEANN_FAKE_PLUGIN_ADDR", strings.TrimPrefix(url, "http://"))
	t.Setenv("GLEANN_FAKE_PLUGIN_COUNTER", counter)
	t.Setenv(gleann.PluginStartTimeoutEnv, "700ms")
	// The first start never becomes healthy, the second does.
	registerUploadPlugin(t, url, []string{os.Args[0], "-test.run=^TestFakeUploadPluginProcess$"})

	s := &Server{pluginRetryMinAge: 50 * time.Millisecond}
	t.Cleanup(s.closePluginManager)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/plugins/{name}/settings", s.handlePluginSettings)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	get := func() int {
		resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/settings")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := get(); code != http.StatusBadGateway {
		t.Fatalf("first request (plugin never healthy): %d, want 502", code)
	}
	// A moment later (the failure is older than the retry interval): the
	// plugin starts this time and the fake has no /settings, which the proxy
	// reports as 501, not 502.
	time.Sleep(100 * time.Millisecond)
	if code := get(); code != http.StatusNotImplemented {
		t.Fatalf("second request: %d, want 501 (the plugin started and has no settings)", code)
	}
	if data, _ := os.ReadFile(counter); len(data) != 2 {
		t.Fatalf("plugin started %d times, want 2", len(data))
	}
}

// The model catalog polls every second while a download runs. A plugin that
// crashes at start must not be spawned once per poll: the failure is forgotten
// only when it is a few seconds old.
func TestPluginSettingsPollingDoesNotRespawnABrokenPlugin(t *testing.T) {
	skipWithoutUnix(t, "sh")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	counter := filepath.Join(home, "starts")
	t.Setenv(gleann.PluginStartTimeoutEnv, "5s")
	// Nothing ever listens on port 1. A port that was only free a moment ago can
	// be taken by a server of another test process, which would then answer.
	registerUploadPlugin(t, "http://127.0.0.1:1", []string{"sh", "-c", "printf x >> " + counter + "; exit 1"})

	s := &Server{} // the default retry interval (5s)
	t.Cleanup(s.closePluginManager)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/plugins/{name}/models", s.handlePluginModels)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	var body string
	for i := 0; i < 20; i++ {
		resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/models")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("poll %d: %d %s", i, resp.StatusCode, b)
		}
		body = string(b)
		time.Sleep(50 * time.Millisecond)
	}
	d, _ := os.ReadFile(counter)
	if len(d) > 2 {
		t.Fatalf("a broken plugin was spawned %d times by 20 polls", len(d))
	}
	if strings.Contains(body, home) || strings.Contains(body, ".log") {
		t.Fatalf("502 body names a local path: %s", body)
	}
}

// Polls that give up while queued behind a start that hangs do not each spawn
// a process.
func TestPluginSettingsCancelledPollsDoNotSpawn(t *testing.T) {
	skipWithoutUnix(t, "sh", "sleep")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	counter := filepath.Join(home, "starts")
	t.Setenv(gleann.PluginStartTimeoutEnv, "2s")
	registerUploadPlugin(t, freeURL(t), []string{"sh", "-c", "printf x >> " + counter + "; exec sleep 30"})

	s := &Server{pluginRetryMinAge: time.Nanosecond}
	t.Cleanup(s.closePluginManager)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/plugins/{name}/models", s.handlePluginModels)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	var wg sync.WaitGroup
	// The first request waits for the whole start timeout; the others give up
	// after 300ms while they queue behind it.
	wg.Add(1)
	go func() {
		defer wg.Done()
		if resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/models"); err == nil {
			resp.Body.Close()
		}
	}()
	for {
		if d, _ := os.ReadFile(counter); len(d) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// One poll that stays: it joins the start in flight and gets its result.
	live := make(chan int, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/models")
		if err != nil {
			live <- -1
			return
		}
		resp.Body.Close()
		live <- resp.StatusCode
	}()
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/plugins/gleann-plugin-docs/models", nil)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}()
	}
	wg.Wait()
	time.Sleep(500 * time.Millisecond) // let queued handlers drain
	if code := <-live; code != http.StatusBadGateway {
		t.Fatalf("the live poll got %d, want the 502 of the failed start", code)
	}
	if d, _ := os.ReadFile(counter); len(d) != 1 {
		t.Fatalf("%d spawns, want 1: polls join the start in flight and those that gave up start nothing", len(d))
	}
}

// TestFakeSlowPluginProcess is not a test: a plugin that needs 2 seconds to
// start.
func TestFakeSlowPluginProcess(t *testing.T) {
	addr := os.Getenv("GLEANN_FAKE_SLOW_ADDR")
	if addr == "" {
		t.Skip("helper process")
	}
	f, _ := os.OpenFile(os.Getenv("GLEANN_FAKE_SLOW_COUNTER"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString("x")
	f.Close()
	time.Sleep(2 * time.Second)
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/settings", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"fields":[]}`)) })
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		os.Exit(3)
	}
	_ = http.Serve(ln, mux)
}

func shortDeadlineServer(t *testing.T, s *Server, d time.Duration) *httptest.Server {
	t.Helper()
	old := globalTimeouts.dflt
	globalTimeouts.dflt = d
	t.Cleanup(func() { globalTimeouts.dflt = old })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/plugins/{name}/settings", s.handlePluginSettings)
	mux.HandleFunc("GET /api/plugins/{name}/models", s.handlePluginModels)
	ts := httptest.NewServer(timeoutMiddlewareFor(nil)(mux))
	t.Cleanup(ts.Close)
	return ts
}

// The route's deadline (60s by default) is shorter than a slow plugin's start
// (minutes on a slow device). The start must not belong to the request: it is
// not killed when the request ends, so a later request finds the plugin up.
func TestPluginSettingsSlowStartOutlivesTheRequest(t *testing.T) {
	skipWithoutUnix(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	counter := filepath.Join(home, "starts")
	url := freeURL(t)
	t.Setenv("GLEANN_FAKE_SLOW_ADDR", strings.TrimPrefix(url, "http://"))
	t.Setenv("GLEANN_FAKE_SLOW_COUNTER", counter)
	t.Setenv(gleann.PluginStartTimeoutEnv, "5s")
	registerUploadPlugin(t, url, []string{os.Args[0], "-test.run=^TestFakeSlowPluginProcess$"})
	s := &Server{}
	t.Cleanup(s.closePluginManager)
	ts := shortDeadlineServer(t, s, time.Second) // the plugin needs 2s

	// Poll until the plugin answers (the start takes 2s; the deadline is 1s),
	// bounded by a generous 30s on the test's own clock.
	var codes []int
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		code := 0
		if resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/settings"); err == nil {
			code = resp.StatusCode
			resp.Body.Close()
		}
		codes = append(codes, code)
		if code == http.StatusOK {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if codes[0] != http.StatusGatewayTimeout {
		t.Fatalf("first request: %d, want the route's 504 (codes %v)", codes[0], codes)
	}
	if last := codes[len(codes)-1]; last != http.StatusOK {
		t.Fatalf("the plugin never came up from the settings screen (codes %v)", codes)
	}
	for _, c := range codes[:len(codes)-1] {
		if c != http.StatusGatewayTimeout {
			t.Fatalf("a request before the plugin was up answered %d, want 504 (codes %v)", c, codes)
		}
	}
	// And it stays up: one more request, still one spawn.
	if resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/settings"); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("a later request: %v %v", resp, err)
	}
	if d, _ := os.ReadFile(counter); len(d) != 1 {
		t.Fatalf("%d spawns, want 1 (codes %v)", len(d), codes)
	}
}

// A plugin that hangs at start, polled by clients that give up after a second:
// the start is shared and recorded when it times out, so the polls do not
// start one process each.
func TestPluginSettingsHangingStartIsStartedOnce(t *testing.T) {
	skipWithoutUnix(t, "sh", "sleep")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	counter := filepath.Join(home, "starts")
	t.Setenv(gleann.PluginStartTimeoutEnv, "2s")
	registerUploadPlugin(t, freeURL(t), []string{"sh", "-c", "printf x >> " + counter + "; exec sleep 30"})
	s := &Server{} // default 5s retry age
	t.Cleanup(s.closePluginManager)
	ts := shortDeadlineServer(t, s, time.Second)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/models"); err == nil {
				resp.Body.Close()
			}
		}()
		time.Sleep(200 * time.Millisecond)
	}
	wg.Wait()
	time.Sleep(3 * time.Second) // let the start run out
	if d, _ := os.ReadFile(counter); len(d) > 2 {
		t.Fatalf("%d spawns for 10 polls, want at most 2", len(d))
	}
}

// The registry and manager errors of the proxy do not reach the client with
// their file names.
func TestPluginSettingsRegistryErrorBodyHasNoPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/plugins/{name}/settings", s.handlePluginSettings)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	resp, err := http.Get(ts.URL + "/api/plugins/gleann-plugin-docs/settings")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || strings.Contains(string(b), home) || strings.Contains(string(b), "plugins.json") || !strings.Contains(string(b), "error id") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

// A request that is already gone does not begin a start.
func TestEnsurePluginStartedSkipsAGoneRequest(t *testing.T) {
	skipWithoutUnix(t, "sh", "sleep")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	counter := filepath.Join(home, "starts")
	t.Setenv(gleann.PluginStartTimeoutEnv, "1s")
	p := &gleann.Plugin{Name: "gleann-plugin-docs", URL: freeURL(t),
		Command: []string{"sh", "-c", "printf x >> " + counter + "; exec sleep 30"}}
	s := &Server{}
	t.Cleanup(s.closePluginManager)
	mgr, err := s.pluginManager()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.ensurePluginStarted(ctx, mgr, p, time.Second); err == nil {
		t.Fatal("a gone request got a plugin")
	}
	time.Sleep(300 * time.Millisecond)
	if d, _ := os.ReadFile(counter); len(d) != 0 {
		t.Fatalf("a gone request started the plugin")
	}
}

// A request that ends while the plugin is still starting is answered 504, the
// same as the deadline middleware answers at that moment, never 502 (the two
// writes raced, and a 502 won on a slow machine).
func TestPluginSettingsEndedRequestAnswers504(t *testing.T) {
	skipWithoutUnix(t, "sh", "sleep")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(gleann.PluginStartTimeoutEnv, "3s")
	registerUploadPlugin(t, freeURL(t), []string{"sh", "-c", "exec sleep 30"})
	s := &Server{}
	t.Cleanup(s.closePluginManager)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/plugins/gleann-plugin-docs/settings", nil).WithContext(ctx)
	req.SetPathValue("name", "gleann-plugin-docs")
	w := httptest.NewRecorder()
	s.handlePluginSettings(w, req)
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("%d %s, want 504", w.Code, w.Body)
	}
}
