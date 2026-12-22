package autosetup

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPullModel_SurfacesMidStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"status":"pulling manifest"}` + "\n"))
		_, _ = w.Write([]byte(`{"error":"pull model manifest: file does not exist"}` + "\n"))
	}))
	defer srv.Close()

	err := PullModel(srv.URL, "nonexistent:latest", func(string, int64, int64) {})
	if err == nil || !strings.Contains(err.Error(), "file does not exist") {
		t.Fatalf("expected mid-stream error, got %v", err)
	}
}
