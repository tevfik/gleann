package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTPWriteTimeoutFollowsBuildLimit(t *testing.T) {
	cases := []struct {
		build time.Duration
		want  time.Duration
	}{
		{10 * time.Minute, 30 * time.Minute}, // default build limit: the 30 min floor
		{25 * time.Minute, 30 * time.Minute}, // exactly the floor
		{26 * time.Minute, 31 * time.Minute}, // build limit + 5 min
		{2 * time.Hour, 2*time.Hour + 5*time.Minute},
	}
	for _, c := range cases {
		tc := timeoutConfig{build: c.build}
		if got := tc.httpWriteTimeout(0); got != c.want {
			t.Errorf("build=%v: write timeout %v, want %v", c.build, got, c.want)
		}
	}
}

// An upload may wait for its document plugin to start (three times) on top of the
// build limit; neither the request deadline nor the write timeout may cut it.
func TestHTTPWriteTimeoutCoversUploadStartBudget(t *testing.T) {
	tc := timeoutConfig{build: 10 * time.Minute}
	budget := uploadStartBudget(4 * time.Minute)
	if budget != 12*time.Minute {
		t.Fatalf("budget for a 4m start timeout = %v, want 12m", budget)
	}
	if got := tc.httpWriteTimeout(budget); got < tc.build+budget {
		t.Fatalf("write timeout %v is shorter than build %v + start budget %v", got, tc.build, budget)
	}
	// A very large start timeout is capped so the deadline stays finite.
	if got := uploadStartBudget(100 * time.Hour); got != 90*time.Minute {
		t.Fatalf("capped budget = %v, want 90m", got)
	}
	big := timeoutConfig{build: 25 * time.Minute}
	if got := big.httpWriteTimeout(budget); got != 25*time.Minute+budget+5*time.Minute {
		t.Fatalf("write timeout = %v", got)
	}
}

func TestUploadDeadlineGrowsByStartBudget(t *testing.T) {
	t.Setenv("GLEANN_PLUGIN_START_TIMEOUT", "4m")
	s := &Server{}
	if got := s.uploadExtraTime("/api/indexes/x/upload"); got != 12*time.Minute {
		t.Fatalf("upload extra = %v, want 12m", got)
	}
	if got := s.uploadExtraTime("/api/indexes/x/search"); got != 0 {
		t.Fatalf("search extra = %v, want 0", got)
	}
	// The deadline middleware applies it to the upload path only.
	var deadline time.Duration
	h := timeoutMiddlewareFor(s.uploadExtraTime)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, _ := r.Context().Deadline()
		deadline = time.Until(d)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/indexes/x/upload", nil))
	want := globalTimeouts.build + 12*time.Minute
	if deadline > want || deadline < want-time.Minute {
		t.Fatalf("upload deadline %v, want about %v", deadline, want)
	}
}

// The upload's write window keeps the listener's 30 minute floor, also with the
// default start timeout, and follows a live change of the setting.
func TestUploadWriteWindowKeepsTheFloor(t *testing.T) {
	t.Setenv("GLEANN_PLUGIN_START_TIMEOUT", "")
	s := &Server{}
	const up = "/api/indexes/x/upload"
	if got := s.uploadWriteWindow(up); got < 30*time.Minute {
		t.Fatalf("write window with the default start timeout = %v, want at least 30m", got)
	}
	t.Setenv("GLEANN_PLUGIN_START_TIMEOUT", "30m")
	if got, min := s.uploadWriteWindow(up), globalTimeouts.build+90*time.Minute+5*time.Minute; got < min {
		t.Fatalf("write window with a 30m start timeout = %v, want at least %v (3 waits)", got, min)
	}
	t.Setenv("GLEANN_PLUGIN_START_TIMEOUT", "30s")
	if got := s.uploadWriteWindow("/api/indexes/x/search"); got < 30*time.Minute {
		t.Fatalf("write window of another path = %v", got)
	}
}
