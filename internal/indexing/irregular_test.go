//go:build !windows

package indexing

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The watcher and MCP name the files to sync. A named pipe among them must not
// block the sync, which would keep the index locked for good.
func TestSyncSkipsNamedPipes(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\nsome text\n")
	opts := env.options(nil)
	if _, err := Build(context.Background(), BuildOptions{Options: opts, Name: "d", DocsDir: docs, Graph: true}); err != nil {
		t.Fatal(err)
	}
	pipe, link := filepath.Join(docs, "pipe.txt"), filepath.Join(docs, "link.md")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("cannot create a named pipe: %v", err)
	}
	if err := os.Symlink("pipe.txt", link); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(docs, "b.md"), "# B\n\nmore text\n")
	done := make(chan error, 1)
	go func() {
		_, err := SyncChanged(context.Background(), SyncOptions{Options: opts, Name: "d", Graph: true}, []string{pipe, link, filepath.Join(docs, "b.md")})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the sync hangs on a named pipe")
	}
}
