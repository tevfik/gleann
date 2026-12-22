package memory

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// legacyNormalizeGitRemote is NormalizeGitRemote as released up to v1.29.1.
func legacyNormalizeGitRemote(s string) string {
	return map[string]string{
		"git@example.com:org/repo.git":                   "example.com/org/repo",
		"https://example.com/org/repo.git":               "example.com/org/repo",
		"ssh://git@example.com/org/repo.git":             "git@example.com/org/repo",
		"ssh://git@example.com:2222/org/repo.git":        "git@example.com/2222/org/repo",
		"https://example.com:8443/org/repo.git":          "example.com/8443/org/repo",
		"https://user:tok@example.com/org/repo.git":      "user/tok@example.com/org/repo",
		"https://user:tok@example.com:8443/org/repo.git": "user/tok@example.com:8443/org/repo",
		"https://tok@example.com/org/repo.git":           "tok@example.com/org/repo",
	}[s]
}

var gitRemotes = []string{
	"git@example.com:org/repo.git",
	"https://example.com/org/repo.git",
	"ssh://git@example.com/org/repo.git",
	"ssh://git@example.com:2222/org/repo.git",
	"https://example.com:8443/org/repo.git",
	"https://user:tok@example.com/org/repo.git",
	"https://user:tok@example.com:8443/org/repo.git",
	"https://tok@example.com/org/repo.git",
}

func TestCanonicalGitRemoteScope(t *testing.T) {
	for _, r := range gitRemotes {
		if got, want := canonicalGitRemoteScope(legacyNormalizeGitRemote(r)), NormalizeGitRemote(r); got != want {
			t.Errorf("%s: %q, want %q", r, got, want)
		}
	}
	for _, same := range []string{"", "docs", "team/backend", "github.com/org/repo", "github.com/2024/repo", "gitlab.com/group/123/repo",
		"@scope/pkg", "me@work/notes", "project:kb", "local:app-1a2b3c4d", "dir:app-1a2b3c4d", "a/8080/b/c"} {
		if got := canonicalGitRemoteScope(same); got != same {
			t.Errorf("%q was rewritten to %q", same, got)
		}
	}
}

// Memory stored by an older release must stay readable from its repository.
func TestGitRemoteScopesMigrateOnOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.sqlite")
	s, err := openSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.writeTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM memory_meta WHERE key = ?`, gitRemoteScopeMigration)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	m := &Manager{store: s}
	if _, err := m.RememberBlock(&Block{Tier: TierLong, Label: "l", Content: "zebra fact", Scope: "user/tok@example.com/org/repo"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for range 2 { // the second open must not change anything
		if s, err = openSQLite(path); err != nil {
			t.Fatal(err)
		}
		m = &Manager{store: s}
		got, err := m.SearchScoped("example.com/org/repo", "zebra")
		if err != nil || len(got) != 1 || got[0].Scope != "example.com/org/repo" {
			t.Fatalf("after upgrade: %+v, err %v", got, err)
		}
		s.Close()
	}
}
