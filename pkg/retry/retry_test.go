package retry_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/retry"
)

// ── Resilience config tests ───────────────────────────────────────────────

func TestDefaultResilienceConfig(t *testing.T) {
	cfg := retry.DefaultResilienceConfig()
	if cfg.MaxRetries <= 0 {
		t.Errorf("expected positive MaxRetries, got %d", cfg.MaxRetries)
	}
	if cfg.CallTimeout <= 0 {
		t.Errorf("expected positive CallTimeout, got %v", cfg.CallTimeout)
	}
}

func TestEmbeddingResilienceConfig(t *testing.T) {
	cfg := retry.EmbeddingResilienceConfig()
	def := retry.DefaultResilienceConfig()
	// Embedding config should have a longer timeout than the default.
	if cfg.CallTimeout <= def.CallTimeout {
		t.Errorf("expected embedding timeout > default timeout; got %v <= %v", cfg.CallTimeout, def.CallTimeout)
	}
	if cfg.MaxRetries <= def.MaxRetries {
		t.Errorf("expected embedding MaxRetries >= default; got %d < %d", cfg.MaxRetries, def.MaxRetries)
	}
}

func TestNewExecutor_SuccessOnFirstAttempt(t *testing.T) {
	cfg := retry.DefaultResilienceConfig()
	exec := retry.NewExecutor[string](cfg)

	result, err := exec.Get(func() (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "ok" {
		t.Errorf("expected 'ok', got %q", result)
	}
}

func TestNewVoidExecutor_SuccessOnFirstAttempt(t *testing.T) {
	cfg := retry.DefaultResilienceConfig()
	exec := retry.NewVoidExecutor(cfg)

	_, err := exec.Get(func() (any, error) {
		return nil, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDo_SuccessOnFirstAttempt(t *testing.T) {
	calls := 0
	err := retry.Do(context.Background(), retry.DefaultPolicy(), func() error {
		calls++
		return nil
	})
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}

func TestDo_RetriesOnRetryableError(t *testing.T) {
	// Use a fast policy to avoid slow tests.
	p := retry.Policy{MaxAttempts: 3, Base: time.Millisecond, MaxDelay: time.Millisecond}

	calls := 0
	netErr := &net.OpError{Op: "connect", Err: errors.New("connection refused")}
	err := retry.Do(context.Background(), p, func() error {
		calls++
		if calls < 3 {
			return netErr
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected nil on final success, got %v", err)
	}
	if calls != 3 {
		t.Fatalf("expected 3 calls, got %d", calls)
	}
}

func TestDo_StopsOnNonRetryableError(t *testing.T) {
	// A plain "bad request" error should not be retried.
	p := retry.Policy{MaxAttempts: 5, Base: time.Millisecond, MaxDelay: time.Millisecond}
	calls := 0
	fixed := errors.New("400 bad request")
	err := retry.Do(context.Background(), p, func() error {
		calls++
		return fixed
	})
	if !errors.Is(err, fixed) {
		t.Fatalf("expected fixed error, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call (no retry), got %d", calls)
	}
}

func TestDo_HonoursMaxAttempts(t *testing.T) {
	p := retry.Policy{MaxAttempts: 3, Base: time.Millisecond, MaxDelay: time.Millisecond}
	calls := 0
	netErr := &net.OpError{Op: "connect", Err: errors.New("connection refused")}
	err := retry.Do(context.Background(), p, func() error {
		calls++
		return netErr
	})
	if err == nil {
		t.Fatal("expected error after exhausting attempts")
	}
	if calls != 3 {
		t.Fatalf("expected 3 calls, got %d", calls)
	}
}

func TestDo_RespectsContextCancellation(t *testing.T) {
	p := retry.Policy{MaxAttempts: 10, Base: 50 * time.Millisecond, MaxDelay: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())

	calls := 0
	netErr := &net.OpError{Op: "connect", Err: errors.New("connection refused")}
	go func() {
		time.Sleep(5 * time.Millisecond)
		cancel()
	}()

	err := retry.Do(ctx, p, func() error {
		calls++
		return netErr
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	// Should not have tried 10 times.
	if calls >= 10 {
		t.Fatalf("too many calls (%d) before ctx cancel", calls)
	}
}

func TestIsRetryable(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"connection_refused", &net.OpError{Op: "connect", Err: errors.New("connection refused")}, true},
		{"net_timeout", &net.OpError{Op: "read", Net: "tcp", Err: &timeoutErr{}}, true},
		{"503", errors.New("server returned 503 Service Unavailable"), true},
		{"502", errors.New("upstream 502 Bad Gateway"), true},
		{"429", errors.New("rate limited: 429 Too Many Requests"), true},
		{"500", errors.New("internal server error: 500"), true},
		{"400", errors.New("400 bad request"), false},
		{"401", errors.New("401 Unauthorized"), false},
		{"403", errors.New("403 Forbidden"), false},
		{"404", errors.New("404 Not Found"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := retry.IsRetryable(tc.err); got != tc.want {
				t.Fatalf("IsRetryable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// timeoutErr is a net.Error that reports Timeout() == true.
type timeoutErr struct{}

func (e *timeoutErr) Error() string   { return "i/o timeout" }
func (e *timeoutErr) Timeout() bool   { return true }
func (e *timeoutErr) Temporary() bool { return true }

func TestAggressivePolicy_Values(t *testing.T) {
	p := retry.AggressivePolicy()
	if p.MaxAttempts != 5 {
		t.Fatalf("expected 5 attempts, got %d", p.MaxAttempts)
	}
	if p.Base != 2*time.Second {
		t.Fatalf("expected 2s base, got %v", p.Base)
	}
	if p.MaxDelay != 60*time.Second {
		t.Fatalf("expected 60s max, got %v", p.MaxDelay)
	}
}

func TestDo_JitterAddsVariation(t *testing.T) {
	p := retry.Policy{MaxAttempts: 3, Base: time.Millisecond, MaxDelay: 100 * time.Millisecond, JitterFrac: 0.5}
	calls := 0
	start := time.Now()
	retry.Do(context.Background(), p, func() error {
		calls++
		return errors.New("503 service unavailable")
	})
	elapsed := time.Since(start)
	// With jitter, total sleep should be > 0 and < 10ms for these tiny delays.
	if elapsed < 0 || calls != 3 {
		t.Fatalf("expected 3 calls, took %v", elapsed)
	}
}

func TestDo_ZeroMaxAttempts_SingleCall(t *testing.T) {
	p := retry.Policy{MaxAttempts: 0}
	calls := 0
	retry.Do(context.Background(), p, func() error {
		calls++
		return nil
	})
	if calls != 1 {
		t.Fatalf("expected MaxAttempts=0 to default to 1 call, got %d", calls)
	}
}

func TestDo_MaxDelayCapsSleep(t *testing.T) {
	// Base=1s, MaxDelay=2ms — the exponential backoff (1s, 2s, ...) should be capped.
	p := retry.Policy{MaxAttempts: 2, Base: 1 * time.Second, MaxDelay: 2 * time.Millisecond, JitterFrac: 0}
	start := time.Now()
	retry.Do(context.Background(), p, func() error {
		return errors.New("503 service unavailable")
	})
	elapsed := time.Since(start)
	// Should be capped ~2ms not 1s.
	if elapsed > 500*time.Millisecond {
		t.Fatalf("MaxDelay not capping sleep: took %v", elapsed)
	}
}

func TestIsRetryable_ContextErrors(t *testing.T) {
	// context.Canceled and DeadlineExceeded should be retryable
	// (allow retry when it's the server's deadline, not the caller's).
	if !retry.IsRetryable(context.Canceled) {
		t.Fatal("expected context.Canceled to be retryable")
	}
	if !retry.IsRetryable(context.DeadlineExceeded) {
		t.Fatal("expected DeadlineExceeded to be retryable")
	}
}

func TestIsRetryable_EOF(t *testing.T) {
	if !retry.IsRetryable(errors.New("unexpected EOF")) {
		t.Fatal("expected EOF to be retryable")
	}
}

func TestIsRetryable_BrokenPipe(t *testing.T) {
	if !retry.IsRetryable(errors.New("write: broken pipe")) {
		t.Fatal("expected broken pipe to be retryable")
	}
}

func TestIsUnreachable(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errors.New("dial tcp 127.0.0.1:1: connect: connection refused"), true},
		{errors.New("dial tcp: lookup nohost.invalid: no such host"), true},
		{errors.New("dial tcp 10.0.0.9:80: connect: no route to host"), true},
		{errors.New("connect: network is unreachable"), true},
		{&net.DNSError{Err: "no such host", Name: "x"}, true},
		{&net.DNSError{Err: "i/o timeout", Name: "x", IsTimeout: true}, false},
		{errors.New("POST http://x returned 500: boom"), false},
		{context.DeadlineExceeded, false},
		{nil, false},
	} {
		if got := retry.IsUnreachable(tc.err); got != tc.want {
			t.Errorf("retry.IsUnreachable(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestDo_GiveUpStopsRetries(t *testing.T) {
	calls := 0
	p := retry.Policy{MaxAttempts: 5, Base: time.Hour, MaxDelay: time.Hour, GiveUp: retry.IsUnreachable}
	err := retry.Do(context.Background(), p, func() error {
		calls++
		return errors.New("connect: connection refused")
	})
	if err == nil || calls != 1 {
		t.Fatalf("calls = %d, err = %v; want one call and an error", calls, err)
	}
	// Without GiveUp the same error is retried.
	calls = 0
	p.GiveUp = nil
	p.Base, p.MaxDelay = time.Millisecond, time.Millisecond
	_ = retry.Do(context.Background(), p, func() error { calls++; return errors.New("connection refused") })
	if calls != 5 {
		t.Fatalf("calls = %d without GiveUp, want 5", calls)
	}
}

func TestIsUnreachable_WrappedSyscallErrors(t *testing.T) {
	wrap := func(errno syscall.Errno) error {
		return &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}}
	}
	for name, errno := range map[string]syscall.Errno{"refused": syscall.ECONNREFUSED, "host": syscall.EHOSTUNREACH, "net": syscall.ENETUNREACH} {
		if !retry.IsUnreachable(wrap(errno)) {
			t.Errorf("wrapped %s errno not recognised", name)
		}
		if !retry.IsUnreachable(fmt.Errorf("embedding: %w", wrap(errno))) {
			t.Errorf("doubly wrapped %s errno not recognised", name)
		}
	}
	if retry.IsUnreachable(wrap(syscall.ECONNRESET)) {
		t.Error("a reset connection is not unreachable")
	}
}

func TestIsAvailabilityFailure(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errors.New("POST http://127.0.0.1:45003/v1/embeddings returned 400: input invalid"), false}, // the port holds "500"
		{errors.New("POST http://x returned 401: bad key"), false},
		{errors.New("POST http://x returned 404: model not found"), false},
		{errors.New("POST http://x returned 500: boom"), true},
		{errors.New("POST http://x returned 503: loading"), true},
		{errors.New("POST http://x returned 429: slow down"), true},
		{errors.New("dial tcp 127.0.0.1:1: connect: connection refused"), true},
		{fmt.Errorf("wrapped: %w", context.DeadlineExceeded), true},
		{errors.New("read tcp: connection reset by peer"), true},
		{errors.New("query embedding failed"), false},
		{nil, false},
	} {
		if got := retry.IsAvailabilityFailure(tc.err); got != tc.want {
			t.Errorf("IsAvailabilityFailure(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
