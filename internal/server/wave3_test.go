package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/modelcatalog"
)

func TestBlocksHandlerAcceptsDayDuration(t *testing.T) {
	s := newUnifiedTestServer(t)
	body, _ := json.Marshal(map[string]any{
		"content":    "temporary 7-day note",
		"tier":       "long",
		"expires_in": "7d",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/blocks", bytes.NewReader(body))
	w := httptest.NewRecorder()
	s.handleAddBlock(w, req)
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("POST /api/blocks expires_in=7d status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ExpiresAt == nil {
		t.Fatal("expected expires_at set for 7d")
	}
	if delta := time.Until(*resp.ExpiresAt); delta < 6*24*time.Hour || delta > 8*24*time.Hour {
		t.Fatalf("unexpected expires_at delta: %v", delta)
	}
}

func TestHandleListLocalModelsIncludesAllAllowedExts(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", cfgDir)
	modelsDir := modelcatalog.Dir()
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := []string{"a.gguf", "b.eifm", "c.bin", "d.safetensors"}
	for _, f := range append(want, "ignored.txt") {
		if err := os.WriteFile(filepath.Join(modelsDir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := newUnifiedTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/models/local", nil)
	w := httptest.NewRecorder()
	s.handleListLocalModels(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Models []string `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Models) != len(want) {
		t.Fatalf("got models=%v, want %v", resp.Models, want)
	}
}
