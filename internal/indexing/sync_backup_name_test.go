package indexing

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// An older version could create an index "app.sync-bak", the name of the rollback copy of
// "app". A sync of "app" must not take it for that copy and delete it.
func TestSyncKeepsAnIndexNamedLikeItsBackup(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "a.md"), "# A\n\nFirst text.\n")
	for _, n := range []string{"app", "app.sync-bak"} {
		if _, err := Build(context.Background(), BuildOptions{Options: env.options(nil), Name: n, DocsDir: docs, ReplacesIndex: true}); err != nil {
			t.Fatalf("build %s: %v", n, err)
		}
	}
	if got := PendingSyncBackups(env.cfg.IndexDir); len(got) != 0 {
		t.Errorf("PendingSyncBackups = %v, want none", got)
	}
	if _, err := Sync(context.Background(), SyncOptions{Options: env.options(nil), Name: "app"}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if _, err := gleann.GetIndexMeta(env.cfg.IndexDir, "app.sync-bak"); err != nil {
		t.Errorf("the sync of app deleted the index app.sync-bak: %v", err)
	}
}
