package embedding

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/retry"
)

func newOpenAIComputer(url string) *Computer {
	return NewComputer(Options{Provider: ProviderOpenAI, Model: "m", BaseURL: url, APIKey: "k"})
}

// A query against a stopped embedding server must fail at once, not after the
// back-off of a build (about 3 s).
func TestComputeSingle_UnreachableServerFailsFast(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // connection refused from here on

	start := time.Now()
	_, err := newOpenAIComputer(url).ComputeSingle(context.Background(), "q")
	if err == nil {
		t.Fatal("ComputeSingle against a closed server succeeded")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("ComputeSingle took %v against a refused connection, want it far below the 3.4 s of the build back-off", d)
	}
}

// A server that answers 500 gets one quick retry, not the build back-off.
func TestComputeSingle_ServerErrorFailsFast(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	start := time.Now()
	_, err := newOpenAIComputer(srv.URL).ComputeSingle(context.Background(), "q")
	if err == nil {
		t.Fatal("ComputeSingle against a 500 server succeeded")
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("ComputeSingle took %v on a 500, want a fast failure", d)
	}
	if n := hits.Load(); n != 2 {
		t.Fatalf("server saw %d requests, want 2 (one quick retry)", n)
	}
}

// Builds keep their retries: a failing server is retried with the batch policy
// and the build still errors.
func TestCompute_BuildPathKeepsRetriesAndErrors(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "boom", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	pol := retry.DefaultPolicy()
	pol.Base, pol.MaxDelay = time.Millisecond, time.Millisecond // keep the attempts, not the waits
	_, err := newOpenAIComputer(srv.URL).compute(context.Background(), []string{"a"}, pol)
	if err == nil {
		t.Fatal("a build against a failing server did not error")
	}
	if n := hits.Load(); n != 3 {
		t.Fatalf("server saw %d requests, want 3 (the batch policy retries)", n)
	}

	// And a stopped server is an error for Compute too, with the real policy's
	// attempts (the refused connection is retried for a restarting provider).
	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	if _, err := newOpenAIComputer(url).compute(context.Background(), []string{"a"}, pol); err == nil {
		t.Fatal("a build against a stopped server did not error")
	}
}
