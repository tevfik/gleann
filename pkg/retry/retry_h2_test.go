package retry_test

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/tevfik/gleann/pkg/retry"
)

func TestDo_ContextAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := retry.Do(ctx, retry.Policy{MaxAttempts: 3}, func() error {
		called = true
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if called {
		t.Fatal("fn must not run with a cancelled context")
	}
}

func TestIsRetryable_URLErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"url_reset", &url.Error{Op: "Post", URL: "http://x", Err: errors.New("read: connection reset by peer")}, true},
		{"url_eof", &url.Error{Op: "Post", URL: "http://x", Err: errors.New("unexpected EOF")}, true},
		{"url_other", &url.Error{Op: "Post", URL: "http://x", Err: errors.New("unsupported protocol scheme")}, false},
		{"unknown", errors.New("disk full"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := retry.IsRetryable(tc.err); got != tc.want {
				t.Fatalf("IsRetryable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
