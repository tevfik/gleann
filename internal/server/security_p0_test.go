package server

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestIsRestrictedIP_ExpandedRanges(t *testing.T) {
	restricted := []string{
		"0.1.2.3",
		"100.100.100.200",
		"100.64.0.1",
		"169.254.169.254",
		"127.0.0.1",
		net.IPv4(10, 0, 0, 1).String(),
		"64:ff9b::169.254.169.254",
		"64:ff9b:1::1",
		"2002:a9fe:a9fe::1",
		"::ffff:169.254.169.254",
		"::ffff:0:169.254.169.254",
	}
	for _, s := range restricted {
		ip := net.ParseIP(s)
		if !isRestrictedIP(ip) {
			t.Errorf("isRestrictedIP(%s) = false, want true", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"}
	for _, s := range allowed {
		ip := net.ParseIP(s)
		if isRestrictedIP(ip) {
			t.Errorf("isRestrictedIP(%s) = true, want false", s)
		}
	}
}

func TestRerankerRequest_RejectsQueryUserFragmentAndMetadata(t *testing.T) {
	cases := []string{
		"http://user:pass@localhost:8080",
		"http://localhost:8080?x=1",
		"http://localhost:8080#frag",
		"http://169.254.169.254/latest/meta-data",
		"http://0.1.2.3:8080",
	}
	for _, u := range cases {
		cfg := gleann.DefaultConfig()
		q := &rerankerRequest{BaseURL: u}
		if err := q.apply(&cfg, true); err == nil {
			t.Errorf("rerankerRequest.apply(%q) = nil, want error", u)
		}
	}
}

func TestMetrics_NoRecursiveRLockDeadlock(t *testing.T) {
	srv := NewServer(gleann.Config{IndexDir: t.TempDir()}, "", "test")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
				srv.handleMetrics(rec, req)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 40; j++ {
			srv.mu.Lock()
			_ = srv.searchers
			srv.mu.Unlock()
		}
	}()
	wg.Wait()
}

func TestTimeoutHandler_RecoversPanicAndRestrictsStreamBypass(t *testing.T) {
	panicHandler := timeoutMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	panicHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("panic status = %d, want 500", rec.Code)
	}

	if isStreamingRequest(httptest.NewRequest(http.MethodPost, "/api/indexes/x/build?stream=true", nil)) {
		t.Error("build route must not bypass timeout with ?stream=true")
	}
	if !isStreamingRequest(httptest.NewRequest(http.MethodPost, "/api/indexes/x/ask?stream=true", nil)) {
		t.Error("ask route with ?stream=true should be treated as streaming")
	}
}

func TestA2AGraphHandlers_EnforceACLAndNilPool(t *testing.T) {
	dir := t.TempDir()
	createMockIndexMeta(t, dir, "secret", false, nil)
	srv := NewServer(gleann.Config{IndexDir: dir}, "", "test")
	srv.graphPool = nil

	for name, fn := range map[string]func(a2a.SkillContext) (string, error){
		"communities": srv.a2aCommunitiesHandler,
		"repo-map":    srv.a2aRepoMapHandler,
		"risk":        srv.a2aRiskHandler,
	} {
		if _, err := fn(a2a.SkillContext{Metadata: map[string]interface{}{"index": "secret"}}); err == nil {
			t.Errorf("%s allowed private index", name)
		}
	}
	if _, _, err := srv.a2aAnalysis("missing"); err == nil {
		t.Error("a2aAnalysis succeeded with nil graphPool")
	}
}
