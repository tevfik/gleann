package retry_test

import (
	"errors"
	"testing"

	"github.com/tevfik/gleann/pkg/retry"
)

// The decision follows the status code, not digits or words that happen to
// be in the address or the body.
func TestIsRetryableFollowsTheStatus(t *testing.T) {
	for msg, want := range map[string]bool{
		`POST http://127.0.0.1:45003/v1/embeddings returned 401: unauthorized`:           false,
		`POST http://127.0.0.1:50010/api/chat returned 404: model not found`:             false,
		`POST http://h/v1/x returned 400: "timeout" must be an integer, got typeof null`: false,
		`POST http://h/v1/x returned 503: overloaded`:                                    true,
		`POST http://h/v1/x returned 504 (body unreadable: unexpected EOF)`:              true,
		`POST http://h/v1/x returned 429: slow down`:                                     true,
		`gemini returned 500`:                          true,
		`embedder returned 500 vectors for 512 texts`:  false,
		`gemini returned 429 embeddings for 500 texts`: false,
		`open /data/typeof.txt: permission denied`:     false,
		`read body: unexpected EOF`:                    true,
	} {
		if got := retry.IsRetryable(errors.New(msg)); got != want {
			t.Errorf("IsRetryable(%q) = %v, want %v", msg, got, want)
		}
	}
	if retry.IsAvailabilityFailure(errors.New("embedder returned 500 vectors for 512 texts")) {
		t.Error("a count is not a status")
	}
}
