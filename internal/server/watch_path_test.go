package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// resolvedTempDir is a temp dir without symlinks in its own path (macOS).
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return d
}

func watchedDir(t *testing.T, s *Server, indexDir, name string) (watched, recorded string) {
	t.Helper()
	m, err := gleann.GetIndexMeta(indexDir, name)
	must(t, err)
	if ai := s.getAutoIndexer(); ai != nil {
		watched = ai.WatchedDir(name)
	}
	return watched, m.SourceDir
}

// The directory that is watched and recorded is the one the allowed_roots
// check approved: a relative path would mean another directory after a restart
// elsewhere, and a symlink could be pointed out of the roots later.
func TestWatch_StoresTheCheckedDirectory(t *testing.T) {
	root := resolvedTempDir(t)
	real := filepath.Join(root, "real")
	must(t, os.Mkdir(real, 0o755))
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	t.Chdir(root)
	for name, dir := range map[string]string{"relative": "real", "symlink": link} {
		t.Run(name, func(t *testing.T) {
			s, h, indexDir := newWatchServer(t)
			t.Setenv("GLEANN_ALLOWED_ROOTS", root)
			writeMeta(t, indexDir, gleann.IndexMeta{Name: "docs"}, 0)
			if w := postJSON(h, "/api/indexes/docs/watch", `{"enable":true,"dir":`+jsonStr(dir)+`}`); w.Code != http.StatusOK {
				t.Fatalf("enable: %d %s", w.Code, w.Body.String())
			}
			if watched, recorded := watchedDir(t, s, indexDir, "docs"); watched != real || recorded != real {
				t.Errorf("watched %q, recorded %q, want %q", watched, recorded, real)
			}
		})
	}
}

// Older versions recorded a relative path. It keeps working where it still
// resolves inside allowed_roots, and is not followed out of them.
func TestWatch_RecordedRelativeDirectory(t *testing.T) {
	root := resolvedTempDir(t)
	real := filepath.Join(root, "real")
	must(t, os.Mkdir(real, 0o755))
	t.Chdir(root)

	t.Run("inside the roots", func(t *testing.T) {
		s, h, indexDir := newWatchServer(t)
		t.Setenv("GLEANN_ALLOWED_ROOTS", root)
		writeMeta(t, indexDir, gleann.IndexMeta{Name: "docs", SourceDir: "real", AutoWatch: true}, 0)
		s.startAutoIndexer()
		if watched, _ := watchedDir(t, s, indexDir, "docs"); watched != real {
			t.Errorf("after a start: watched %q, want %q", watched, real)
		}
		if w := postJSON(h, "/api/indexes/docs/watch", `{"enable":true}`); w.Code != http.StatusOK {
			t.Fatalf("enable: %d %s", w.Code, w.Body.String())
		}
		if watched, recorded := watchedDir(t, s, indexDir, "docs"); watched != real || recorded != real {
			t.Errorf("after enabling: watched %q, recorded %q, want %q", watched, recorded, real)
		}
	})
	t.Run("outside the roots", func(t *testing.T) {
		s, h, indexDir := newWatchServer(t)
		t.Setenv("GLEANN_ALLOWED_ROOTS", t.TempDir())
		writeMeta(t, indexDir, gleann.IndexMeta{Name: "docs", SourceDir: "real", AutoWatch: true}, 0)
		s.startAutoIndexer()
		if watched, _ := watchedDir(t, s, indexDir, "docs"); watched != "" {
			t.Errorf("a start watches %q outside allowed_roots", watched)
		}
		if w := postJSON(h, "/api/indexes/docs/watch", `{"enable":true}`); w.Code != http.StatusForbidden {
			t.Errorf("enable: %d %s, want 403", w.Code, w.Body.String())
		}
	})
}
