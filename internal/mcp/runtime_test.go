package mcp

import (
	"testing"
)

func TestCancelInFlightCancelsLifetime(t *testing.T) {
	srv := NewServer(Config{IndexDir: t.TempDir()})
	t.Cleanup(srv.Close)
	ctx := srv.lifetime()
	srv.CancelInFlight()
	select {
	case <-ctx.Done():
	default:
		t.Fatal("CancelInFlight did not cancel the server lifetime context")
	}
}

func TestNewServerUploadEnvConfig(t *testing.T) {
	t.Setenv("GLEANN_MCP_MAX_UPLOAD_BYTES", "12345")
	t.Setenv("GLEANN_MCP_UPLOAD_INBOX", t.TempDir())
	srv := NewServer(Config{IndexDir: t.TempDir()})
	t.Cleanup(srv.Close)
	if srv.maxUploadBytes != 12345 {
		t.Errorf("maxUploadBytes = %d, want 12345", srv.maxUploadBytes)
	}
	if srv.uploadInboxDir == "" {
		t.Error("uploadInboxDir not read from environment")
	}
}
