package memory

import "testing"

func TestFailureDuplicateMergesFix(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mgr := NewManager(s)

	if _, err := mgr.RecordFailureScoped("repo-x", "", Failure{
		Command: "go test ./...",
		Error:   "undefined: foo",
	}); err != nil {
		t.Fatal(err)
	}
	updated, err := mgr.RecordFailureScoped("repo-x", "", Failure{
		Command: "go test ./...",
		Error:   "undefined: foo",
		Fix:     "add import bar",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Metadata[FailureMetaFix] != "add import bar" {
		t.Fatalf("expected merged fix metadata, got %q", updated.Metadata[FailureMetaFix])
	}
}

func TestNormalizeGitRemoteStripsUserinfoAndSSH(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"ssh://git@github.com/org/repo.git", "github.com/org/repo"},
		{"ssh://git@github.com:2222/org/repo.git", "github.com/org/repo"},
		{"https://user:secret-token@example.com/org/repo.git", "example.com/org/repo"},
		{"git@github.com:org/repo.git", "github.com/org/repo"},
		{"https://github.com/org/repo.git", "github.com/org/repo"},
	}
	for _, tc := range cases {
		if got := NormalizeGitRemote(tc.in); got != tc.want {
			t.Errorf("NormalizeGitRemote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
