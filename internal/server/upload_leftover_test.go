package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

type powerCut struct{}

func (powerCut) Compute(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("the power went away")
}
func (powerCut) ComputeSingle(context.Context, string) ([]float32, error) {
	return nil, errors.New("the power went away")
}
func (powerCut) Dimensions() int   { return 0 }
func (powerCut) ModelName() string { return "test-model" }

// halfIndex leaves what a build of source leaves when gleann is killed before the vectors are there.
func halfIndex(t *testing.T, cfg gleann.Config, name, source string) {
	t.Helper()
	docs, kept := filepath.Join(t.TempDir(), source), filepath.Join(t.TempDir(), "kept")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "old.txt"), []byte("Old text."), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.IndexDir, name)
	_, err := indexing.Build(context.Background(), indexing.BuildOptions{
		Options: indexing.Options{Config: cfg, NoTracker: true, NoPlugins: true, MultimodalModel: "none", Embedder: powerCut{}},
		Name:    name, DocsDir: docs, NewIndexOnly: true,
		BeforeDiscard: func() {
			if err := os.CopyFS(kept, os.DirFS(dir)); err != nil {
				t.Error(err)
			}
		},
	})
	if err == nil {
		t.Fatal("the build did not fail")
	}
	if err := os.CopyFS(dir, os.DirFS(kept)); err != nil {
		t.Fatal(err)
	}
	meta, err := gleann.GetIndexMeta(cfg.IndexDir, name)
	if err != nil || !meta.VectorsUnfinished() {
		t.Fatalf("no half index: %+v, %v", meta, err)
	}
}

// gleann was killed while an upload was indexed: the half index was listed, and the same upload was refused with
// 409 for ever. A half index of somebody's own folder is still not replaced.
func TestUploadReplacesWhatAKilledUploadLeft(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	halfIndex(t, cfg, "up", "gleann_upload_123")
	if w := doUpload(t, h, "up", "note.txt", "The heron sings at dawn."); w.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/indexes/up/passages?limit=5", nil)); !strings.Contains(w.Body.String(), "heron sings") || strings.Contains(w.Body.String(), "Old text") {
		t.Errorf("passages: %s", w.Body)
	}
	if meta, err := gleann.GetIndexMeta(cfg.IndexDir, "up"); err != nil || meta.VectorsUnfinished() {
		t.Errorf("meta %+v, %v", meta, err)
	}

	halfIndex(t, cfg, "own", "my-documents")
	if w := doUpload(t, h, "own", "note.txt", "The heron sings at dawn."); w.Code != http.StatusConflict {
		t.Errorf("the index of a folder: %d %s", w.Code, w.Body)
	}
}
