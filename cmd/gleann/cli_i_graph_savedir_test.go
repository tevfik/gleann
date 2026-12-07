package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The graph commands and `index info` must find an index through the
// index_dir of the saved config, like every other index command. They used
// to look in the default directory only, so an index built under a saved
// index_dir (no --index-dir, no GLEANN_INDEX_DIR) read as "no code graph".
func TestCLIIGraphCommandsHonourSavedIndexDir(t *testing.T) {
	for _, mode := range []string{"all", "code"} {
		t.Run(mode, func(t *testing.T) {
			e := newCLIEnv(t)
			e.sampleDocs()
			saved, err := json.Marshal(map[string]any{
				"completed": true, "embedding_provider": "ollama", "embedding_model": "mock",
				"index_dir": e.IndexDir,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(e.Home, ".gleann"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(e.Home, ".gleann", "config.json"), saved, 0o644); err != nil {
				t.Fatal(err)
			}
			// Only the saved config names the index directory from here on.
			t.Setenv("GLEANN_INDEX_DIR", "")
			e.build("proj", "--graph", "--mode", mode)
			if _, err := os.Stat(filepath.Join(e.IndexDir, "proj", "proj.db")); err != nil {
				t.Fatalf("build did not write under the saved index_dir: %v", err)
			}

			for _, c := range []struct {
				args []string
				want string
			}{
				{[]string{"graph", "stats", "--index", "proj"}, "Symbols:"},
				{[]string{"graph", "callers", "auth.checkSignature", "--index", "proj"}, "ValidateToken"},
				{[]string{"graph", "deps", "auth.ValidateToken", "--index", "proj"}, "checkSignature"},
				{[]string{"graph", "query", "ValidateToken", "--index", "proj"}, "ValidateToken"},
				{[]string{"graph", "explain", "auth.ValidateToken", "--index", "proj"}, "ValidateToken"},
				{[]string{"index", "info", "proj"}, "proj"},
			} {
				r := e.run(c.args...)
				if r.Code != 0 || !strings.Contains(r.Out+r.Err, c.want) {
					t.Errorf("%s: exit %d, want %q in output\nstdout: %s\nstderr: %s", strings.Join(c.args, " "), r.Code, c.want, r.Out, r.Err)
				}
			}
		})
	}
}
